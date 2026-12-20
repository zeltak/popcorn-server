package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"popcorn/internal/auth"
	"popcorn/internal/config"
	"popcorn/internal/database"
	"popcorn/internal/media"
)

func TestCinnamonMove(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "popcorn.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	root := t.TempDir()
	dir := func(name string) string { return filepath.Join(root, name) }
	app := New(Options{
		Config: config.Config{
			Listen: ":8097", LogLevel: "info", DatabasePath: dbPath, ScanTimeout: time.Minute,
			Libraries: []config.Library{
				{ID: "movies", Name: "Movies", Type: "movies", Path: dir("Movies")},
				{ID: "kids", Name: "Kids Movies", Type: "movies", Path: dir("Kids Movies")},
				{ID: "tv", Name: "TV", Type: "tv", Path: dir("TV")},
				{ID: "qtv", Name: "QTV", Type: "tv", Path: dir("QTV")},
			},
		},
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store: media.NewStore(db),
		Auth:  auth.NewStore(db),
	})
	defer app.Close()
	ctx := context.Background()
	for _, d := range []string{"Movies", "Kids Movies", "TV", "QTV"} {
		if err := os.MkdirAll(dir(d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(parts ...string) string {
		p := filepath.Join(parts...)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	seed := func(lib, path, kind, title, show string) int64 {
		res, err := db.ExecContext(ctx, `INSERT INTO media_items(library_id, path, kind, title, sort_title, show_title, season_number, episode_number, mtime_unix, nfo_path, poster_path) VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), 1, 1, 1, ?, ?)`,
			lib, path, kind, title, strings.ToLower(title), show,
			filepath.Join(filepath.Dir(path), "movie.nfo"), filepath.Join(filepath.Dir(path), "poster.jpg"))
		if err != nil {
			t.Fatalf("seed %s: %v", title, err)
		}
		id, _ := res.LastInsertId()
		return id
	}

	// A non-ASCII folder name checks the character-based path rewrite.
	movie := seed("movies", write(dir("Movies"), "שלום Ferris (1986)", "Ferris.mkv"), "movie", "Ferris", "")
	write(dir("Movies"), "שלום Ferris (1986)", "movie.nfo")
	write(dir("Movies"), "שלום Ferris (1986)", "poster.jpg")
	write(dir("Movies"), "שלום Ferris (1986)", "Ferris.he.srt")
	clash := seed("movies", write(dir("Movies"), "Up (2009)", "Up.mkv"), "movie", "Up", "")
	write(dir("Kids Movies"), "Up (2009)", "Up.mkv")
	ep1 := seed("tv", write(dir("TV"), "Dark (2017)", "Season 1", "S01E01.mkv"), "episode", "Secrets", "Dark")
	seed("tv", write(dir("TV"), "Dark (2017)", "Season 1", "S01E02.mkv"), "episode", "Lies", "Dark")
	write(dir("TV"), "Dark (2017)", "tvshow.nfo")
	if _, err := db.ExecContext(ctx, `INSERT INTO media_shows(library_id, show_title, sort_title, nfo_path) VALUES ('tv', 'Dark', 'dark', ?)`,
		filepath.Join(dir("TV"), "Dark (2017)", "tvshow.nfo")); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO media_seasons(library_id, show_title, season_number, poster_path) VALUES ('tv', 'Dark', 1, ?)`,
		filepath.Join(dir("TV"), "Dark (2017)", "Season 1", "poster.jpg")); err != nil {
		t.Fatal(err)
	}
	seed("qtv", write(dir("QTV"), "Lost", "S01E01.mkv"), "episode", "Pilot", "Lost")
	seed("tv", write(dir("TV"), "Lost (2004)", "S01E01.mkv"), "episode", "Pilot", "Lost")

	as := app.auth
	admin, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "password123", IsAdmin: true})
	viewer, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "viewer", Password: "password123"})
	adminTok, _ := as.CreateSession(ctx, admin.ID, time.Hour)
	viewerTok, _ := as.CreateSession(ctx, viewer.ID, time.Hour)
	if _, err := app.store.SaveProgress(ctx, viewer.ID, ep1, 60000, 3000000, false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.store.SaveProgress(ctx, viewer.ID, movie, 1000, 6000000, false); err != nil {
		t.Fatal(err)
	}
	if err := app.store.SaveShowWatchlist(ctx, viewer.ID, "tv", "Dark"); err != nil {
		t.Fatal(err)
	}
	mux := app.Routes()
	call := func(tok, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := call(viewerTok, "POST", "/api/cinnamon/move", `{"itemId":`+itoa(movie)+`,"destination":"kids"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin move = %d, want 403", rec.Code)
	}
	// Only libraries of the same type, minus the current one, are offered.
	var preview cinnamonMovePreview
	rec := call(adminTok, "GET", "/api/cinnamon/move?libraryId=tv&showTitle=Dark", "")
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &preview) != nil ||
		len(preview.Destinations) != 1 || preview.Destinations[0].ID != "qtv" || preview.From.ID != "tv" {
		t.Fatalf("show preview = %d %s", rec.Code, rec.Body)
	}
	rec = call(adminTok, "GET", "/api/cinnamon/move?itemId="+itoa(movie), "")
	if json.Unmarshal(rec.Body.Bytes(), &preview) != nil || len(preview.Destinations) != 1 || preview.Destinations[0].ID != "kids" {
		t.Fatalf("movie preview = %d %s", rec.Code, rec.Body)
	}
	for body, want := range map[string]int{
		`{"itemId":` + itoa(movie) + `,"destination":"tv"}`:         http.StatusBadRequest, // wrong type
		`{"itemId":` + itoa(movie) + `,"destination":"movies"}`:     http.StatusBadRequest, // same library
		`{"itemId":` + itoa(clash) + `,"destination":"kids"}`:       http.StatusConflict,   // folder exists
		`{"libraryId":"tv","showTitle":"Lost","destination":"qtv"}`: http.StatusConflict,   // show exists
	} {
		if rec := call(adminTok, "POST", "/api/cinnamon/move", body); rec.Code != want {
			t.Fatalf("%s = %d %s, want %d", body, rec.Code, rec.Body, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir("Movies"), "Up (2009)", "Up.mkv")); err != nil {
		t.Fatalf("refused move touched files: %v", err)
	}

	// A Studio edit not yet exported to the NFO blocks the move; a synced
	// snapshot does not, and is dropped so Studio rebuilds it at the new path.
	ferrisFile := filepath.Join(dir("Movies"), "שלום Ferris (1986)", "Ferris.mkv")
	if _, err := db.ExecContext(ctx, `INSERT INTO studio_metadata(title_id, library_id, media_path, path, detail, xml, base_xml, state)
		VALUES(?, 'movies', ?, ?, ?, '<movie/>', '<movie/>', 'pending')`, "m:"+itoa(movie), ferrisFile,
		filepath.Join(filepath.Dir(ferrisFile), "movie.nfo"), []byte(`{"title":{"itemId":"`+itoa(movie)+`"}}`)); err != nil {
		t.Fatal(err)
	}
	if rec := call(adminTok, "POST", "/api/cinnamon/move", `{"itemId":`+itoa(movie)+`,"destination":"kids"}`); rec.Code != http.StatusConflict {
		t.Fatalf("move with pending export = %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(ferrisFile); err != nil {
		t.Fatalf("refused move touched files: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE studio_metadata SET state = 'synced'`); err != nil {
		t.Fatal(err)
	}

	// Movie: the whole folder moves, rows keep their IDs and progress.
	if rec := call(adminTok, "POST", "/api/cinnamon/move", `{"itemId":`+itoa(movie)+`,"destination":"kids"}`); rec.Code != 200 {
		t.Fatalf("movie move = %d %s", rec.Code, rec.Body)
	}
	newMovie := filepath.Join(dir("Kids Movies"), "שלום Ferris (1986)")
	for _, f := range []string{"Ferris.mkv", "movie.nfo", "poster.jpg", "Ferris.he.srt"} {
		if _, err := os.Stat(filepath.Join(newMovie, f)); err != nil {
			t.Fatalf("moved %s missing: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir("Movies"), "שלום Ferris (1986)")); !os.IsNotExist(err) {
		t.Fatalf("old movie folder remains: %v", err)
	}
	item, err := app.store.GetItem(ctx, movie)
	if err != nil || item.LibraryID != "kids" || item.Path != filepath.Join(newMovie, "Ferris.mkv") {
		t.Fatalf("moved movie row = %+v %v", item, err)
	}
	var nfo, poster string
	db.QueryRowContext(ctx, `SELECT nfo_path, poster_path FROM media_items WHERE id = ?`, movie).Scan(&nfo, &poster)
	if nfo != filepath.Join(newMovie, "movie.nfo") || poster != filepath.Join(newMovie, "poster.jpg") {
		t.Fatalf("sidecar paths = %q %q", nfo, poster)
	}
	var snapshots, events int
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM studio_metadata`).Scan(&snapshots)
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM library_events WHERE resource = ? AND
		((library_id = 'movies' AND topic = 'library.item.removed') OR (library_id = 'kids' AND topic = 'library.item.added'))`, itoa(movie)).Scan(&events)
	if snapshots != 0 || events != 2 {
		t.Fatalf("studio snapshots = %d, move events = %d", snapshots, events)
	}
	if p, err := app.store.Progress(ctx, viewer.ID, movie); err != nil || p.PositionMS != 1000 {
		t.Fatalf("movie progress = %+v %v", p, err)
	}

	// Show: folder, show and season rows, progress and the show watchlist entry.
	if rec := call(adminTok, "POST", "/api/cinnamon/move", `{"libraryId":"tv","showTitle":"Dark","destination":"qtv"}`); rec.Code != 200 {
		t.Fatalf("show move = %d %s", rec.Code, rec.Body)
	}
	newShow := filepath.Join(dir("QTV"), "Dark (2017)")
	if _, err := os.Stat(filepath.Join(newShow, "tvshow.nfo")); err != nil {
		t.Fatalf("show nfo not moved: %v", err)
	}
	if eps, _ := app.store.ListEpisodes(ctx, "qtv", "Dark", -1); len(eps) != 2 || !strings.HasPrefix(eps[0].Path, newShow+string(filepath.Separator)) || !strings.HasPrefix(eps[1].Path, newShow+string(filepath.Separator)) {
		t.Fatalf("moved episodes = %+v", eps)
	}
	if eps, _ := app.store.ListEpisodes(ctx, "tv", "Dark", -1); len(eps) != 0 {
		t.Fatalf("episodes left behind: %d", len(eps))
	}
	var showNFO, seasonPoster string
	if err := db.QueryRowContext(ctx, `SELECT nfo_path FROM media_shows WHERE library_id = 'qtv' AND show_title = 'Dark'`).Scan(&showNFO); err != nil ||
		showNFO != filepath.Join(newShow, "tvshow.nfo") {
		t.Fatalf("show row = %q %v", showNFO, err)
	}
	if err := db.QueryRowContext(ctx, `SELECT poster_path FROM media_seasons WHERE library_id = 'qtv' AND show_title = 'Dark'`).Scan(&seasonPoster); err != nil ||
		seasonPoster != filepath.Join(newShow, "Season 1", "poster.jpg") {
		t.Fatalf("season row = %q %v", seasonPoster, err)
	}
	if p, err := app.store.Progress(ctx, viewer.ID, ep1); err != nil || p.PositionMS != 60000 {
		t.Fatalf("episode progress = %+v %v", p, err)
	}
	var key, lib string
	if err := db.QueryRowContext(ctx, `SELECT watch_key, library_id FROM user_watchlist WHERE user_id = ?`, viewer.ID).Scan(&key, &lib); err != nil ||
		key != "show:qtv:dark" || lib != "qtv" {
		t.Fatalf("watchlist = %q %q %v", key, lib, err)
	}
	if err := app.store.DeleteShowWatchlist(ctx, viewer.ID, "qtv", "Dark"); err != nil {
		t.Fatal(err)
	}
	var left int
	db.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_watchlist`).Scan(&left)
	if left != 0 {
		t.Fatal("watchlist key does not match the store's key after the move")
	}
}
