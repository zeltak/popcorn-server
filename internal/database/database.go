package database

import (
	"database/sql"
	"database/sql/driver"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"

	sqlite "modernc.org/sqlite"
)

// SearchNormalize folds a string into a relaxed form for searching: lowercase,
// with diacritics and any non-alphanumeric characters (apostrophes, hyphens,
// punctuation) dropped and runs of whitespace collapsed to single spaces. This
// lets "Lets Dance" match "Let's Dance". It is exposed to SQLite as the
// searchnorm() function and must produce identical output on both sides of a
// comparison, so query parameters are passed through this same function.
func SearchNormalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	pendingSpace := false
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if pendingSpace && b.Len() > 0 {
				b.WriteByte(' ')
			}
			pendingSpace = false
			b.WriteRune(foldRune(r))
		case unicode.IsSpace(r):
			pendingSpace = true
		default:
			// drop punctuation entirely so "let's" == "lets"
		}
	}
	return b.String()
}

// foldRune maps the most common Latin-1 accented letters to their ASCII base so
// "Amelie" matches "Amélie". Anything without a mapping is returned unchanged.
func foldRune(r rune) rune {
	switch r {
	case 'à', 'á', 'â', 'ã', 'ä', 'å', 'ā':
		return 'a'
	case 'ç', 'č':
		return 'c'
	case 'è', 'é', 'ê', 'ë', 'ē':
		return 'e'
	case 'ì', 'í', 'î', 'ï', 'ī':
		return 'i'
	case 'ñ':
		return 'n'
	case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø', 'ō':
		return 'o'
	case 'ù', 'ú', 'û', 'ü', 'ū':
		return 'u'
	case 'ý', 'ÿ':
		return 'y'
	case 'ß':
		return 's'
	}
	return r
}

var registerSearchnorm sync.Once

