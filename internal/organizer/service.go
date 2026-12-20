package organizer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"popcorn/internal/config"
	"popcorn/internal/media"
	"popcorn/internal/nasagent"
)

// Release states shown in the inbox.
const (
	StatusNew       = "new"
	StatusPartial   = "partial"
	StatusInLibrary = "in_library"
	StatusReview    = "review"
	StatusIgnored   = "ignored"
	StatusBusy      = "busy"
	StatusSkipped   = "skipped"
)

const matchWorkers = 4

// Match is the identity a release was given.
type Match struct {
	Candidate
	Confident bool `json:"confident"`
	Chosen    bool `json:"chosen,omitempty"` // picked by hand
}

// FileChoice is a manual correction for one file.
type FileChoice struct {
	Season     *int `json:"season,omitempty"`
	Episode    *int `json:"episode,omitempty"`
	EpisodeEnd *int `json:"episodeEnd,omitempty"`
	Excluded   bool `json:"excluded,omitempty"`
	// Auto says the number was worked out ("title" or "number"), not typed.
	Auto string `json:"auto,omitempty"`
}

// Choice is everything the user decided about a release.
type Choice struct {
	Kind      string                `json:"kind,omitempty"` // "movie" or "tv"
	TMDbID    int                   `json:"tmdbId,omitempty"`
	LibraryID string                `json:"libraryId,omitempty"`
	Skip      bool                  `json:"skip,omitempty"` // not importing this one (for now)
	Files     map[string]FileChoice `json:"files,omitempty"`
}

type entry struct {
	Release
	Match      *Match `json:"match,omitempty"`
	Status     string `json:"status"`
	StatusText string `json:"statusText,omitempty"`
	MatchError string `json:"matchError,omitempty"`
	choice     *Choice
}

// Summary is one inbox row.
type Summary struct {
	ID           string   `json:"id"`
	Entry        string   `json:"entry"`
	Kind         string   `json:"kind"`
	Reason       string   `json:"reason,omitempty"`
	Title        string   `json:"title"`
	Year         int      `json:"year,omitempty"`
	Seasons      []int    `json:"seasons,omitempty"`
	EpisodeLabel string   `json:"episodeLabel,omitempty"`
	Quality      string   `json:"quality,omitempty"`
	FileCount    int      `json:"fileCount"`
	Archived     bool     `json:"archived,omitempty"`
	Manual       bool     `json:"manual,omitempty"`
	Incoming     bool     `json:"incoming,omitempty"`
	Problems     []string `json:"problems,omitempty"`
	Size         int64    `json:"size"`
	ModTime      int64    `json:"modTime"`
	Match        *Match   `json:"match,omitempty"`
	Status       string   `json:"status"`
	StatusText   string   `json:"statusText,omitempty"`
}

// State is the whole inbox.
type State struct {
	Incoming        string         `json:"incoming,omitempty"`
	DefaultIncoming string         `json:"defaultIncoming,omitempty"`
	IncomingCustom  bool           `json:"incomingCustom,omitempty"`
	Folders         []string       `json:"folders"`
	Libraries   []StudioLib    `json:"libraries,omitempty"`
	TMDb        bool           `json:"tmdb"`
	Scanning   bool           `json:"scanning"`
	Matching   bool           `json:"matching"`
	MatchDone  int            `json:"matchDone"`
	MatchTotal int            `json:"matchTotal"`
	ScannedAt  string         `json:"scannedAt,omitempty"`
	Error      string         `json:"error,omitempty"`
	Counts      map[string]int `json:"counts"`
	Releases    []Summary      `json:"releases"`
	Jobs        []JobView      `json:"jobs"`
	UpkeepCount int            `json:"upkeepCount,omitempty"`
}

// Options wires the service to the server.
type Options struct {
	Agent *nasagent.Agent
	OnMetadataCommit func()
	DB        *sql.DB
	Log       *slog.Logger
	TMDb      TMDb // nil when no key is configured
	Libraries     []config.Library
	Items         func(context.Context) ([]media.Item, error)
	ItemByID      func(context.Context, int64) (media.Item, error)
	EpisodesByDir func(context.Context, string) ([]media.Item, error)
	ShowTMDbID   func(ctx context.Context, libraryID, show string) string
	Lister    ArchiveLister
	// ScanPaths has the library scanner pick up published folders.
	ScanPaths func(lib config.Library, paths []string)
	// Indexed reports whether the scanner has all these files yet.
	Indexed func(ctx context.Context, paths []string) bool
	// Probe and FetchImage default to ffprobe and TMDb's image server.
	Probe         func(ctx context.Context, path string) (time.Duration, error)
	FetchImage    func(ctx context.Context, path string) ([]byte, error)
	FetchWikidata func(ctx context.Context, name string, tmdbPersonID int) ([]byte, error)
	// FetchTheme returns a show's theme by TMDb id, nil if there is none.
	FetchTheme func(ctx context.Context, tmdb int) ([]byte, error)
	// FetchTrailer saves a movie's trailer to dest, reporting whether one existed.
	FetchTrailer func(ctx context.Context, tmdb int, dest string) (bool, error)
	// FFmpeg, FFprobe, and YtDlp are the external tool binaries.
	FFmpeg           string
	FFprobe          string
	YtDlp            string
	YtDlpCookies     string
	DownloadTrailers    *bool
	DownloadThemes      *bool
	// FillNewTitles runs Fill Missing on new titles that have no provider IDs.
	FillNewTitles       bool
	NFOLanguage         string
	NFOFallbackLanguage *string
	// ActorsDir is the optional shared directory for actor portraits.
	// When empty, portraits fall back to per-title .actors/ folders.
	ActorsDir string
	// IMDbCachePath enables daily IMDb ratings for new titles.
	IMDbCachePath string
	// FetchIMDb returns IMDb's gzipped ratings export.
	FetchIMDb func(ctx context.Context) (io.ReadCloser, error)
	// FanartKey enables fanart.tv as the first source for logos.
	FanartKey   string
	FetchFanart func(ctx context.Context, kind string, id int) (fanartArt, error)
	// TVDbKey enables TheTVDB v4 API as a fallback for TV shows missing from TMDb.
	TVDbKey string
}

// Service keeps the current view of the download folders.
type Service struct {
	agent *nasagent.Agent
	onMetadataCommit func()
	db      *sql.DB
	log     *slog.Logger
	tmdb    TMDb
	tvdb    *tvdbClient
	libs          []config.Library
	items         func(context.Context) ([]media.Item, error)
	itemByID      func(context.Context, int64) (media.Item, error)
	episodesByDir func(context.Context, string) ([]media.Item, error)
	showTMDbID func(ctx context.Context, libraryID, show string) string
	lister  ArchiveLister

	scanPaths   func(lib config.Library, paths []string)
	indexed     func(ctx context.Context, paths []string) bool
	probe         func(ctx context.Context, path string) (time.Duration, error)
	fetchImage    func(ctx context.Context, path string) ([]byte, error)
	fetchWikidata func(ctx context.Context, name string, tmdbPersonID int) ([]byte, error)
	fetchTheme   func(ctx context.Context, tmdb int) ([]byte, error)
	fetchTrailer func(ctx context.Context, tmdb int, dest string) (bool, error)
	fetchFanart  func(ctx context.Context, kind string, id int) (fanartArt, error)
	wake        chan struct{}
	running     *runningJob
	ffmpeg           string
	ffprobe          string
	ytdlp            string
	ytdlpCookies     string
	actorsDir        string
	downloadTrailers bool
	downloadThemes   bool
	fillNewTitles    bool
	nfoLang          string
	nfoFallback      string
	themeMu     sync.Mutex
	lastThemeAt time.Time
	info        infoCache
	upkeep      upkeepRuntime
	imdb        imdbCache
	fetchIMDb   func(ctx context.Context) (io.ReadCloser, error)
	baseCtx     context.Context // the server's lifetime; scans outlive any request or job

	mu         sync.RWMutex
	folders    []string
	entries    map[string]*entry
	settled    map[string]time.Time // paths atomically delivered (e.g. via /api/acquisition/arrived)
	index      *Index
	scanning   bool
	again      bool
	matching   bool
	matchDone  int
	matchTotal int
	scannedAt  time.Time
	lastErr    string
	recheck    bool
	lastViewed atomic.Int64

	incoming         string // active incoming folder, "" when disabled or none
	incomingCustom   bool   // true when inbox.incoming is explicitly set in app_settings
	incomingOverride string // custom path, or "" when explicitly disabled
	exportMu         sync.Mutex
	exportWake       chan struct{}
	lastExport       time.Time
	storageProgress  atomic.Pointer[StorageProgress]
	revision         atomic.Int64
	pulseMu   sync.Mutex
	pulseAt   time.Time
	pulseScan time.Time
	pulseSig  string

	studioCacheMu  sync.Mutex
	studioCache    *StudioCatalog
	studioCacheAt  time.Time
	studioCacheRev int64
}

// InvalidateStudioCatalog drops the cached Studio catalog snapshot so the next
// StudioCatalog call rebuilds it from current DB/filesystem state.
func (s *Service) InvalidateStudioCatalog() {
	s.studioCacheMu.Lock()
	s.studioCache = nil
	s.studioCacheMu.Unlock()
}

func (s *Service) patchStudioCacheTitle(row StudioTitle) {
	rev := s.revision.Load()
	s.studioCacheMu.Lock()
	defer s.studioCacheMu.Unlock()
	if s.studioCache == nil {
		return
	}
	for i := range s.studioCache.Titles {
		if s.studioCache.Titles[i].ID == row.ID {
			cloned := make([]StudioTitle, len(s.studioCache.Titles))
			copy(cloned, s.studioCache.Titles)
			cloned[i] = row
			if row.Title != s.studioCache.Titles[i].Title {
				sortStudioTitles(cloned)
			}
			next := *s.studioCache
			next.Titles = cloned
			s.studioCache = &next
			s.studioCacheRev = rev
			s.studioCacheAt = time.Now()
			return
		}
	}
}

// recheckWhileViewed limits automatic rescans to when someone is using the page.
const recheckWhileViewed = 10 * time.Minute

// New loads the saved settings.
func New(ctx context.Context, opts Options) *Service {
	s := &Service{
		agent:            opts.Agent,
		exportWake:       make(chan struct{}, 1),
		onMetadataCommit: opts.OnMetadataCommit,
		db: opts.DB, log: opts.Log, tmdb: opts.TMDb, libs: opts.Libraries,
		items: opts.Items, itemByID: opts.ItemByID, episodesByDir: opts.EpisodesByDir, showTMDbID: opts.ShowTMDbID, lister: opts.Lister,
		entries:   map[string]*entry{},
		scanPaths: opts.ScanPaths, indexed: opts.Indexed, probe: opts.Probe, fetchImage: opts.FetchImage, fetchTheme: opts.FetchTheme, fetchTrailer: opts.FetchTrailer,
	}
	s.baseCtx = ctx
	s.imdb.path = opts.IMDbCachePath
	s.fetchIMDb = opts.FetchIMDb
	if s.fetchIMDb == nil {
		s.fetchIMDb = downloadIMDbRatings
	}
	s.ffmpeg = opts.FFmpeg
	if s.ffmpeg == "" {
		s.ffmpeg = "ffmpeg"
	}
	s.ffprobe = opts.FFprobe
	if s.ffprobe == "" {
		s.ffprobe = "ffprobe"
	}
	s.ytdlp = opts.YtDlp
	if s.ytdlp == "" {
		s.ytdlp = "yt-dlp"
	}
	s.ytdlpCookies = strings.TrimSpace(opts.YtDlpCookies)
	s.actorsDir = strings.TrimSpace(opts.ActorsDir)
	s.downloadTrailers = opts.DownloadTrailers == nil || *opts.DownloadTrailers
	s.downloadThemes = opts.DownloadThemes == nil || *opts.DownloadThemes
	s.fillNewTitles = opts.FillNewTitles
	s.nfoLang = config.NormalizeLanguageTag(opts.NFOLanguage)
	if s.nfoLang == "" {
		s.nfoLang = "de-DE"
	}
	if opts.NFOFallbackLanguage != nil {
		s.nfoFallback = config.NormalizeLanguageTag(*opts.NFOFallbackLanguage)
	} else {
		s.nfoFallback = "en-US"
	}
	if strings.EqualFold(s.nfoFallback, s.nfoLang) {
		s.nfoFallback = ""
	}
	if s.probe == nil {
		s.probe = func(ctx context.Context, path string) (time.Duration, error) {
			s.mu.RLock()
			ffprobe := s.ffprobe
			s.mu.RUnlock()
			return probeVideoWith(ctx, ffprobe, path)
		}
	}
	if s.fetchImage == nil {
		s.fetchImage = downloadImage
	}
	s.fetchWikidata = opts.FetchWikidata
	if s.fetchWikidata == nil && opts.FetchImage == nil {
		s.fetchWikidata = s.downloadWikidataPortrait
	}
	if s.fetchTheme == nil {
		s.fetchTheme = s.downloadTheme
	}
	if s.fetchTrailer == nil {
		s.fetchTrailer = s.downloadTrailer
	}
	s.fetchFanart = opts.FetchFanart
	if key := strings.TrimSpace(opts.FanartKey); s.fetchFanart == nil && key != "" {
		s.fetchFanart = func(ctx context.Context, kind string, id int) (fanartArt, error) {
			return fetchFanart(ctx, key, kind, id)
		}
	}
	s.tvdb = newTVDbClient(opts.TVDbKey)
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'inbox.folders'`).Scan(&raw); err == nil {
		_ = json.Unmarshal([]byte(raw), &s.folders)
	}
	var incRaw string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = 'inbox.incoming'`).Scan(&incRaw); err == nil {
		s.incomingCustom = true
		s.incomingOverride = strings.TrimSpace(incRaw)
	}
	s.loadAuditCache(ctx)
	s.incoming = incomingFolder(s)
	return s
}