func Open(path string) (*sql.DB, error) {
	registerSearchnorm.Do(func() {
		sqlite.MustRegisterDeterministicScalarFunction("searchnorm", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			s, _ := args[0].(string)
			return SearchNormalize(s), nil
		})
	})
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_txlock=immediate&_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_pragma=temp_store(MEMORY)&_pragma=cache_size(-20000)&_pragma=mmap_size(268435456)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func migrate(db *sql.DB) error {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS integration_keys(
 id INTEGER PRIMARY KEY AUTOINCREMENT, digest BLOB NOT NULL UNIQUE,
 owner INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 library_id TEXT NOT NULL, scope TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS library_events(
 id INTEGER PRIMARY KEY AUTOINCREMENT, library_id TEXT NOT NULL, topic TEXT NOT NULL,
 resource TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS studio_inventory_queue (
 item_id INTEGER PRIMARY KEY REFERENCES media_items(id) ON DELETE CASCADE ON UPDATE CASCADE,
 generation INTEGER NOT NULL DEFAULT 1,due INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS studio_metadata (
 title_id TEXT PRIMARY KEY, library_id TEXT NOT NULL, media_path TEXT NOT NULL,
 path TEXT NOT NULL, detail BLOB NOT NULL, xml TEXT NOT NULL, base_xml TEXT NOT NULL,
 revision INTEGER NOT NULL DEFAULT 0, state TEXT NOT NULL DEFAULT 'synced',
 message TEXT NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0,
 due INTEGER NOT NULL DEFAULT 0, writing TEXT
);
CREATE TABLE IF NOT EXISTS studio_health (
 title_id TEXT PRIMARY KEY REFERENCES studio_metadata(title_id) ON DELETE CASCADE ON UPDATE CASCADE,
 findings TEXT, title TEXT, provider_id TEXT
);
CREATE INDEX IF NOT EXISTS idx_studio_health_dirty ON studio_health(title_id) WHERE findings IS NULL;
CREATE TRIGGER IF NOT EXISTS health_added AFTER INSERT ON studio_metadata BEGIN
 INSERT OR IGNORE INTO studio_health(title_id) VALUES(new.title_id);
END;
CREATE TRIGGER IF NOT EXISTS health_changed AFTER UPDATE OF xml ON studio_metadata WHEN new.xml IS NOT old.xml BEGIN
 UPDATE studio_health SET findings=NULL,title=NULL,provider_id=NULL WHERE title_id=new.title_id;
END;
INSERT OR IGNORE INTO studio_health(title_id) SELECT title_id FROM studio_metadata;
CREATE TABLE IF NOT EXISTS studio_export_settings (
 id INTEGER PRIMARY KEY CHECK(id=1), rate INTEGER NOT NULL DEFAULT 32,
 last_success INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO studio_export_settings(id) VALUES(1);
CREATE TRIGGER IF NOT EXISTS studio_export_success AFTER UPDATE OF state ON studio_metadata
 WHEN old.state='pending' AND new.state='synced' BEGIN
 UPDATE studio_export_settings SET last_success=unixepoch() WHERE id=1;
END;
CREATE INDEX IF NOT EXISTS idx_studio_paths ON studio_metadata(library_id,media_path);
CREATE INDEX IF NOT EXISTS idx_studio_exports ON studio_metadata(state,due);
CREATE TABLE IF NOT EXISTS media_items (
	id INTEGER PRIMARY KEY,
	library_id TEXT NOT NULL,
	path TEXT NOT NULL UNIQUE,
	kind TEXT NOT NULL,
	title TEXT NOT NULL,
	sort_title TEXT NOT NULL,
	original_title TEXT,
	year INTEGER,
	duration_ms INTEGER,
	container TEXT,
	video_codec TEXT,
	audio_codec TEXT,
	imdb_id TEXT,
	tmdb_id TEXT,
	tvdb_id TEXT,
	width INTEGER,
	height INTEGER,
	bit_rate INTEGER NOT NULL DEFAULT 0,
	size_bytes INTEGER NOT NULL DEFAULT 0,
	mtime_unix INTEGER NOT NULL,
	nfo_path TEXT,
	nfo_mtime_unix INTEGER NOT NULL DEFAULT 0,
	poster_path TEXT,
	poster_mtime_unix INTEGER NOT NULL DEFAULT 0,
	backdrop_path TEXT,
	backdrop_mtime_unix INTEGER NOT NULL DEFAULT 0,
	overview TEXT,
	tagline TEXT,
	official_rating TEXT,
	genres TEXT,
	tags TEXT,
	studios TEXT,
	directors TEXT,
	writers TEXT,
	countries TEXT,
	rating REAL,
	premiered TEXT,
	show_title TEXT,
	season_number INTEGER,
	episode_number INTEGER,
	episode_title TEXT,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_media_library_sort ON media_items(library_id, sort_title);
CREATE INDEX IF NOT EXISTS idx_media_updated ON media_items(updated_at);
CREATE INDEX IF NOT EXISTS idx_media_library_kind_sort ON media_items(library_id, kind, sort_title, season_number, episode_number);
CREATE INDEX IF NOT EXISTS idx_media_library_kind_updated ON media_items(library_id, kind, updated_at);
CREATE INDEX IF NOT EXISTS idx_media_library_kind_mtime ON media_items(library_id, kind, mtime_unix);
CREATE INDEX IF NOT EXISTS idx_media_library_kind_rating ON media_items(library_id, kind, rating);
CREATE INDEX IF NOT EXISTS idx_media_path_library ON media_items(path, library_id);
CREATE TABLE IF NOT EXISTS media_streams (
	item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	stream_index INTEGER NOT NULL,
	type TEXT NOT NULL,
	codec TEXT NOT NULL,
	codec_long_name TEXT,
	profile TEXT,
	level INTEGER,
	width INTEGER,
	height INTEGER,
	pix_fmt TEXT,
	color_range TEXT,
	color_space TEXT,
	color_transfer TEXT,
	color_primaries TEXT,
	hdr_format TEXT,
	bit_rate INTEGER,
	channels INTEGER,
	channel_layout TEXT,
	sample_rate INTEGER,
	language TEXT,
	title TEXT,
	is_default INTEGER NOT NULL DEFAULT 0,
	is_forced INTEGER NOT NULL DEFAULT 0,
	disposition_json TEXT,
	raw_json TEXT NOT NULL DEFAULT '{}',
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(item_id, stream_index)
);
CREATE INDEX IF NOT EXISTS idx_media_streams_item_type ON media_streams(item_id, type);
CREATE TABLE IF NOT EXISTS media_shows (
	library_id TEXT NOT NULL,
	show_title TEXT NOT NULL,
	sort_title TEXT NOT NULL,
	original_title TEXT,
	year INTEGER,
	nfo_path TEXT,
	nfo_mtime_unix INTEGER NOT NULL DEFAULT 0,
	overview TEXT,
	genres TEXT,
	rating REAL,
	premiered TEXT,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(library_id, show_title)
);
CREATE INDEX IF NOT EXISTS idx_media_shows_sort ON media_shows(library_id, sort_title);
CREATE TABLE IF NOT EXISTS media_seasons (
	library_id TEXT NOT NULL,
	show_title TEXT NOT NULL,
	season_number INTEGER NOT NULL,
	title TEXT,
	nfo_path TEXT,
	nfo_mtime_unix INTEGER NOT NULL DEFAULT 0,
	poster_path TEXT,
	poster_mtime_unix INTEGER NOT NULL DEFAULT 0,
	overview TEXT,
	rating REAL,
	premiered TEXT,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(library_id, show_title, season_number)
);
CREATE INDEX IF NOT EXISTS idx_media_seasons_show ON media_seasons(library_id, show_title, season_number);
CREATE TABLE IF NOT EXISTS media_actors (
	id INTEGER PRIMARY KEY,
	scope TEXT NOT NULL,
	item_id INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
	library_id TEXT,
	show_title TEXT,
	season_number INTEGER,
	name TEXT NOT NULL,
	role TEXT,
	thumb TEXT,
	sort_order INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_media_actors_item ON media_actors(scope, item_id, sort_order);
CREATE INDEX IF NOT EXISTS idx_media_actors_show ON media_actors(scope, library_id, show_title, sort_order);
CREATE INDEX IF NOT EXISTS idx_media_actors_season ON media_actors(scope, library_id, show_title, season_number, sort_order);
CREATE INDEX IF NOT EXISTS idx_media_actors_name_item ON media_actors(name, scope, item_id);
CREATE INDEX IF NOT EXISTS idx_media_actors_name_show ON media_actors(name, scope, library_id, show_title);
CREATE TABLE IF NOT EXISTS actor_metadata_cache (
	name TEXT PRIMARY KEY,
	tmdb_id TEXT,
	imdb_id TEXT,
	biography TEXT,
	birthday TEXT,
	deathday TEXT,
	place_of_birth TEXT,
	known_for_department TEXT,
	profile_path TEXT,
	source TEXT NOT NULL DEFAULT '',
	fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS metadata_backfills (
	library_id TEXT NOT NULL,
	name TEXT NOT NULL,
	completed_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(library_id, name)
);
CREATE TABLE IF NOT EXISTS scan_state (
	library_id TEXT PRIMARY KEY,
	started_at TEXT,
	finished_at TEXT,
	status TEXT NOT NULL,
	message TEXT NOT NULL DEFAULT '',
	files_seen INTEGER NOT NULL DEFAULT 0,
	media_found INTEGER NOT NULL DEFAULT 0,
	items_imported INTEGER NOT NULL DEFAULT 0,
	files_skipped INTEGER NOT NULL DEFAULT 0,
	errors INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY,
	username TEXT NOT NULL UNIQUE,
	display_name TEXT NOT NULL,
	password_hash TEXT NOT NULL,
	is_admin INTEGER NOT NULL DEFAULT 0,
	disabled INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS cinnamon_settings (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	value TEXT NOT NULL,
	PRIMARY KEY(user_id, name)
);
CREATE TABLE IF NOT EXISTS language_preferences (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	settings TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS auth_sessions (
	token TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_seen_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	expires_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS auth_qr_codes (
	code TEXT PRIMARY KEY,
	device_name TEXT NOT NULL DEFAULT '',
	user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
	token TEXT REFERENCES auth_sessions(token) ON DELETE CASCADE,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	completed_at TEXT
);
CREATE TABLE IF NOT EXISTS playback_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	started_ns INTEGER NOT NULL,
	last_ns INTEGER NOT NULL,
	position_ms INTEGER NOT NULL,
	duration_ms INTEGER NOT NULL,
	completed INTEGER NOT NULL,
	UNIQUE(user_id, item_id, started_ns)
);
CREATE INDEX IF NOT EXISTS idx_playback_sessions_item ON playback_sessions(item_id);
CREATE TABLE IF NOT EXISTS playback_progress (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
	position_ms INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	completed INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(user_id, item_id)
);
CREATE TABLE IF NOT EXISTS trakt_accounts (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	access_token TEXT NOT NULL,
	refresh_token TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS user_watchlist (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	watch_key TEXT NOT NULL,
	kind TEXT NOT NULL,
	item_id INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
	library_id TEXT,
	show_title TEXT,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(user_id, watch_key)
);
CREATE TABLE IF NOT EXISTS user_ratings (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	rate_key TEXT NOT NULL,
	kind TEXT NOT NULL,
	item_id INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
	library_id TEXT,
	show_title TEXT,
	rating INTEGER NOT NULL,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(user_id, rate_key)
);
CREATE TABLE IF NOT EXISTS recommendation_exclusions (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	exclusion_key TEXT NOT NULL,
	kind TEXT NOT NULL,
	item_id INTEGER REFERENCES media_items(id) ON DELETE CASCADE,
	library_id TEXT,
	show_title TEXT,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(user_id, exclusion_key)
);
CREATE TABLE IF NOT EXISTS imdb_ratings (
	imdb_id TEXT PRIMARY KEY,
	rating REAL,
	rotten_tomatoes INTEGER,
	metacritic INTEGER,
	fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS trakt_live_cache (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(user_id, name)
);
CREATE TABLE IF NOT EXISTS tmdb_titles (
	kind TEXT NOT NULL,
	tmdb_id INTEGER NOT NULL,
	title TEXT,
	overview TEXT,
	poster_path TEXT,
	backdrop_path TEXT,
	rating REAL,
	runtime INTEGER,
	genres TEXT,
	fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(kind, tmdb_id)
);
CREATE TABLE IF NOT EXISTS tmdb_title_translations (
	kind TEXT NOT NULL,
	tmdb_id INTEGER NOT NULL,
	lang TEXT NOT NULL,
	title TEXT NOT NULL DEFAULT '',
	overview TEXT NOT NULL DEFAULT '',
	genres TEXT NOT NULL DEFAULT '',
	fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(kind, tmdb_id, lang)
);
CREATE TABLE IF NOT EXISTS trakt_collection_entries (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	entry_key TEXT NOT NULL,
	kind TEXT NOT NULL,
	payload_json TEXT NOT NULL,
	synced_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY(user_id, entry_key)
);
CREATE TABLE IF NOT EXISTS home_layouts (
	user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	sections_json TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS external_ratings_cache (
	item_id INTEGER PRIMARY KEY REFERENCES media_items(id) ON DELETE CASCADE,
	imdb_id TEXT,
	tmdb_id TEXT,
	imdb_rating REAL,
	tmdb_rating REAL,
	rotten_tomatoes_rating INTEGER,
	metacritic_rating INTEGER,
	source TEXT NOT NULL DEFAULT '',
	fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS remote_devices (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	name TEXT NOT NULL,
	kind TEXT NOT NULL DEFAULT 'tv',
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	last_seen_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS remote_pairing_codes (
	code TEXT PRIMARY KEY,
	device_id TEXT NOT NULL REFERENCES remote_devices(id) ON DELETE CASCADE,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS remote_commands (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	device_id TEXT NOT NULL REFERENCES remote_devices(id) ON DELETE CASCADE,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	type TEXT NOT NULL,
	payload TEXT NOT NULL DEFAULT '{}',
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS remote_device_state (
	device_id TEXT PRIMARY KEY REFERENCES remote_devices(id) ON DELETE CASCADE,
	item_id INTEGER,
	title TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL DEFAULT 'idle',
	position_ms INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	payload TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE IF NOT EXISTS app_updates (
	app TEXT PRIMARY KEY,
	apk_path TEXT NOT NULL,
	version_code INTEGER NOT NULL,
	version_name TEXT NOT NULL,
	release_notes TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS app_settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS organizer_cache (
	key TEXT PRIMARY KEY,
	payload TEXT NOT NULL,
	fetched_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS organizer_choices (
	release_id TEXT PRIMARY KEY,
	choice_json TEXT NOT NULL,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS acquisition_receipts (
 delivery_id TEXT PRIMARY KEY,release_id TEXT NOT NULL,job_id INTEGER NOT NULL,
 created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS organizer_jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	release_id TEXT NOT NULL,
	title TEXT NOT NULL,
	status TEXT NOT NULL,
	stage TEXT,
	error TEXT,
	warnings TEXT,
	target TEXT,
	release_size INTEGER NOT NULL DEFAULT 0,
	release_mod INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	finished_at TEXT
);
CREATE TABLE IF NOT EXISTS organizer_manual (
	path TEXT PRIMARY KEY,
	added_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS user_libraries (
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	library_id TEXT NOT NULL,
	PRIMARY KEY(user_id, library_id)
);
CREATE TABLE IF NOT EXISTS recent_releases (
 kind TEXT NOT NULL,
 tmdb_id INTEGER NOT NULL,
 language TEXT NOT NULL,
 added INTEGER NOT NULL,
 metadata TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(kind, tmdb_id, language)
);
CREATE INDEX IF NOT EXISTS recent_releases_order ON recent_releases(language, added DESC);
CREATE TABLE IF NOT EXISTS media_requests (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	tmdb_id INTEGER NOT NULL,
	imdb_id TEXT NOT NULL DEFAULT '',
	tvdb_id INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL,
	year INTEGER NOT NULL DEFAULT 0,
	poster_url TEXT NOT NULL DEFAULT '',
	overview TEXT NOT NULL DEFAULT '',
	seasons_json TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'pending',
	progress REAL NOT NULL DEFAULT 0,
	status_message TEXT NOT NULL DEFAULT '',
	external_id TEXT NOT NULL DEFAULT '',
	note TEXT NOT NULL DEFAULT '',
	approved_by INTEGER,
	approved_at TEXT,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE IF NOT EXISTS monitored_shows (
	tmdb_id INTEGER PRIMARY KEY,
	imdb_id TEXT NOT NULL DEFAULT '',
	tvdb_id INTEGER NOT NULL DEFAULT 0,
	title TEXT NOT NULL,
	year INTEGER NOT NULL DEFAULT 0,
	library_id TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TRIGGER IF NOT EXISTS inventory_new AFTER INSERT ON media_items BEGIN
 INSERT OR IGNORE INTO studio_inventory_queue(item_id) VALUES(new.id);
END;
DROP TRIGGER IF EXISTS inventory_updated;
CREATE TRIGGER IF NOT EXISTS inventory_updated_v2 AFTER UPDATE OF path,nfo_mtime_unix,poster_mtime_unix,backdrop_mtime_unix ON media_items
 WHEN new.path IS NOT old.path
 OR new.nfo_mtime_unix IS NOT old.nfo_mtime_unix
 OR new.poster_mtime_unix IS NOT old.poster_mtime_unix
 OR new.backdrop_mtime_unix IS NOT old.backdrop_mtime_unix BEGIN
 INSERT INTO studio_inventory_queue(item_id) VALUES(new.id)
 ON CONFLICT(item_id) DO UPDATE SET generation=generation+1,due=0;
END;
CREATE TRIGGER IF NOT EXISTS event_added AFTER INSERT ON media_items BEGIN
 INSERT INTO library_events(library_id,topic,resource) VALUES(new.library_id,'library.item.added',new.id);
END;
CREATE TRIGGER IF NOT EXISTS event_deleted AFTER DELETE ON media_items BEGIN
 INSERT INTO library_events(library_id,topic,resource) VALUES(old.library_id,'library.item.removed',old.id);
END;
DROP TRIGGER IF EXISTS event_changed;
CREATE TRIGGER IF NOT EXISTS event_changed_v2 AFTER UPDATE OF title,overview,nfo_mtime_unix,poster_mtime_unix,backdrop_mtime_unix,show_title,path,year,genres,sort_title,tmdb_id,imdb_id ON media_items
 WHEN new.title IS NOT old.title
 OR new.overview IS NOT old.overview
 OR new.nfo_mtime_unix IS NOT old.nfo_mtime_unix
 OR new.poster_mtime_unix IS NOT old.poster_mtime_unix
 OR new.backdrop_mtime_unix IS NOT old.backdrop_mtime_unix
 OR new.show_title IS NOT old.show_title
 OR new.path IS NOT old.path
 OR new.year IS NOT old.year
 OR new.genres IS NOT old.genres
 OR new.sort_title IS NOT old.sort_title
 OR new.tmdb_id IS NOT old.tmdb_id
 OR new.imdb_id IS NOT old.imdb_id BEGIN
 INSERT INTO library_events(library_id,topic,resource) VALUES(new.library_id,'library.item.updated',new.id);
END;
CREATE TRIGGER IF NOT EXISTS event_metadata AFTER UPDATE OF revision ON studio_metadata WHEN new.revision>old.revision AND new.state='pending' BEGIN
 INSERT INTO library_events(library_id,topic,resource) VALUES(new.library_id,'metadata.updated',json_extract(CAST(new.detail AS TEXT),'$.title.itemId'));
END;
CREATE TRIGGER IF NOT EXISTS event_export AFTER UPDATE OF state ON studio_metadata WHEN new.state='synced' AND old.state='pending' BEGIN
 INSERT INTO library_events(library_id,topic,resource) VALUES(new.library_id,'metadata.exported',json_extract(CAST(new.detail AS TEXT),'$.title.itemId'));
END;
CREATE TRIGGER IF NOT EXISTS event_retention AFTER INSERT ON library_events WHEN new.id%256=0 BEGIN
 DELETE FROM library_events WHERE id<=new.id-10000;
END;
CREATE INDEX IF NOT EXISTS idx_media_requests_target ON media_requests(kind, tmdb_id);
CREATE INDEX IF NOT EXISTS idx_media_requests_status ON media_requests(status, updated_at);
CREATE INDEX IF NOT EXISTS idx_media_requests_user ON media_requests(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_media_show ON media_items(library_id, show_title, season_number, episode_number);
CREATE INDEX IF NOT EXISTS idx_users_username ON users(username);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_user ON auth_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_auth_sessions_expires ON auth_sessions(expires_at);
CREATE INDEX IF NOT EXISTS idx_auth_qr_expires ON auth_qr_codes(expires_at);
CREATE INDEX IF NOT EXISTS idx_playback_progress_user ON playback_progress(user_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_user_watchlist_user ON user_watchlist(user_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_user_ratings_user ON user_ratings(user_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_recommendation_exclusions_user ON recommendation_exclusions(user_id, updated_at);
CREATE INDEX IF NOT EXISTS idx_remote_commands_device ON remote_commands(device_id, id);
CREATE INDEX IF NOT EXISTS idx_remote_pairing_expires ON remote_pairing_codes(expires_at);
CREATE INDEX IF NOT EXISTS idx_app_updates_updated ON app_updates(updated_at);`)
	if err != nil {
		return err
	}
	if err := dropProfiledHomeLayouts(db); err != nil {
		return err
	}
	for _, stmt := range []string{
		`ALTER TABLE library_events ADD COLUMN audience_user INTEGER`,
		`ALTER TABLE playback_progress ADD COLUMN active INTEGER NOT NULL DEFAULT 0`,
		`CREATE TRIGGER IF NOT EXISTS event_import_done AFTER UPDATE OF status ON organizer_jobs
		 WHEN new.status='done' AND old.status!='done' BEGIN
		  INSERT INTO library_events(library_id,topic,resource) VALUES('','import.completed',new.id);
		 END`,
		`CREATE TRIGGER IF NOT EXISTS event_request_available AFTER UPDATE OF status ON media_requests
		 WHEN new.status='available' AND old.status!='available' BEGIN
		  INSERT INTO library_events(library_id,topic,resource,audience_user) VALUES('','request.fulfilled',new.id,new.user_id);
		 END`,
		`CREATE TRIGGER IF NOT EXISTS event_playback_first AFTER INSERT ON playback_progress
		 WHEN new.active=1 BEGIN
		  INSERT INTO library_events(library_id,topic,resource,audience_user)
		  SELECT library_id,'playback.started',new.item_id,new.user_id FROM media_items WHERE id=new.item_id;
		 END`,
		`CREATE TRIGGER IF NOT EXISTS event_playback_change AFTER UPDATE OF active ON playback_progress
		 WHEN new.active!=old.active OR (new.active=1 AND old.updated_at < datetime('now','-5 minutes')) BEGIN
		  INSERT INTO library_events(library_id,topic,resource,audience_user)
		  SELECT library_id,CASE new.active WHEN 1 THEN 'playback.started' ELSE 'playback.stopped' END,
		   new.item_id,new.user_id FROM media_items WHERE id=new.item_id;
		 END`,
		`ALTER TABLE media_items ADD COLUMN show_title TEXT`,
		`ALTER TABLE media_shows ADD COLUMN tmdb_id TEXT`,
		`ALTER TABLE media_shows ADD COLUMN imdb_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE media_shows ADD COLUMN tvdb_id TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX IF NOT EXISTS idx_shows_tmdb ON media_shows(tmdb_id, library_id, show_title)`,
		`CREATE INDEX IF NOT EXISTS idx_episode_inventory ON media_items(show_title COLLATE NOCASE, library_id, season_number, episode_number) WHERE kind='episode'`,
		`ALTER TABLE media_items ADD COLUMN source_ratings TEXT`,
		`ALTER TABLE studio_metadata ADD COLUMN summary BLOB`,
		`CREATE INDEX IF NOT EXISTS idx_studio_inventory_due ON studio_inventory_queue(due)`,
		`ALTER TABLE media_items ADD COLUMN original_title TEXT`,
		`ALTER TABLE media_items ADD COLUMN imdb_id TEXT`,
		`ALTER TABLE media_items ADD COLUMN tmdb_id TEXT`,
		`ALTER TABLE media_items ADD COLUMN tvdb_id TEXT`,
		`ALTER TABLE media_items ADD COLUMN bit_rate INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE media_items ADD COLUMN nfo_mtime_unix INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE media_items ADD COLUMN poster_mtime_unix INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE media_items ADD COLUMN backdrop_mtime_unix INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE media_items ADD COLUMN overview TEXT`,
		`ALTER TABLE media_items ADD COLUMN tagline TEXT`,
		`ALTER TABLE media_items ADD COLUMN official_rating TEXT`,
		`ALTER TABLE media_items ADD COLUMN genres TEXT`,
		`ALTER TABLE media_items ADD COLUMN tags TEXT`,
		`ALTER TABLE media_items ADD COLUMN studios TEXT`,
		`ALTER TABLE media_items ADD COLUMN directors TEXT`,
		`ALTER TABLE media_items ADD COLUMN writers TEXT`,
		`ALTER TABLE media_items ADD COLUMN countries TEXT`,
		`ALTER TABLE media_items ADD COLUMN rating REAL`,
		`ALTER TABLE media_items ADD COLUMN premiered TEXT`,
		`ALTER TABLE media_items ADD COLUMN season_number INTEGER`,
		`ALTER TABLE media_items ADD COLUMN episode_number INTEGER`,
		`ALTER TABLE media_items ADD COLUMN episode_title TEXT`,
		// Thumbhash placeholders. Written only by the background artwork pass,
		// never by the scanner's upsert, so a rescan cannot wipe them. The
		// _src columns record the artwork mtime each hash was derived from,
		// which is what makes the pass notice replaced artwork and recompute.
		`ALTER TABLE media_items ADD COLUMN poster_thumbhash TEXT`,
		`ALTER TABLE media_items ADD COLUMN poster_thumbhash_src INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE media_items ADD COLUMN backdrop_thumbhash TEXT`,
		`ALTER TABLE media_items ADD COLUMN backdrop_thumbhash_src INTEGER NOT NULL DEFAULT 0`,
		// Partial index over just the rows the backfill still owes work for,
		// so its polling query stays cheap on a fully-hashed library.
		`CREATE INDEX IF NOT EXISTS idx_media_thumbhash_pending ON media_items(id)
			WHERE (poster_path IS NOT NULL AND poster_path != '' AND (poster_thumbhash IS NULL OR poster_thumbhash_src != poster_mtime_unix))
			   OR (backdrop_path IS NOT NULL AND backdrop_path != '' AND (backdrop_thumbhash IS NULL OR backdrop_thumbhash_src != backdrop_mtime_unix))`,
		// Recreate home_layouts if dropProfiledHomeLayouts dropped an older schema.
		`CREATE TABLE IF NOT EXISTS home_layouts (
			user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
			sections_json TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`ALTER TABLE scan_state ADD COLUMN files_seen INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE scan_state ADD COLUMN media_found INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE scan_state ADD COLUMN items_imported INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE scan_state ADD COLUMN files_skipped INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE scan_state ADD COLUMN errors INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE external_ratings_cache ADD COLUMN tmdb_rating REAL`,
		`ALTER TABLE users ADD COLUMN avatar TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE users ADD COLUMN restrict_libraries INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE users ADD COLUMN metadata_language TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE recent_releases ADD COLUMN checked_at INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE recent_releases ADD COLUMN available INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE media_requests ADD COLUMN episode INTEGER`,
		`ALTER TABLE media_requests ADD COLUMN release_date TEXT NOT NULL DEFAULT ''`,
		watchlistViews,
		`CREATE INDEX IF NOT EXISTS idx_media_kind_tmdb ON media_items(kind, tmdb_id) WHERE tmdb_id IS NOT NULL AND tmdb_id != ''`,
		`CREATE INDEX IF NOT EXISTS idx_media_kind_imdb ON media_items(kind, imdb_id) WHERE imdb_id IS NOT NULL AND imdb_id != ''`,
		`CREATE TABLE IF NOT EXISTS media_segments (
			item_id INTEGER NOT NULL REFERENCES media_items(id) ON DELETE CASCADE,
			type TEXT NOT NULL,
			start_ms INTEGER NOT NULL,
			end_ms INTEGER NOT NULL,
			source TEXT NOT NULL,
			updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY(item_id, type, source)
		)`,
	} {
		if _, err := db.Exec(stmt); err != nil && !isDuplicateColumn(err) {
			return err
		}
	}
	return nil
}

// dropProfiledHomeLayouts removes the home_layouts table from the short-lived
// per-client-profile design, so the single-layout table can be created in its
// place. Layouts are cheap to redo and this only fires once.
func dropProfiledHomeLayouts(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(home_layouts)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	profiled := false
	for rows.Next() {
		var (
			cid, notNull, primaryKey int
			name, columnType         string
			defaultValue             any
		)
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return err
		}
		if name == "profile" {
			profiled = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !profiled {
		return nil
	}
	_, err = db.Exec(`DROP TABLE home_layouts`)
	return err
}

func isDuplicateColumn(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "duplicate column name") || strings.Contains(err.Error(), "already exists"))
}