// UpdateConfig hot-reloads libraries, TMDb, Fanart key, external tool paths, and actorsDir.
func (s *Service) UpdateConfig(libs []config.Library, tmdb TMDb, fanartKey, ffmpeg, ffprobe, ytdlp, ytdlpCookies, actorsDir string) {
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	if ytdlp == "" {
		ytdlp = "yt-dlp"
	}
	s.mu.Lock()
	s.libs = append([]config.Library(nil), libs...)
	s.tmdb = tmdb
	s.ffmpeg = ffmpeg
	s.ffprobe = ffprobe
	s.ytdlp = ytdlp
	s.ytdlpCookies = strings.TrimSpace(ytdlpCookies)
	s.actorsDir = strings.TrimSpace(actorsDir)
	if key := strings.TrimSpace(fanartKey); key != "" {
		s.fetchFanart = func(ctx context.Context, kind string, id int) (fanartArt, error) {
			return fetchFanart(ctx, key, kind, id)
		}
	} else {
		s.fetchFanart = nil
	}
	s.incoming = incomingFolder(s)
	s.index = nil
	s.mu.Unlock()
	s.InvalidateStudioCatalog()
}

func (s *Service) sharedActorsDir() string {
	s.mu.RLock()
	dir := s.actorsDir
	s.mu.RUnlock()
	return dir
}

// SetExtraDownloads updates whether trailers (trailer.mp4) and TV theme songs (theme.mp3)
// should be downloaded during imports and Fill Missing passes.
func (s *Service) SetExtraDownloads(trailers, themes bool) {
	s.mu.Lock()
	s.downloadTrailers = trailers
	s.downloadThemes = themes
	s.mu.Unlock()
	s.InvalidateStudioCatalog()
}

// SetFillNewTitles updates whether new titles without provider IDs are filled
// in automatically after a scan adds them.
func (s *Service) SetFillNewTitles(on bool) {
	s.mu.Lock()
	s.fillNewTitles = on
	s.mu.Unlock()
}

func (s *Service) fillNewTitlesEnabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.fillNewTitles
}

// SetTVDbKey hot-reloads the optional TheTVDB v4 API key.
func (s *Service) SetTVDbKey(key string) {
	c := newTVDbClient(key)
	s.mu.Lock()
	s.tvdb = c
	s.mu.Unlock()
}

func (s *Service) tvdbClient() *tvdbClient {
	s.mu.RLock()
	c := s.tvdb
	s.mu.RUnlock()
	return c
}

func (s *Service) trailersEnabled() bool {
	s.mu.RLock()
	v := s.downloadTrailers
	s.mu.RUnlock()
	return v
}

func (s *Service) themesEnabled() bool {
	s.mu.RLock()
	v := s.downloadThemes
	s.mu.RUnlock()
	return v
}

// SetNFOLanguages updates the primary and fallback BCP-47 language tags used
// when fetching TMDb metadata for NFOs, rescrapes, episode titles, and trailers.
func (s *Service) SetNFOLanguages(primary, fallback string) {
	p := config.NormalizeLanguageTag(primary)
	if p == "" {
		p = "de-DE"
	}
	f := config.NormalizeLanguageTag(fallback)
	if strings.EqualFold(f, p) {
		f = ""
	}
	s.mu.Lock()
	s.nfoLang = p
	s.nfoFallback = f
	s.mu.Unlock()
}

func (s *Service) nfoLanguages() (primary, fallback string) {
	s.mu.RLock()
	primary, fallback = s.nfoLang, s.nfoFallback
	s.mu.RUnlock()
	if primary == "" {
		primary = "de-DE"
	}
	if strings.EqualFold(fallback, primary) {
		fallback = ""
	}
	return primary, fallback
}

func (s *Service) nfoCertCountries() []string {
	primary, fallback := s.nfoLanguages()
	var out []string
	if c := langCountry(primary); c != "" {
		out = append(out, c)
	}
	if c := langCountry(fallback); c != "" && !contains(out, c) {
		out = append(out, c)
	}
	return out
}

func (s *Service) actorSearchDirs(titleDir string) []string {
	var dirs []string
	if shared := s.sharedActorsDir(); shared != "" {
		dirs = append(dirs, shared)
	}
	if titleDir != "" {
		dirs = append(dirs, filepath.Join(titleDir, ".actors"))
	}
	return dirs
}

func (s *Service) findLocalActorThumb(name, titleDir string) string {
	dirs := s.actorSearchDirs(titleDir)
	if len(dirs) == 0 {
		return ""
	}
	return media.FindActorThumb(name, dirs...)
}

func (s *Service) ytdlpTools() (ytdlp, ffmpeg, cookies string) {
	s.mu.RLock()
	ytdlp, ffmpeg, cookies = s.ytdlp, s.ffmpeg, s.ytdlpCookies
	s.mu.RUnlock()
	return ytdlp, ffmpeg, cookies
}

// IncomingDir returns the active incoming folder (or "" if disabled).
func (s *Service) IncomingDir() string {
	s.mu.RLock()
	inc := s.incoming
	s.mu.RUnlock()
	return inc
}

// DefaultIncomingDir returns the auto-detected incoming folder for the current libraries.
func (s *Service) DefaultIncomingDir() string {
	s.mu.RLock()
	libs := append([]config.Library(nil), s.libs...)
	s.mu.RUnlock()
	return defaultIncomingFolderForLibs(libs)
}

// IncomingCustom reports whether the user has explicitly overridden or disabled
// the incoming folder via inbox.incoming.
func (s *Service) IncomingCustom() bool {
	s.mu.RLock()
	custom := s.incomingCustom
	s.mu.RUnlock()
	return custom
}

// SetIncoming overrides or disables the auto-watched incoming folder, or resets
// it back to the auto-detected common library parent when resetToDefault is true.
func (s *Service) SetIncoming(ctx context.Context, path string, resetToDefault bool) error {
	if resetToDefault {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM app_settings WHERE key = 'inbox.incoming'`); err != nil {
			return err
		}
		s.mu.Lock()
		s.incomingCustom = false
		s.incomingOverride = ""
		s.incoming = incomingFolder(s)
		s.entries = map[string]*entry{}
		s.mu.Unlock()
		s.pulseMu.Lock()
		s.pulseSig = ""
		s.pulseMu.Unlock()
		s.revision.Add(1)
		return nil
	}
	clean := strings.TrimSpace(path)
	if clean != "" {
		if !filepath.IsAbs(clean) {
			return fmt.Errorf("%s: use an absolute path", clean)
		}
		clean = filepath.Clean(clean)
		s.mu.RLock()
		libs := append([]config.Library(nil), s.libs...)
		s.mu.RUnlock()
		if pathOverlapsLibs(clean, libs) {
			return fmt.Errorf("%s: overlaps a configured library", clean)
		}
		if info, err := os.Stat(clean); err == nil {
			if !info.IsDir() {
				return fmt.Errorf("%s: not a folder", clean)
			}
		} else if errors.Is(err, os.ErrNotExist) {
			// Verify parent exists so a mistyped mount path isn't silently accepted.
			if pinfo, perr := os.Stat(filepath.Dir(clean)); perr != nil || !pinfo.IsDir() {
				return fmt.Errorf("%s: parent folder not found on the server", filepath.Dir(clean))
			}
		} else {
			return fmt.Errorf("%s: %w", clean, err)
		}
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO app_settings(key, value) VALUES ('inbox.incoming', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, clean); err != nil {
		return err
	}
	s.mu.Lock()
	s.incomingCustom = true
	s.incomingOverride = clean
	s.incoming = clean
	s.entries = map[string]*entry{}
	s.mu.Unlock()
	s.pulseMu.Lock()
	s.pulseSig = ""
	s.pulseMu.Unlock()
	s.revision.Add(1)
	return nil
}

// Folders returns the configured download folders.
func (s *Service) Folders() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string{}, s.folders...)
}

// SetFolders validates and saves the download folders. A folder inside a
// library (or containing one) is refused: the inbox would offer the library
// to itself.
func (s *Service) SetFolders(ctx context.Context, folders []string) error {
	clean := make([]string, 0, len(folders))
	seen := map[string]bool{}
	for _, f := range folders {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if !filepath.IsAbs(f) {
			return fmt.Errorf("%s: use an absolute path", f)
		}
		f = filepath.Clean(f)
		info, err := os.Stat(f)
		if err != nil {
			return fmt.Errorf("%s: folder not found on the server", f)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s: not a folder", f)
		}
		if _, err := os.ReadDir(f); err != nil {
			return fmt.Errorf("%s: cannot be read by the server", f)
		}
		for _, l := range s.libs {
			root := filepath.Clean(l.Path)
			if f == root || strings.HasPrefix(f, root+string(filepath.Separator)) || strings.HasPrefix(root, f+string(filepath.Separator)) {
				return fmt.Errorf("%s: overlaps the library %q", f, l.Name)
			}
		}
		if !seen[f] {
			seen[f] = true
			clean = append(clean, f)
		}
	}
	data, _ := json.Marshal(clean)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO app_settings(key, value) VALUES ('inbox.folders', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, string(data)); err != nil {
		return err
	}
	// The picker keeps opening where the downloads are, even once unwatched.
	if old := s.Folders(); len(old) > 0 && (len(clean) == 0 || clean[0] != old[0]) {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO app_settings(key, value) VALUES ('inbox.browseStart', ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, old[0])
	}
	s.mu.Lock()
	s.folders = clean
	s.entries = map[string]*entry{}
	s.scannedAt = time.Time{}
	s.mu.Unlock()
	return nil
}

// Refresh starts a scan unless one is running, in which case another follows.
// The scan runs for the server's lifetime, whoever asked for it: tying it to a
// request or a job would cancel it the moment that one ended.
func (s *Service) Refresh(context.Context) {
	ctx := s.baseCtx
	s.mu.Lock()
	if s.scanning {
		s.again = true
		s.mu.Unlock()
		return
	}
	s.scanning = true
	s.mu.Unlock()
	go s.run(ctx)
}

// MarkSettled records a path as already completely written (for example after
// an atomic rename from an external grabber) so the next scan does not hold it
// in "Settling" for settleTime. Partial files (.part, .!qb) still block.
func (s *Service) MarkSettled(path string) {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == "" || clean == "." {
		return
	}
	now := time.Now()
	s.mu.Lock()
	if s.settled == nil {
		s.settled = map[string]time.Time{}
	}
	for k, ts := range s.settled {
		if now.Sub(ts) > 15*time.Minute {
			delete(s.settled, k)
		}
	}
	s.settled[clean] = now
	s.mu.Unlock()
}

func (s *Service) isSettled(path string) bool {
	clean := filepath.Clean(path)
	s.mu.RLock()
	ts, ok := s.settled[clean]
	s.mu.RUnlock()
	return ok && time.Since(ts) <= 15*time.Minute
}

// RefreshIfStale scans when the view is older than maxAge, or when a previously
// "busy" (settling) release is due to be rechecked.
func (s *Service) RefreshIfStale(ctx context.Context, maxAge time.Duration) {
	s.lastViewed.Store(time.Now().UnixNano())
	s.mu.RLock()
	hasFolders := len(s.folders) > 0 || s.incoming != ""
	scanning := s.scanning
	scannedAt := s.scannedAt
	recheck := s.recheck
	anyBusy := false
	for _, e := range s.entries {
		if e.Busy {
			anyBusy = true
			break
		}
	}
	s.mu.RUnlock()
	if !hasFolders || scanning {
		return
	}
	if time.Since(scannedAt) > maxAge || (anyBusy && time.Since(scannedAt) >= settleTime) {
		s.Refresh(ctx)
		return
	}
	if anyBusy && !recheck {
		s.scheduleRecheck(ctx)
	}
}

func (s *Service) run(ctx context.Context) {
	for {
		err := s.scan(ctx)
		s.mu.Lock()
		s.lastErr = ""
		if err != nil && !errors.Is(err, context.Canceled) {
			s.lastErr = err.Error()
			s.log.Warn("inbox scan failed", "error", err)
		}
		if s.again && ctx.Err() == nil {
			s.again = false
			s.mu.Unlock()
			continue
		}
		s.scanning, s.again = false, false
		s.mu.Unlock()
		s.revision.Add(1)
		s.scheduleRecheck(ctx)
		s.signal() // jobs queued before a restart were waiting for this scan
		return
	}
}

// scheduleRecheck looks again once a download still being written has had time
// to settle, so it moves on from "Downloading" without another manual rescan.
func (s *Service) scheduleRecheck(ctx context.Context) {
	if ctx.Err() != nil || time.Since(time.Unix(0, s.lastViewed.Load())) > recheckWhileViewed {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	busy := false
	for _, e := range s.entries {
		if e.Busy {
			busy = true
			break
		}
	}
	if !busy || s.recheck {
		return
	}
	s.recheck = true
	time.AfterFunc(settleTime+settleTime/10, func() {
		s.mu.Lock()
		s.recheck = false
		s.mu.Unlock()
		if ctx.Err() == nil {
			s.Refresh(ctx)
		}
	})
}

func (s *Service) buildIndex(ctx context.Context) (*Index, error) {
	items, err := s.items(ctx)
	if err != nil {
		return nil, err
	}
	return BuildIndex(items, s.libs, func(libraryID, show string) string { if s.showTMDbID==nil{return ""};return s.showTMDbID(ctx, libraryID, show) }), nil
}

func (s *Service) scan(ctx context.Context) error {
	started := time.Now()
	folders := s.scanFolders()
	idx, err := s.buildIndex(ctx)
	if err != nil {
		return err
	}
	choices := s.loadChoices(ctx)
	fresh := map[string]*entry{}
	var firstErr error
	for _, folder := range folders {
		releases, err := Detect(ctx, folder, s.lister, time.Now())
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", folder, err)
			}
			// A folder that can't be read right now (an unmounted disk) keeps
			// what was known about it rather than emptying the inbox.
			s.mu.RLock()
			for id, old := range s.entries {
				if old.Folder == folder && !old.Manual {
					fresh[id] = old
				}
			}
			s.mu.RUnlock()
			continue
		}
		for _, r := range releases {
			inc := s.IncomingDir()
			r.Incoming = inc != "" && folder == inc
			if r.Busy && !r.partial && s.isSettled(filepath.Join(r.Folder, r.Entry)) {
				r.Busy = false
			}
			e := &entry{Release: r, choice: choices[r.ID]}
			applyFileChoices(e)
			fresh[r.ID] = e
		}
	}
	for _, path := range s.manualPaths(ctx) {
		// A path that is gone (moved, deleted) simply drops out of the view.
		if r, ok := DetectPath(ctx, path, s.lister, time.Now()); ok {
			if r.Busy && !r.partial && s.isSettled(path) {
				r.Busy = false
			}
			e := &entry{Release: r, choice: choices[r.ID]}
			applyFileChoices(e)
			fresh[r.ID] = e
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	for id, e := range fresh {
		// Keep what is known about an unchanged release while it is rematched.
		if old := s.entries[id]; old != nil {
			e.Match = old.Match
		}
		e.judge(idx)
	}
	s.entries, s.index = fresh, idx
	s.scannedAt = time.Now()
	todo := make([]*entry, 0, len(fresh))
	for _, e := range fresh {
		if e.Kind != KindIgnored {
			todo = append(todo, e)
		}
	}
	s.matching, s.matchDone, s.matchTotal = s.tmdb != nil, 0, len(todo)
	s.mu.Unlock()
	if s.tmdb != nil {
		s.matchAll(ctx, todo, idx)
	}
	s.mu.Lock()
	s.matching = false
	s.mu.Unlock()
	s.log.Info("inbox scan finished", "folders", len(folders), "releases", len(fresh), "elapsed", time.Since(started).Round(time.Millisecond))
	return firstErr
}

func (s *Service) matchAll(ctx context.Context, todo []*entry, idx *Index) {
	queue := make(chan *entry)
	var wg sync.WaitGroup
	for range matchWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range queue {
				m, matchErr := s.resolve(ctx, e)
				s.mu.Lock()
				e.Match, e.MatchError = m, ""
				if matchErr != nil {
					e.MatchError = matchErr.Error()
				}
				e.judge(idx)
				s.matchDone++
				s.mu.Unlock()
			}
		}()
	}
	for _, e := range todo {
		select {
		case queue <- e:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(queue)
	wg.Wait()
}

// resolve gives a release its identity: a hand-picked one wins.
func (s *Service) resolve(ctx context.Context, e *entry) (*Match, error) {
	s.mu.RLock()
	var c *Choice
	if e.choice != nil {
		cp := *e.choice
		c = &cp
	}
	r := e.Release
	s.mu.RUnlock()
	if c != nil && c.TMDbID > 0 && c.Kind != "" {
		d, err := s.withRetry(ctx, func() (Candidate, error) { return s.Details(ctx, c.Kind, c.TMDbID) })
		if err != nil {
			return nil, err
		}
		d.Score = 1
		return &Match{Candidate: d, Confident: true, Chosen: true}, nil
	}
	if c != nil && c.Kind != "" {
		r.Kind = KindMovie
		if c.Kind == "tv" {
			r.Kind = KindSeason
		}
	}
	var best *Candidate
	var confident bool
	_, err := s.withRetry(ctx, func() (Candidate, error) {
		var err error
		best, confident, err = s.bestMatch(ctx, &r)
		return Candidate{}, err
	})
	if err != nil || best == nil {
		return nil, err
	}
	return &Match{Candidate: *best, Confident: confident}, nil
}

// withRetry rides out TMDb's short rate-limit windows.
func (s *Service) withRetry(ctx context.Context, fn func() (Candidate, error)) (Candidate, error) {
	var out Candidate
	var err error
	for attempt := range 3 {
		if out, err = fn(); err == nil || ctx.Err() != nil {
			return out, err
		}
		select {
		case <-time.After(time.Duration(attempt+1) * 1500 * time.Millisecond):
		case <-ctx.Done():
			return out, ctx.Err()
		}
	}
	return out, err
}

// applyFileChoices overlays manual episode numbers on the detected ones.
func applyFileChoices(e *entry) {
	if e.choice == nil {
		return
	}
	for i := range e.Files {
		c, ok := e.choice.Files[e.Files[i].Path]
		if !ok {
			continue
		}
		f := &e.Files[i]
		if c.Season != nil {
			f.Season = *c.Season
		}
		if c.Episode != nil {
			f.Episode, f.Numbered = *c.Episode, true
		}
		if c.EpisodeEnd != nil {
			f.EpisodeEnd = *c.EpisodeEnd
		}
	}
}

func (e *entry) excluded(path string) bool {
	return e.choice != nil && e.choice.Files[path].Excluded
}

func (e *entry) treatedAs() string {
	if e.choice != nil && e.choice.Kind != "" {
		return e.choice.Kind
	}
	if e.Match != nil {
		return e.Match.Kind
	}
	switch e.Kind {
	case KindMovie:
		return "movie"
	case KindEpisode, KindSeason, KindSeries:
		return "tv"
	}
	return ""
}

// judge decides the inbox state from the release, its match and the library.
func (e *entry) judge(idx *Index) {
	e.StatusText = ""
	if e.choice != nil && e.choice.Skip {
		e.Status, e.StatusText = StatusSkipped, "Skipped"
		return
	}
	if e.Kind == KindIgnored {
		e.Status, e.StatusText = StatusIgnored, e.Reason
		return
	}
	if e.Busy {
		e.Status, e.StatusText = StatusBusy, "Still downloading"
		return
	}
	if len(e.Problems) > 0 && e.Archived && e.choice == nil {
		e.Status, e.StatusText = StatusReview, e.Problems[0]
		return
	}
	switch e.treatedAs() {
	case "movie":
		e.judgeMovie(idx)
	case "tv":
		e.judgeShow(idx)
	default:
		e.reviewState()
	}
}

// trusted reports whether the match may decide things. A weak guess must not
// say "you own this" or choose a folder: that would hide a film you don't have
// or file episodes into the wrong show. One exception: a guess whose library
// entry carries the release's own name is confirmed by that name, which is how
// a German release finds a title TMDb lists under its English name.
func (e *entry) trusted(localTitle string) bool {
	if e.Match == nil {
		return false
	}
	return e.Match.Confident || (localTitle != "" && nameSimilarity(e.Title, localTitle) >= 0.85)
}

func (e *entry) judgeMovie(idx *Index) {
	if e.Match != nil {
		if have := idx.Movie(e.Match.ID); have != nil && e.trusted(have.Title) && (e.Year == 0 || have.Year == 0 || abs(e.Year-have.Year) <= 1) {
			e.Status, e.StatusText = StatusInLibrary, "In your library"
			return
		}
	}
	if e.Match != nil && e.Match.Confident {
		e.Status, e.StatusText = StatusNew, "New movie"
		return
	}
	e.reviewState()
	if e.Match != nil {
		if have := idx.Movie(e.Match.ID); have != nil {
			e.StatusText = "Probably in your library: " + have.Title
			return
		}
	}
	if hint := idx.MovieByName(e.Title, e.Year); hint != nil {
		e.StatusText = "Maybe in your library: " + hint.Title
	}
}

func (e *entry) judgeShow(idx *Index) {
	var show *LibShow
	if e.Match != nil {
		if s := idx.ShowByID(e.Match.ID); s != nil && e.trusted(s.Title) {
			show = s
		} else if e.Match.Confident {
			show = idx.Show(e.Match.ID, e.Match.Title, e.Match.OriginalTitle, e.Title)
		}
	}
	if show == nil && (e.Match == nil || !e.Match.Confident) {
		e.reviewState()
		if e.Match != nil {
			if have := idx.ShowByID(e.Match.ID); have != nil {
				e.StatusText = "Probably your show: " + have.Title
				return
			}
		}
		if hint := idx.ShowByName(e.Title); hint != nil {
			e.StatusText = "Maybe your show: " + hint.Title
		}
		return
	}
	total, have, unnumbered, duplicates := 0, 0, 0, 0
	seen := map[[2]int]bool{}
	for _, f := range e.Files {
		if e.excluded(f.Path) {
			continue
		}
		if !f.Numbered {
			unnumbered++
			continue
		}
		for n := f.Episode; n <= max(f.EpisodeEnd, f.Episode); n++ {
			if seen[[2]int{f.Season, n}] {
				duplicates++
				continue
			}
			seen[[2]int{f.Season, n}] = true
			total++
			if show != nil && show.Episodes[[2]int{f.Season, n}] {
				have++
			}
		}
	}
	switch {
	case unnumbered > 0:
		e.Status, e.StatusText = StatusReview, plural(unnumbered, "file")+" without an episode number"
	case duplicates > 0:
		e.Status, e.StatusText = StatusReview, "Several files for the same episode: leave the extras out"
	case show == nil:
		e.Status, e.StatusText = StatusNew, "New show"
	case total > 0 && have == total:
		e.Status, e.StatusText = StatusInLibrary, "In your library"
	case have > 0:
		e.Status, e.StatusText = StatusPartial, fmt.Sprintf("%s new, %d already there", plural(total-have, "episode"), have)
	default:
		e.Status, e.StatusText = StatusNew, plural(total, "new episode")
	}
}

func (e *entry) reviewState() {
	e.Status = StatusReview
	switch {
	case e.MatchError != "":
		e.StatusText = "Lookup failed"
	case e.Reason != "":
		e.StatusText = e.Reason
	case e.Match == nil:
		e.StatusText = "No match found"
	default:
		e.StatusText = "Unsure about this match"
	}
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

var reSummaryQuality = regexp.MustCompile(`(?i)(?:^|[._ \-\[(])(2160p|1080p|720p|576p|480p|4K|UHD)(?:$|[._ \-\])])`)

func summaryQuality(name string) string {
	m := reSummaryQuality.FindStringSubmatch(name)
	if m == nil {
		return ""
	}
	q := strings.ToLower(m[1])
	if q == "4k" || q == "uhd" {
		return "2160p"
	}
	return q
}

func summaryEpisodeLabel(e *entry) string {
	isTV := e.Kind == KindEpisode || e.Kind == KindSeason || e.Kind == KindSeries || (e.Match != nil && e.Match.Kind == "tv")
	if !isTV {
		return ""
	}
	type ep struct{ s, n, end int }
	var eps []ep
	seasons := map[int]bool{}
	for _, f := range e.Files {
		if f.Numbered {
			eps = append(eps, ep{s: f.Season, n: f.Episode, end: f.EpisodeEnd})
			seasons[f.Season] = true
		}
	}
	if len(eps) == 1 {
		x := eps[0]
		if x.end > x.n {
			return fmt.Sprintf("S%02dE%02d–E%02d", x.s, x.n, x.end)
		}
		return fmt.Sprintf("S%02dE%02d", x.s, x.n)
	}
	if len(eps) > 1 {
		sList := make([]int, 0, len(seasons))
		for s := range seasons {
			sList = append(sList, s)
		}
		sort.Ints(sList)
		if len(sList) == 1 {
			return fmt.Sprintf("S%02d · %d eps", sList[0], len(eps))
		}
		return fmt.Sprintf("S%02d–S%02d · %d eps", sList[0], sList[len(sList)-1], len(eps))
	}
	if len(e.Seasons) == 1 {
		return fmt.Sprintf("S%02d", e.Seasons[0])
	}
	if len(e.Seasons) > 1 {
		return fmt.Sprintf("S%02d–S%02d", e.Seasons[0], e.Seasons[len(e.Seasons)-1])
	}
	return ""
}

func (e *entry) summary() Summary {
	return Summary{
		ID: e.ID, Entry: e.Entry, Kind: e.Kind, Reason: e.Reason, Title: e.Title, Year: e.Year, Seasons: e.Seasons,
		EpisodeLabel: summaryEpisodeLabel(e), Quality: summaryQuality(e.Entry),
		FileCount: len(e.Files), Archived: e.Archived, Manual: e.Manual, Incoming: e.Incoming, Problems: e.Problems, Size: e.Size, ModTime: e.ModTime,
		Match: e.Match, Status: e.Status, StatusText: e.StatusText,
	}
}

// State returns the inbox, newest downloads first.
func (s *Service) State() State {
	s.lastViewed.Store(time.Now().UnixNano())
	s.mu.RLock()
	defer s.mu.RUnlock()
	libs := make([]StudioLib, 0, len(s.libs))
	for _, l := range s.libs {
		libs = append(libs, StudioLib{ID: l.ID, Name: l.Name, Type: l.Type, Path: l.Path})
	}
	st := State{
		Folders: append([]string{}, s.folders...), Libraries: libs, Incoming: s.incoming, DefaultIncoming: defaultIncomingFolderForLibs(s.libs), IncomingCustom: s.incomingCustom, TMDb: s.tmdb != nil, Scanning: s.scanning, Matching: s.matching,
		MatchDone: s.matchDone, MatchTotal: s.matchTotal, Error: s.lastErr, Counts: map[string]int{},
		Releases: make([]Summary, 0, len(s.entries)),
	}
	if !s.scannedAt.IsZero() {
		st.ScannedAt = s.scannedAt.UTC().Format(time.RFC3339)
	}
	for _, e := range s.entries {
		st.Counts[e.Status]++
		st.Releases = append(st.Releases, e.summary())
	}
	sort.Slice(st.Releases, func(i, j int) bool {
		if st.Releases[i].ModTime != st.Releases[j].ModTime {
			return st.Releases[i].ModTime > st.Releases[j].ModTime
		}
		return st.Releases[i].Entry < st.Releases[j].Entry
	})
	return st
}

// StateWithJobs is the inbox plus its import queue.
func (s *Service) StateWithJobs(ctx context.Context) State {
	st := s.State()
	st.Jobs = s.Jobs(ctx)
	s.upkeep.mu.Lock()
	for _, t := range s.upkeep.audit.List {
		if t.Missing.total() > 0 {
			st.UpkeepCount++
		}
	}
	s.upkeep.mu.Unlock()
	return st
}

func (s *Service) loadChoices(ctx context.Context) map[string]*Choice {
	out := map[string]*Choice{}
	rows, err := s.db.QueryContext(ctx, `SELECT release_id, choice_json FROM organizer_choices`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		if rows.Scan(&id, &raw) != nil {
			continue
		}
		var c Choice
		if json.Unmarshal([]byte(raw), &c) == nil {
			out[id] = &c
		}
	}
	return out
}

func (s *Service) manualPaths(ctx context.Context) []string {
	rows, err := s.db.QueryContext(ctx, `SELECT path FROM organizer_manual ORDER BY added_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			out = append(out, p)
		}
	}
	return out
}

// browseRoots are the only places the picker can look. It lists names only.
func (s *Service) browseRoots() []string {
	roots := []string{"/mnt", "/media", "/srv", "/home"}
	return append(roots, s.Folders()...)
}

func (s *Service) allowedPath(path string) bool {
	for _, root := range s.browseRoots() {
		if path == root || strings.HasPrefix(path, strings.TrimRight(root, "/")+"/") {
			return true
		}
	}
	return false
}

func (s *Service) insideLibrary(path string) bool {
	for _, l := range s.libs {
		root := filepath.Clean(l.Path)
		if path == root || strings.HasPrefix(path, root+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// BrowseEntry is one row of the file picker.
type BrowseEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size,omitempty"`
	Video bool   `json:"video,omitempty"`
}

// Browse is one folder in the file picker.
type Browse struct {
	Path    string        `json:"path"`
	Parent  string        `json:"parent,omitempty"`
	Entries []BrowseEntry `json:"entries"`
	Roots   []string      `json:"roots"`
}

// Browse lists folders, videos and archives. Other files are not shown, and
// nothing outside browseRoots can be listed.
func (s *Service) Browse(path string) (Browse, error) {
	var roots []string
	for _, r := range s.browseRoots() {
		if info, err := os.Stat(r); err == nil && info.IsDir() {
			roots = append(roots, r)
		}
	}
	sort.Strings(roots)
	if path == "" {
		var start string
		_ = s.db.QueryRow(`SELECT value FROM app_settings WHERE key = 'inbox.browseStart'`).Scan(&start)
		if f := s.Folders(); len(f) > 0 {
			path = f[0]
		} else if start != "" && exists(start) {
			path = start
		} else if len(roots) > 0 {
			path = roots[0]
		}
	}
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) || !s.allowedPath(path) {
		return Browse{}, fmt.Errorf("this location is not available")
	}
	list, err := os.ReadDir(path)
	if err != nil {
		return Browse{}, fmt.Errorf("cannot read this folder")
	}
	out := Browse{Path: path, Entries: []BrowseEntry{}, Roots: roots}
	if parent := filepath.Dir(path); parent != path && s.allowedPath(parent) {
		out.Parent = parent
	}
	for _, d := range list {
		if strings.HasPrefix(d.Name(), ".") {
			continue
		}
		full := filepath.Join(path, d.Name())
		info, err := os.Stat(full)
		if err != nil {
			continue
		}
		if info.IsDir() {
			out.Entries = append(out.Entries, BrowseEntry{Name: d.Name(), Path: full, Dir: true})
			continue
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if isVideoExt(ext) || ext == ".rar" || ext == ".zip" || ext == ".7z" {
			out.Entries = append(out.Entries, BrowseEntry{Name: d.Name(), Path: full, Size: info.Size(), Video: isVideoExt(ext)})
		}
	}
	sort.SliceStable(out.Entries, func(i, j int) bool {
		a, b := out.Entries[i], out.Entries[j]
		if a.Dir != b.Dir {
			return a.Dir
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return out, nil
}

// AddManual puts a file or folder from anywhere on the server into the inbox.
// It is only read, exactly like a download.
func (s *Service) AddManual(ctx context.Context, path string) (string, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if !filepath.IsAbs(path) || !s.allowedPath(path) {
		return "", fmt.Errorf("this location is not available")
	}
	if s.insideLibrary(path) {
		return "", fmt.Errorf("this is already inside a library")
	}
	if inc := s.IncomingDir(); inc != "" && (path == inc || strings.HasPrefix(path, inc+string(filepath.Separator))) {
		return "", fmt.Errorf("files in %s are already listed", IncomingName)
	}
	r, ok := DetectPath(ctx, path, s.lister, time.Now())
	if !ok {
		return "", fmt.Errorf("nothing to add here")
	}
	if r.Busy && !r.partial && s.isSettled(path) {
		r.Busy = false
	}
	if r.Kind == KindIgnored {
		return "", fmt.Errorf("no video found here")
	}
	if _, err := s.db.ExecContext(ctx, `INSERT OR IGNORE INTO organizer_manual(path) VALUES (?)`, path); err != nil {
		return "", err
	}
	s.mu.Lock()
	idx := s.index
	e := s.entries[r.ID]
	if e == nil {
		e = &entry{Release: r}
		s.entries[r.ID] = e
	}
	if idx != nil {
		e.judge(idx)
	}
	s.mu.Unlock()
	if idx == nil {
		s.Refresh(ctx)
		return r.ID, nil
	}
	if s.tmdb != nil {
		m, matchErr := s.resolve(ctx, e)
		s.mu.Lock()
		e.Match, e.MatchError = m, ""
		if matchErr != nil {
			e.MatchError = matchErr.Error()
		}
		e.judge(idx)
		s.mu.Unlock()
	}
	return r.ID, nil
}

// RemoveManual takes a hand-added entry out of the inbox. The file stays.
func (s *Service) RemoveManual(ctx context.Context, id string) error {
	s.mu.RLock()
	e := s.entries[id]
	s.mu.RUnlock()
	if e == nil || !e.Manual {
		return ErrNotFound
	}
	path := filepath.Join(e.Folder, e.Entry)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM organizer_manual WHERE path = ?`, path); err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM organizer_choices WHERE release_id = ?`, id)
	s.mu.Lock()
	delete(s.entries, id)
	s.mu.Unlock()
	return nil
}

// ErrNotFound means the release is not in the current view.
var ErrNotFound = errors.New("release not found")

// SetChoice saves the user's decisions and re-evaluates the release. A nil
// choice returns it to automatic detection.
func (s *Service) SetChoice(ctx context.Context, id string, choice *Choice) error {
	s.mu.RLock()
	e := s.entries[id]
	s.mu.RUnlock()
	if e == nil {
		return ErrNotFound
	}
	if choice == nil {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM organizer_choices WHERE release_id = ?`, id); err != nil {
			return err
		}
	} else {
		if choice.Kind != "" && choice.Kind != "movie" && choice.Kind != "tv" {
			return fmt.Errorf("invalid kind")
		}
		s.mu.RLock()
		if choice.LibraryID != "" {
			matched := false
			wantType := ""
			if choice.Kind == "movie" {
				wantType = "movies"
			} else if choice.Kind == "tv" {
				wantType = "tv"
			}
			for _, l := range s.libs {
				if l.ID == choice.LibraryID {
					matched = true
					if wantType != "" && l.Type != wantType {
						choice.LibraryID = ""
					}
					break
				}
			}
			if !matched {
				s.mu.RUnlock()
				return fmt.Errorf("unknown library %q", choice.LibraryID)
			}
		}
		previous := 0
		if e.choice != nil {
			previous = e.choice.TMDbID
		}
		s.mu.RUnlock()
		if choice.TMDbID != previous {
			stripAutoNumbers(choice)
		}
		if err := s.saveChoice(ctx, id, choice); err != nil {
			return err
		}
	}
	// Re-read the files so a removed correction goes back to what was detected.
	s.mu.RLock()
	fresh := append([]File{}, e.Files...)
	s.mu.RUnlock()
	for i := range fresh {
		f := &fresh[i]
		s, ep, end, _, ok := ParseEpisode(filepath.Base(f.Path))
		if !ok {
			s, ep, end, _, ok = ParseEpisode(filepath.ToSlash(filepath.Dir(f.Path)))
		}
		f.Season, f.Episode, f.EpisodeEnd, f.Numbered = s, ep, end, ok
	}
	s.mu.Lock()
	e.choice, e.Files = choice, fresh
	applyFileChoices(e)
	idx := s.index
	s.mu.Unlock()
	var match *Match
	var matchErr error
	if s.tmdb != nil {
		match, matchErr = s.resolve(ctx, e)
	}
	if choice != nil && match != nil && choice.Kind == "tv" && choice.TMDbID > 0 {
		s.autoNumber(ctx, id, e, choice, match.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e.Match, e.MatchError = match, ""
	if matchErr != nil {
		e.MatchError = matchErr.Error()
	}
	if idx != nil {
		e.judge(idx)
	}
	return nil
}
