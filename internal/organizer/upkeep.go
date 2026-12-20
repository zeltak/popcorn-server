package organizer

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"popcorn/internal/config"
	"popcorn/internal/media"
)

// Library upkeep: fill in missing images and refresh ratings for titles that
// are already in the library. Everything is stored in the title's own folder,
// so the library stays rebuildable without lookups.

const (
	TaskExtras   = "extras"
	TaskRatings  = "ratings"
	TaskRescrape = "rescrape"
)

var ErrUpkeepBusy = errors.New("library upkeep is already running")

// MissingCounts says what a title or the library lacks.
type MissingCounts struct {
	NFO     int `json:"nfo"`
	Poster  int `json:"poster"`
	Fanart  int `json:"fanart"`
	Logo    int `json:"logo"`
	Theme   int `json:"theme"`
	Trailer int `json:"trailer"`
	Actors  int `json:"actors"`
	Seasons int `json:"seasons"`
	Stills  int `json:"stills"`
}

func (m MissingCounts) total() int {
	return m.NFO + m.Poster + m.Fanart + m.Logo + m.Theme + m.Trailer + m.Actors + m.Seasons + m.Stills
}

func (m *MissingCounts) add(o MissingCounts) {
	m.NFO += o.NFO
	m.Poster += o.Poster
	m.Fanart += o.Fanart
	m.Logo += o.Logo
	m.Theme += o.Theme
	m.Trailer += o.Trailer
	m.Actors += o.Actors
	m.Seasons += o.Seasons
	m.Stills += o.Stills
}

type UpkeepTitle struct {
	ID          string        `json:"id"`
	Kind        string        `json:"kind"`
	Title       string        `json:"title"`
	Year        int           `json:"year,omitempty"`
	Unmatched   bool          `json:"unmatched,omitempty"`
	Missing     MissingCounts `json:"missing"`
	Unavailable MissingCounts `json:"unavailable,omitempty"`
}

type UpkeepAudit struct {
	Auditing    bool          `json:"auditing"`
	Stage       string        `json:"stage,omitempty"`
	Done        int           `json:"done,omitempty"`
	Total       int           `json:"total,omitempty"`
	Current     string        `json:"current,omitempty"`
	At          string        `json:"at,omitempty"`
	Error       string        `json:"error,omitempty"`
	Titles      int           `json:"titles"`
	Totals      MissingCounts `json:"totals"`
	Unavailable MissingCounts `json:"unavailable,omitempty"`
	List        []UpkeepTitle `json:"list"`
}

// UpkeepIssue records one warning or failure during an upkeep run.
type UpkeepIssue struct {
	Title   string `json:"title"`
	Message string `json:"message"`
}

// UpkeepTask is the running or last finished action.
type UpkeepTask struct {
	Subject     string        `json:"subject,omitempty"`
	ID          int64         `json:"id,omitempty"`
	Kind        string        `json:"kind"`
	Running     bool          `json:"running"`
	Dry         bool          `json:"dry,omitempty"`
	Stage       string        `json:"stage,omitempty"`
	Done        int           `json:"done"`
	Total       int           `json:"total"`
	Current     string        `json:"current,omitempty"`
	Added       int           `json:"added"`
	Changed     int           `json:"changed"`
	Unchanged   int           `json:"unchanged"`
	Unavailable int           `json:"unavailable"`
	Failed      int           `json:"failed"`
	Cancelled   bool          `json:"cancelled,omitempty"`
	Error       string        `json:"error,omitempty"`
	FinishedAt  string        `json:"finishedAt,omitempty"`
	Issues      []UpkeepIssue `json:"issues,omitempty"`
}

type UpkeepState struct {
	Audit   UpkeepAudit  `json:"audit"`
	Task    *UpkeepTask  `json:"task,omitempty"`
	History []UpkeepTask `json:"history,omitempty"`
}

type actorRef struct{ name, thumb string }

type episodeRef struct {
	season, episode int
	video           string
	itemID          int64
}

type upkeepTitle struct {
	UpkeepTitle
	lib            config.Library
	item           media.Item
	dir            string
	flat           bool // movie sits directly in the library root
	nfo            string
	tmdb           int
	tvdb           int
	imdb           string
	actors         []actorRef
	seasons        []int
	stills         []episodeRef
	episodes       []episodeRef
	missingShowNFO bool
	missingEpNFOs  []episodeRef
	seasonOf       map[int]string // season number -> folder
}

type upkeepRuntime struct {
	mu        sync.Mutex
	audit     UpkeepAudit
	fullAudit bool
	titles    map[string]*upkeepTitle
	task      *UpkeepTask
	history   []UpkeepTask
	nextID    int64
	cancel    context.CancelFunc
	// newUnmatched holds new titles waiting for an automatic fill that could
	// not start because another upkeep action was running.
	newUnmatched map[string]bool
}

const auditCacheSettingKey = "upkeep.auditCache"

func (s *Service) loadAuditCache(ctx context.Context) {
	if s.db == nil {
		return
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key = ?`, auditCacheSettingKey).Scan(&raw); err != nil || raw == "" {
		return
	}
	var a UpkeepAudit
	if err := json.Unmarshal([]byte(raw), &a); err != nil || a.At == "" {
		return
	}
	a.Auditing = false
	a.Stage = ""
	a.Done = 0
	a.Total = 0
	a.Current = ""
	a.Error = ""
	if a.List == nil {
		a.List = []UpkeepTitle{}
	}
	s.upkeep.mu.Lock()
	s.upkeep.audit = a
	s.upkeep.mu.Unlock()
}

func (s *Service) saveAuditCache(a UpkeepAudit) {
	s.InvalidateStudioCatalog()
	if s.db == nil || a.At == "" || a.Error != "" {
		return
	}
	a.Auditing = false
	a.Stage = ""
	a.Done = 0
	a.Total = 0
	a.Current = ""
	if a.List == nil {
		a.List = []UpkeepTitle{}
	}
	b, err := json.Marshal(a)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.db.ExecContext(ctx, `INSERT INTO app_settings(key, value) VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value`, auditCacheSettingKey, string(b))
}

func (s *Service) ensureUpkeepTitle(ctx context.Context, id string) *upkeepTitle {
	s.upkeep.mu.Lock()
	t := s.upkeep.titles[id]
	s.upkeep.mu.Unlock()
	if t != nil {
		return t
	}
	if s.items == nil {
		return nil
	}
	resolved, _, err := s.resolveStudioTitle(ctx, id)
	if err != nil || resolved == nil {
		return nil
	}
	unavail := s.loadUnavailable(ctx)
	s.refreshUpkeepTitle(resolved, unavail)
	s.upkeep.mu.Lock()
	if s.upkeep.titles == nil {
		s.upkeep.titles = map[string]*upkeepTitle{}
	}
	s.upkeep.titles[resolved.ID] = resolved
	s.upkeep.mu.Unlock()
	return resolved
}

func cloneTask(t UpkeepTask) UpkeepTask {
	if len(t.Issues) > 0 {
		t.Issues = append([]UpkeepIssue(nil), t.Issues...)
	}
	return t
}

// UpkeepState is what the workspace shows.
func (s *Service) UpkeepState() UpkeepState {
	s.upkeep.mu.Lock()
	defer s.upkeep.mu.Unlock()
	st := UpkeepState{Audit: s.upkeep.audit}
	if st.Audit.List == nil {
		st.Audit.List = []UpkeepTitle{}
	}
	if s.upkeep.task != nil {
		t := cloneTask(*s.upkeep.task)
		st.Task = &t
	}
	if len(s.upkeep.history) > 0 {
		st.History = make([]UpkeepTask, len(s.upkeep.history))
		for i, h := range s.upkeep.history {
			st.History[i] = cloneTask(h)
		}
	}
	return st
}

func (s *Service) bump(f func(*UpkeepTask)) {
	s.upkeep.mu.Lock()
	defer s.upkeep.mu.Unlock()
	if s.upkeep.task != nil {
		f(s.upkeep.task)
	}
}

// StartAudit looks through the library for what is missing. It only reads.
func (s *Service) StartAudit() error {
	s.upkeep.mu.Lock()
	defer s.upkeep.mu.Unlock()
	if s.upkeep.audit.Auditing || (s.upkeep.task != nil && s.upkeep.task.Running) {
		return ErrUpkeepBusy
	}
	ctx, cancel := context.WithCancel(s.baseCtx)
	s.upkeep.cancel = cancel
	s.upkeep.audit.Auditing = true
	s.upkeep.audit.Error = ""
	s.upkeep.audit.Stage = "Loading library…"
	s.upkeep.audit.Done = 0
	s.upkeep.audit.Total = 0
	s.upkeep.audit.Current = ""
	go func() {
		s.runAudit(ctx)
		s.fillNewUnmatched(nil)
	}()
	return nil
}

func (s *Service) runAudit(ctx context.Context) {
	titles, err := s.upkeepScanWithProgress(ctx, func(stage string, done, total int, current string) {
		s.upkeep.mu.Lock()
		if s.upkeep.audit.Auditing {
			s.upkeep.audit.Stage = stage
			s.upkeep.audit.Done = done
			s.upkeep.audit.Total = total
			s.upkeep.audit.Current = current
		}
		s.upkeep.mu.Unlock()
	})
	s.upkeep.mu.Lock()
	cancel := s.upkeep.cancel
	s.upkeep.cancel = nil
	if err != nil {
		if errors.Is(err, context.Canceled) {
			s.upkeep.audit.Auditing = false
			s.upkeep.audit.Stage = ""
			s.upkeep.audit.Done = 0
			s.upkeep.audit.Total = 0
			s.upkeep.audit.Current = ""
		} else {
			a := UpkeepAudit{List: []UpkeepTitle{}, Error: err.Error()}
			s.upkeep.audit = a
		}
		s.upkeep.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return
	}
	a := UpkeepAudit{List: []UpkeepTitle{}}
	s.upkeep.titles = make(map[string]*upkeepTitle, len(titles))
	for _, t := range titles {
		s.upkeep.titles[t.ID] = t
		a.Totals.add(t.Missing)
		a.Unavailable.add(t.Unavailable)
		if t.Missing.total() > 0 || t.Unavailable.total() > 0 {
			a.List = append(a.List, t.UpkeepTitle)
		}
	}
	a.Titles = len(titles)
	a.At = time.Now().Format(time.RFC3339)
	sort.Slice(a.List, func(i, j int) bool { return strings.ToLower(a.List[i].Title) < strings.ToLower(a.List[j].Title) })
	s.upkeep.audit = a
	s.upkeep.fullAudit = true
	s.revision.Add(1)
	s.upkeep.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.saveAuditCache(a)
}

var imageExts = []string{".jpg", ".jpeg", ".png", ".webp"}

func anyImage(dir string, bases ...string) bool {
	for _, b := range bases {
		for _, e := range imageExts {
			if _, err := os.Stat(filepath.Join(dir, b+e)); err == nil {
				return true
			}
		}
	}
	return false
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// nfoSummaryFromBytes parses external IDs, year/premiered, and up to 30 cast
// entries from an NFO document in a single XML pass.
func nfoSummaryFromBytes(data []byte) (year int, imdb, tmdb, tvdb string, actors []actorRef) {
	if len(data) == 0 {
		return 0, "", "", "", nil
	}
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	depth := 0
	var premiered, fallbackID string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth != 2 {
				continue
			}
			switch strings.ToLower(t.Name.Local) {
			case "year":
				var v string
				if dec.DecodeElement(&v, &t) == nil {
					if y, _ := strconv.Atoi(strings.TrimSpace(v)); y > 1800 && y < 2200 {
						year = y
					}
				}
				depth--
			case "premiered", "aired", "releasedate":
				var v string
				if dec.DecodeElement(&v, &t) == nil && premiered == "" {
					premiered = strings.TrimSpace(v)
				}
				depth--
			case "imdbid", "imdb_id":
				var v string
				if dec.DecodeElement(&v, &t) == nil && imdb == "" {
					imdb = strings.TrimSpace(v)
				}
				depth--
			case "tmdbid", "tmdb_id":
				var v string
				if dec.DecodeElement(&v, &t) == nil && tmdb == "" {
					tmdb = strings.TrimSpace(v)
				}
				depth--
			case "tvdbid", "tvdb_id":
				var v string
				if dec.DecodeElement(&v, &t) == nil && tvdb == "" {
					tvdb = strings.TrimSpace(v)
				}
				depth--
			case "id":
				var v string
				if dec.DecodeElement(&v, &t) == nil && fallbackID == "" {
					fallbackID = strings.TrimSpace(v)
				}
				depth--
			case "uniqueid":
				var typ string
				for _, a := range t.Attr {
					if strings.EqualFold(a.Name.Local, "type") {
						typ = strings.ToLower(strings.TrimSpace(a.Value))
					}
				}
				var v string
				if dec.DecodeElement(&v, &t) == nil {
					v = strings.TrimSpace(v)
					switch typ {
					case "imdb":
						if imdb == "" {
							imdb = v
						}
					case "tmdb", "themoviedb":
						if tmdb == "" {
							tmdb = v
						}
					case "tvdb", "thetvdb":
						if tvdb == "" {
							tvdb = v
						}
					}
				}
				depth--
			case "actor":
				var a struct {
					Name  string `xml:"name"`
					Thumb string `xml:"thumb"`
				}
				if dec.DecodeElement(&a, &t) == nil {
					actors = append(actors, actorRef{strings.TrimSpace(a.Name), strings.TrimSpace(a.Thumb)})
				}
				depth--
			}
		case xml.EndElement:
			depth--
			if depth == 0 {
				goto done
			}
		}
	}
done:
	if year == 0 && premiered != "" {
		year = yearOf(premiered)
	}
	if imdb == "" && strings.HasPrefix(strings.ToLower(fallbackID), "tt") {
		imdb = fallbackID
	}
	return year, imdb, tmdb, tvdb, actors
}

func nfoActors(path string) []actorRef {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	_, _, _, _, actors := nfoSummaryFromBytes(data)
	return actors
}

func (s *Service) missingActorsFrom(actors []actorRef, dir string, hasLocalActorsDir bool) []actorRef {
	if len(actors) == 0 {
		return nil
	}
	var dirs []string
	if shared := s.sharedActorsDir(); shared != "" {
		dirs = append(dirs, shared)
	}
	if hasLocalActorsDir && dir != "" {
		dirs = append(dirs, filepath.Join(dir, ".actors"))
	}
	finder := media.NewActorThumbFinder(dirs...)
	var out []actorRef
	seen := map[string]bool{}
	const maxAuditActors = 30
	checked := 0
	for _, a := range actors {
		key := strings.ToLower(a.name)
		if a.name == "" || seen[key] || media.ActorImageFile(a.name) == "" {
			continue
		}
		seen[key] = true
		checked++
		if checked > maxAuditActors {
			break
		}
		if finder.Find(a.name) == "" {
			out = append(out, a)
		}
	}
	return out
}

func readDirNameSet(dir string) (files map[string]bool, lower map[string]bool, hasActorsDir bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, false
	}
	files = make(map[string]bool, len(entries))
	lower = make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if name == ".actors" {
				hasActorsDir = true
			}
			continue
		}
		files[name] = true
		lower[strings.ToLower(name)] = true
	}
	return files, lower, hasActorsDir
}

func anyImageInSet(files map[string]bool, bases ...string) bool {
	for _, b := range bases {
		for _, e := range imageExts {
			if files[b+e] {
				return true
			}
		}
	}
	return false
}

func hasTrailerInSet(lower map[string]bool, videoPath string) bool {
	base := ""
	if videoPath != "" {
		base = strings.ToLower(stem(videoPath))
	}
	for _, ext := range trailerExts {
		if lower["trailer"+ext] || lower["movie-trailer"+ext] {
			return true
		}
		if base != "" && (lower[base+"-trailer"+ext] || lower[base+".trailer"+ext]) {
			return true
		}
	}
	return false
}

func hasSeasonArtInSets(showFiles, seasonFiles map[string]bool, season int) bool {
	name := seasonPosterName(season)
	return seasonFiles[name] || showFiles[name] || seasonFiles["poster.jpg"]
}

// actorImageURL accepts the image hosts NFOs really point at, and asks TMDb
// for the size the library uses.
func actorImageURL(thumb string) string {
	u, err := url.Parse(thumb)
	if err != nil {
		return ""
	}
	switch u.Hostname() {
	case "image.tmdb.org":
		parts := strings.Split(strings.TrimPrefix(u.Path, "/t/p/"), "/")
		if len(parts) != 2 || parts[1] == "" {
			return ""
		}
		return actorImageSize + "/" + parts[1]
	case "artworks.thetvdb.com", "m.media-amazon.com":
		u.Scheme = "https"
		return u.String()
	}
	return ""
}

var reFolderYear = regexp.MustCompile(`\((\d{4})\)$`)

func (s *Service) upkeepScan(ctx context.Context) ([]*upkeepTitle, error) {
	return s.upkeepScanWithProgress(ctx, nil)
}

// indexedUpkeepTitles groups SQLite items without opening library paths.
// Explicit disk audits add their own inspection after grouping.
func (s *Service) indexedUpkeepTitles(ctx context.Context) ([]*upkeepTitle, error) {
	items, err := s.items(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	libs := map[string]config.Library{}
	for _, l := range s.libs {
		libs[l.ID] = l
	}
	s.mu.RUnlock()
	var out []*upkeepTitle
	shows := map[string]*upkeepTitle{}
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lib, ok := libs[it.LibraryID]
		if !ok {
			continue
		}
		switch it.Kind {
		case "movie":
			dir := filepath.Dir(it.Path)
			flat := filepath.Clean(dir) == filepath.Clean(lib.Path)
			t := &upkeepTitle{lib: lib, item: it, dir: dir, flat: flat}
			t.ID, t.Kind, t.Title, t.Year = "m:"+strconv.FormatInt(it.ID, 10), "movie", it.Title, it.Year
			if t.Year == 0 {
				if !flat {
					t.Year = ParseName(filepath.Base(dir)).Year
				}
				if t.Year == 0 {
					t.Year = ParseName(filepath.Base(it.Path)).Year
				}
			}
			t.tmdb, _ = strconv.Atoi(it.TMDbID)
			t.imdb = it.IMDbID
			t.nfo = strings.TrimSuffix(it.Path, filepath.Ext(it.Path)) + ".nfo"
			out = append(out, t)
		case "episode":
			rel, err := filepath.Rel(lib.Path, it.Path)
			if err != nil || strings.HasPrefix(rel, "..") {
				continue
			}
			parts := strings.Split(filepath.ToSlash(rel), "/")
			if len(parts) < 2 {
				continue
			}
			dir := filepath.Join(lib.Path, parts[0])
			t := shows[dir]
			if t == nil {
				t = &upkeepTitle{lib: lib, item: it, dir: dir, nfo: filepath.Join(dir, "tvshow.nfo"), seasonOf: map[int]string{}}
				t.ID, t.Kind, t.Title = "s:"+dir, "tv", it.ShowTitle
				if m := reFolderYear.FindStringSubmatch(parts[0]); m != nil {
					t.Year, _ = strconv.Atoi(m[1])
				} else {
					t.Year = ParseName(parts[0]).Year
				}
				shows[dir] = t
				out = append(out, t)
			}
			ep := episodeRef{it.SeasonNumber, it.EpisodeNumber, it.Path, it.ID}
			t.episodes = append(t.episodes, ep)
			seasonDir := filepath.Dir(it.Path)
			if seasonDir != dir {
				if _, ok := t.seasonOf[it.SeasonNumber]; !ok {
					t.seasonOf[it.SeasonNumber] = seasonDir
				}
			}
		}
	}
	return out, nil
}

func (s *Service) upkeepScanWithProgress(ctx context.Context, onProgress func(stage string, done, total int, current string)) ([]*upkeepTitle, error) {
	if onProgress != nil {
		onProgress("Loading library…", 0, 0, "")
	}
	out, err := s.indexedUpkeepTitles(ctx)
	if err != nil {
		return nil, err
	}
	unavail := s.loadUnavailable(ctx)
	total := len(out)
	if onProgress != nil {
		onProgress("Checking library", 0, total, "")
	}
	// Inspect each title's folder and NFO concurrently so manual re-checks finish quickly.
	workers := 8
	if total < workers {
		workers = total
	}
	if workers > 0 {
		ch := make(chan *upkeepTitle, workers*2)
		var completed atomic.Int64
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for t := range ch {
					if ctx.Err() != nil {
						return
					}
					if t.Kind == "movie" {
						if !fileExists(t.nfo) {
							if movieNFOPath := filepath.Join(t.dir, "movie.nfo"); !t.flat && fileExists(movieNFOPath) {
								t.nfo = movieNFOPath
							}
						}
						if fileExists(t.nfo) && t.tmdb == 0 && t.imdb == "" {
							imdb, tmdb, _ := media.ReadNFOExternalIDs(t.nfo)
							t.imdb = imdb
							t.tmdb, _ = strconv.Atoi(tmdb)
						}
					} else {
						imdb, tmdb, tvdb := media.ReadNFOExternalIDs(t.nfo)
						t.imdb = imdb
						t.tmdb, _ = strconv.Atoi(tmdb)
						t.tvdb, _ = strconv.Atoi(tvdb)
					}
					s.refreshUpkeepTitle(t, unavail)
					done := int(completed.Add(1))
					if onProgress != nil {
						onProgress("Checking library", done, total, t.Title)
					}
				}
			}()
		}
	feed:
		for _, t := range out {
			select {
			case ch <- t:
			case <-ctx.Done():
				break feed
			}
		}
		close(ch)
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) startTask(kind string, dry bool) (context.Context, error) {
	s.upkeep.mu.Lock()
	defer s.upkeep.mu.Unlock()
	if s.upkeep.audit.Auditing || (s.upkeep.task != nil && s.upkeep.task.Running) {
		return nil, ErrUpkeepBusy
	}
	if kind != "season-scan" && s.tmdb == nil && s.tvdbClient() == nil {
		return nil, fmt.Errorf("TMDb is not configured")
	}
	ctx, cancel := context.WithCancel(s.baseCtx)
	s.upkeep.cancel = cancel
	s.upkeep.nextID++
	s.upkeep.task = &UpkeepTask{ID: s.upkeep.nextID, Kind: kind, Running: true, Dry: dry, Stage: "Starting"}
	return ctx, nil
}

func (s *Service) endTask(ctx context.Context, err error) {
	s.upkeep.mu.Lock()
	if t := s.upkeep.task; t != nil {
		t.Running, t.Stage, t.Current = false, "", ""
		t.FinishedAt = time.Now().Format(time.RFC3339)
		t.Cancelled = errors.Is(ctx.Err(), context.Canceled)
		if err != nil && !t.Cancelled {
			t.Error = err.Error()
		}
		if !t.Dry && !t.Cancelled {
			s.upkeep.history = append([]UpkeepTask{cloneTask(*t)}, s.upkeep.history...)
			if len(s.upkeep.history) > 10 {
				s.upkeep.history = s.upkeep.history[:10]
			}
		}
	}
	cancel := s.upkeep.cancel
	s.upkeep.cancel = nil
	retry := len(s.upkeep.newUnmatched) > 0
	s.upkeep.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if retry {
		go s.fillNewUnmatched(nil)
	}
}

// CancelUpkeep stops the running action. What is done stays done.
func (s *Service) CancelUpkeep() {
	s.upkeep.mu.Lock()
	defer s.upkeep.mu.Unlock()
	if s.upkeep.cancel != nil {
		s.upkeep.cancel()
	}
}

func filterMissing(m MissingCounts, kinds map[string]bool) MissingCounts {
	if len(kinds) == 0 {
		return m
	}
	var out MissingCounts
	if kinds["nfo"] {
		out.NFO = m.NFO
	}
	if kinds["poster"] {
		out.Poster = m.Poster
	}
	if kinds["fanart"] {
		out.Fanart = m.Fanart
	}
	if kinds["logo"] {
		out.Logo = m.Logo
	}
	if kinds["theme"] {
		out.Theme = m.Theme
	}
	if kinds["trailer"] {
		out.Trailer = m.Trailer
	}
	if kinds["actors"] {
		out.Actors = m.Actors
	}
	if kinds["seasons"] {
		out.Seasons = m.Seasons
	}
	if kinds["stills"] {
		out.Stills = m.Stills
	}
	return out
}

func unavailKey(titleID, kind string) string {
	return "upkeep:unavail:" + titleID + ":" + kind
}

func (s *Service) loadUnavailable(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if s.db == nil {
		return out
	}
	rows, err := s.db.QueryContext(ctx, `SELECT key FROM organizer_cache WHERE key LIKE 'upkeep:unavail:%' AND (
		(key LIKE '%:theme' AND fetched_at > datetime('now', '-7 days')) OR
		(key NOT LIKE '%:theme' AND fetched_at > datetime('now', '-30 days'))
	)`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out[k] = true
		}
	}
	return out
}

func (s *Service) markUnavailable(ctx context.Context, titleID, kind string) {
	if s.db == nil || titleID == "" || kind == "" || kind == "nfo" {
		return
	}
	_, _ = s.db.ExecContext(context.WithoutCancel(ctx), `INSERT INTO organizer_cache(key, payload, fetched_at) VALUES (?, '1', CURRENT_TIMESTAMP)
ON CONFLICT(key) DO UPDATE SET payload = '1', fetched_at = CURRENT_TIMESTAMP`, unavailKey(titleID, kind))
}

func (s *Service) clearUnavailable(ctx context.Context, titleID, kind string) {
	if s.db == nil {
		return
	}
	switch {
	case titleID != "" && kind != "":
		_, _ = s.db.ExecContext(ctx, `DELETE FROM organizer_cache WHERE key = ?`, unavailKey(titleID, kind))
	case titleID != "":
		_, _ = s.db.ExecContext(ctx, `DELETE FROM organizer_cache WHERE key LIKE ?`, "upkeep:unavail:"+titleID+":%")
	case kind != "":
		_, _ = s.db.ExecContext(ctx, `DELETE FROM organizer_cache WHERE key LIKE ?`, "upkeep:unavail:%:"+kind)
	default:
		_, _ = s.db.ExecContext(ctx, `DELETE FROM organizer_cache WHERE key LIKE 'upkeep:unavail:%'`)
	}
}

// RecheckUnavailable clears checked-and-unavailable markers (all, or scoped by
// title id and/or asset kind) and refreshes the audit counts immediately.
func (s *Service) RecheckUnavailable(ctx context.Context, id, kind string) error {
	id = strings.TrimSpace(id)
	s.clearUnavailable(ctx, id, strings.ToLower(strings.TrimSpace(kind)))
	unavail := s.loadUnavailable(ctx)
	s.upkeep.mu.Lock()
	full := s.upkeep.fullAudit
	var list []*upkeepTitle
	var cachedIDs []string
	if full {
		for _, t := range s.upkeep.titles {
			if id == "" || t.ID == id {
				list = append(list, t)
			}
		}
	} else {
		seen := map[string]bool{}
		if id != "" {
			cachedIDs = append(cachedIDs, id)
			seen[id] = true
		} else {
			for _, u := range s.upkeep.audit.List {
				if u.Unavailable.total() > 0 && !seen[u.ID] {
					cachedIDs = append(cachedIDs, u.ID)
					seen[u.ID] = true
				}
			}
			for _, t := range s.upkeep.titles {
				if !seen[t.ID] {
					list = append(list, t)
				}
			}
		}
	}
	s.upkeep.mu.Unlock()
	for _, cid := range cachedIDs {
		if t := s.ensureUpkeepTitle(ctx, cid); t != nil {
			list = append(list, t)
		}
	}
	for _, t := range list {
		s.refreshUpkeepTitle(t, unavail)
	}
	s.rebuildAuditLocked()
	return nil
}

func (s *Service) rebuildAuditLocked() {
	s.upkeep.mu.Lock()
	a := UpkeepAudit{
		Auditing: s.upkeep.audit.Auditing,
		Stage:    s.upkeep.audit.Stage,
		Done:     s.upkeep.audit.Done,
		Total:    s.upkeep.audit.Total,
		Current:  s.upkeep.audit.Current,
		Titles:   len(s.upkeep.titles),
		At:       s.upkeep.audit.At,
		List:     []UpkeepTitle{},
	}
	if a.At == "" {
		a.At = time.Now().Format(time.RFC3339)
	}
	if s.upkeep.fullAudit {
		for _, t := range s.upkeep.titles {
			a.Totals.add(t.Missing)
			a.Unavailable.add(t.Unavailable)
			if t.Missing.total() > 0 || t.Unavailable.total() > 0 {
				a.List = append(a.List, t.UpkeepTitle)
			}
		}
	} else {
		if s.upkeep.audit.Titles > a.Titles {
			a.Titles = s.upkeep.audit.Titles
		}
		merged := make(map[string]UpkeepTitle, len(s.upkeep.audit.List)+len(s.upkeep.titles))
		for _, prev := range s.upkeep.audit.List {
			merged[prev.ID] = prev
		}
		for _, t := range s.upkeep.titles {
			if t.Missing.total() > 0 || t.Unavailable.total() > 0 {
				merged[t.ID] = t.UpkeepTitle
			} else {
				delete(merged, t.ID)
			}
		}
		for _, u := range merged {
			a.Totals.add(u.Missing)
			a.Unavailable.add(u.Unavailable)
			a.List = append(a.List, u)
		}
	}
	sort.Slice(a.List, func(i, j int) bool { return strings.ToLower(a.List[i].Title) < strings.ToLower(a.List[j].Title) })
	s.upkeep.audit = a
	s.revision.Add(1)
	s.upkeep.mu.Unlock()
	s.saveAuditCache(a)
}

func applyUnavailable(t *upkeepTitle, unavail map[string]bool) {
	t.Unavailable = MissingCounts{}
	if len(unavail) == 0 {
		return
	}
	move := func(kind string, miss, unav *int) {
		if *miss > 0 && unavail[unavailKey(t.ID, kind)] {
			*unav = *miss
			*miss = 0
		}
	}
	move("poster", &t.Missing.Poster, &t.Unavailable.Poster)
	move("fanart", &t.Missing.Fanart, &t.Unavailable.Fanart)
	move("logo", &t.Missing.Logo, &t.Unavailable.Logo)
	move("theme", &t.Missing.Theme, &t.Unavailable.Theme)
	move("trailer", &t.Missing.Trailer, &t.Unavailable.Trailer)
	move("actors", &t.Missing.Actors, &t.Unavailable.Actors)
	move("seasons", &t.Missing.Seasons, &t.Unavailable.Seasons)
	move("stills", &t.Missing.Stills, &t.Unavailable.Stills)
}

func (s *Service) refreshUpkeepTitle(t *upkeepTitle, unavail map[string]bool) {
	s.refreshUpkeepTitleWithSnap(t, unavail, nil, nil, false, nil, nil)
}

// refreshUpkeepTitleWithSnap updates missing/unavailable asset counts using a
// single os.ReadDir per folder and a single os.ReadFile of the title NFO,
// avoiding dozens-to-thousands of sequential os.Stat round-trips over SMB/NFS.
func (s *Service) refreshUpkeepTitleWithSnap(
	t *upkeepTitle,
	unavail map[string]bool,
	dirFiles map[string]bool,
	dirLower map[string]bool,
	hasActorsDir bool,
	nfoData []byte,
	seasonDirFiles map[string]map[string]bool,
) {
	t.Missing = MissingCounts{}
	t.Unavailable = MissingCounts{}

	if !t.flat && dirFiles == nil {
		dirFiles, dirLower, hasActorsDir = readDirNameSet(t.dir)
	}
	hasNFO := false
	if t.flat {
		if len(nfoData) > 0 {
			hasNFO = true
		} else {
			hasNFO = fileExists(t.nfo)
		}
	} else {
		hasNFO = dirFiles[filepath.Base(t.nfo)]
	}

	var actors []actorRef
	if hasNFO {
		if nfoData == nil {
			nfoData, _ = os.ReadFile(t.nfo)
		}
		year, imdb, tmdb, tvdb, parsedActors := nfoSummaryFromBytes(nfoData)
		actors = parsedActors
		if t.Year == 0 && year > 0 {
			t.Year = year
		}
		if t.imdb == "" && imdb != "" {
			t.imdb = imdb
		}
		if t.tmdb == 0 {
			if id, _ := strconv.Atoi(tmdb); id > 0 {
				t.tmdb = id
			}
		}
		if t.tvdb == 0 {
			if id, _ := strconv.Atoi(tvdb); id > 0 {
				t.tvdb = id
			}
		}
	}
	t.Unmatched = t.tmdb == 0 && t.imdb == "" && t.tvdb == 0

	if t.Kind == "movie" {
		if !hasNFO {
			t.Missing.NFO = 1
		}
		posters, backdrops := media.MovieArtworkBases(t.item.Path, t.flat)
		if t.flat {
			if !anyImage(t.dir, posters...) {
				t.Missing.Poster = 1
			}
			if !anyImage(t.dir, backdrops...) {
				t.Missing.Fanart = 1
			}
			t.actors = nil
			applyUnavailable(t, unavail)
			return
		}
		if !anyImageInSet(dirFiles, posters...) {
			t.Missing.Poster = 1
		}
		if !anyImageInSet(dirFiles, backdrops...) {
			t.Missing.Fanart = 1
		}
		if !anyImageInSet(dirFiles, "clearlogoart", "clearlogo", "logo", "clearart") {
			t.Missing.Logo = 1
		}
		if s.trailersEnabled() && !hasTrailerInSet(dirLower, t.item.Path) {
			t.Missing.Trailer = 1
		}
		t.actors = s.missingActorsFrom(actors, t.dir, hasActorsDir)
		t.Missing.Actors = len(t.actors)
		applyUnavailable(t, unavail)
		return
	}

	t.missingShowNFO = !hasNFO
	if t.missingShowNFO {
		t.Missing.NFO++
	}
	if !anyImageInSet(dirFiles, "poster", "folder", "cover") {
		t.Missing.Poster = 1
	}
	if !anyImageInSet(dirFiles, "fanart", "backdrop") {
		t.Missing.Fanart = 1
	}
	if !anyImageInSet(dirFiles, "clearlogoart", "clearlogo", "logo", "clearart") {
		t.Missing.Logo = 1
	}
	if s.themesEnabled() && !dirFiles["theme.mp3"] {
		t.Missing.Theme = 1
	}
	t.actors = s.missingActorsFrom(actors, t.dir, hasActorsDir)
	t.Missing.Actors = len(t.actors)

	// Read all unique season/episode folders once (in parallel when there are multiple)
	// instead of stat'ing each episode's thumb and NFO individually.
	if seasonDirFiles == nil {
		seasonDirFiles = map[string]map[string]bool{}
	}
	if dirFiles != nil {
		seasonDirFiles[filepath.Clean(t.dir)] = dirFiles
	}
	var toRead []string
	queued := map[string]bool{}
	queueDir := func(d string) {
		if d == "" {
			return
		}
		c := filepath.Clean(d)
		if _, ok := seasonDirFiles[c]; ok || queued[c] {
			return
		}
		queued[c] = true
		toRead = append(toRead, c)
	}
	for _, sdir := range t.seasonOf {
		queueDir(sdir)
	}
	for _, ep := range t.episodes {
		queueDir(filepath.Dir(ep.video))
	}
	if len(toRead) == 1 {
		f, _, _ := readDirNameSet(toRead[0])
		seasonDirFiles[toRead[0]] = f
	} else if len(toRead) > 1 {
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 8)
		for _, d := range toRead {
			wg.Add(1)
			sem <- struct{}{}
			go func(dir string) {
				defer wg.Done()
				defer func() { <-sem }()
				f, _, _ := readDirNameSet(dir)
				mu.Lock()
				seasonDirFiles[dir] = f
				mu.Unlock()
			}(d)
		}
		wg.Wait()
	}

	t.seasons = nil
	for season, seasonDir := range t.seasonOf {
		sfiles := seasonDirFiles[filepath.Clean(seasonDir)]
		if !hasSeasonArtInSets(dirFiles, sfiles, season) {
			t.seasons = append(t.seasons, season)
			t.Missing.Seasons++
		}
	}
	sort.Ints(t.seasons)
	t.stills = nil
	t.missingEpNFOs = nil
	for _, ep := range t.episodes {
		sfiles := seasonDirFiles[filepath.Clean(filepath.Dir(ep.video))]
		epStem := stem(ep.video)
		if !anyImageInSet(sfiles, epStem+"-thumb", epStem) {
			t.stills = append(t.stills, ep)
			t.Missing.Stills++
		}
		if (ep.season > 0 || ep.episode > 0) && !sfiles[filepath.Base(nfoFor(ep.video))] {
			t.missingEpNFOs = append(t.missingEpNFOs, ep)
			t.Missing.NFO++
		}
	}
	applyUnavailable(t, unavail)
}

func (s *Service) refreshAuditTitles(ctx context.Context, updated []*upkeepTitle) {
	unavail := s.loadUnavailable(ctx)
	for _, t := range updated {
		s.refreshUpkeepTitle(t, unavail)
	}
	s.rebuildAuditLocked()
}

// StartFill downloads what the given titles lack; no ids means all of them.
// Optional kinds restrict which missing extra types to fetch.
func (s *Service) StartFill(ids []string, kinds ...string) error {
	kindSet := map[string]bool{}
	for _, k := range kinds {
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" {
			kindSet[k] = true
		}
	}
	s.upkeep.mu.Lock()
	full := s.upkeep.fullAudit
	var todo []*upkeepTitle
	var missingIDs []string
	if len(ids) == 0 {
		if full {
			for _, t := range s.upkeep.titles {
				if filterMissing(t.Missing, kindSet).total() > 0 {
					todo = append(todo, t)
				}
			}
		} else {
			seen := map[string]bool{}
			for _, u := range s.upkeep.audit.List {
				if filterMissing(u.Missing, kindSet).total() > 0 {
					if t := s.upkeep.titles[u.ID]; t != nil {
						todo = append(todo, t)
					} else {
						missingIDs = append(missingIDs, u.ID)
					}
					seen[u.ID] = true
				}
			}
			for _, t := range s.upkeep.titles {
				if !seen[t.ID] && filterMissing(t.Missing, kindSet).total() > 0 {
					todo = append(todo, t)
				}
			}
		}
	} else {
		for _, id := range ids {
			if t := s.upkeep.titles[id]; t != nil {
				if filterMissing(t.Missing, kindSet).total() > 0 {
					todo = append(todo, t)
				}
			} else {
				missingIDs = append(missingIDs, id)
			}
		}
	}
	s.upkeep.mu.Unlock()
	if len(missingIDs) > 0 {
		resolveCtx, cancel := context.WithTimeout(s.baseCtx, 30*time.Second)
		for _, id := range missingIDs {
			if t := s.ensureUpkeepTitle(resolveCtx, id); t != nil && filterMissing(t.Missing, kindSet).total() > 0 {
				todo = append(todo, t)
			}
		}
		cancel()
	}
	if len(todo) == 0 {
		return fmt.Errorf("nothing to fill in")
	}
	sort.Slice(todo, func(i, j int) bool { return strings.ToLower(todo[i].Title) < strings.ToLower(todo[j].Title) })
	ctx, err := s.startTask(TaskExtras, false)
	if err != nil {
		return err
	}
	s.bump(func(t *UpkeepTask) { t.Total, t.Stage = len(todo), "Downloading" })
	go s.runFill(ctx, todo, kindSet)
	return nil
}

const (
	maxUpkeepIssues       = 50
	youtubeBotCheckStopAt = 2
)

func (s *Service) runFill(ctx context.Context, todo []*upkeepTitle, kinds map[string]bool) {
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()
	queue := make(chan *upkeepTitle)
	changed := map[string]map[string]bool{}
	var mu sync.Mutex
	var consecutiveBotChecks int
	var abortErr error
	var wg sync.WaitGroup
	for w := 0; w < 3; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for t := range queue {
				if runCtx.Err() != nil {
					continue
				}
				s.bump(func(k *UpkeepTask) { k.Current = t.Title })
				added, expected, issues, err := s.fillTitle(runCtx, t, w, kinds)
				botBlocked := (err != nil && isYouTubeBotCheck(err.Error()))
				for _, msg := range issues {
					if isYouTubeBotCheck(msg) {
						botBlocked = true
						break
					}
				}
				s.bump(func(k *UpkeepTask) {
					k.Done++
					k.Added += added
					if err != nil && runCtx.Err() == nil {
						if rem := expected - added; rem > 0 {
							k.Failed += rem
						}
						if len(k.Issues) < maxUpkeepIssues {
							k.Issues = append(k.Issues, UpkeepIssue{Title: t.Title, Message: err.Error()})
						}
					} else if runCtx.Err() == nil {
						if len(issues) > 0 {
							k.Failed += len(issues)
							if rem := expected - added - len(issues); rem > 0 {
								k.Unavailable += rem
							}
							for _, msg := range issues {
								if len(k.Issues) < maxUpkeepIssues {
									k.Issues = append(k.Issues, UpkeepIssue{Title: t.Title, Message: msg})
								}
							}
						} else if rem := expected - added; rem > 0 {
							k.Unavailable += rem
						}
					}
				})
				if err != nil && runCtx.Err() == nil {
					s.log.Warn("library upkeep: could not fill in", "title", t.Title, "error", err)
				}
				mu.Lock()
				if added > 0 {
					if changed[t.lib.ID] == nil {
						changed[t.lib.ID] = map[string]bool{}
					}
					changed[t.lib.ID][t.dir] = true
				}
				if botBlocked && runCtx.Err() == nil {
					consecutiveBotChecks++
					if consecutiveBotChecks >= youtubeBotCheckStopAt && abortErr == nil {
						_, _, cookies := s.ytdlpTools()
						if cookies != "" {
							abortErr = errors.New("YouTube requested bot verification — your yt-dlp cookies appear to be expired. Paste fresh cookies in Settings → Transcoding & Tools, then retry.")
						} else {
							abortErr = errors.New("YouTube requested bot verification. Paste YouTube cookies in Settings → Transcoding & Tools (or wait before retrying).")
						}
						s.log.Warn("library upkeep: aborting fill after repeated YouTube bot checks", "consecutive", consecutiveBotChecks, "cookiesConfigured", cookies != "")
						runCancel()
					}
				} else if added > 0 || (err == nil && len(issues) == 0) {
					consecutiveBotChecks = 0
				}
				mu.Unlock()
			}
		}(w)
	}
send:
	for _, t := range todo {
		select {
		case queue <- t:
		case <-runCtx.Done():
			break send
		}
	}
	close(queue)
	wg.Wait()
	s.removeFillStaging()
	s.rescan(changed)
	s.refreshAuditTitles(context.WithoutCancel(ctx), todo)
	s.endTask(ctx, abortErr)
}

func (s *Service) rescan(changed map[string]map[string]bool) {
	if s.scanPaths == nil {
		return
	}
	for _, l := range s.libs {
		var paths []string
		for p := range changed[l.ID] {
			paths = append(paths, p)
		}
		if len(paths) > 0 {
			sort.Strings(paths)
			s.scanPaths(l, paths)
		}
	}
}

func (s *Service) removeFillStaging() {
	for _, root := range s.stagingRoots() {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && strings.HasPrefix(e.Name(), "job-fill-") {
				_ = os.RemoveAll(filepath.Join(root, e.Name()))
			}
		}
	}
}

// matchUpkeepTMDb tries to identify a title without NFO IDs by its folder/file
// name and year using the same confidence bar as inbox matching.
func (s *Service) matchUpkeepTMDb(ctx context.Context, t *upkeepTitle) (int, string) {
	if s.tmdb == nil {
		return 0, "TMDb is not configured"
	}
	var parsed Parsed
	if t.Kind == "movie" && t.flat {
		parsed = ParseName(filepath.Base(t.item.Path))
	} else {
		parsed = ParseName(filepath.Base(t.dir))
		if parsed.Title == "" {
			parsed = ParseName(filepath.Base(t.item.Path))
		}
	}
	query := strings.TrimSpace(parsed.Title)
	if query == "" {
		query = strings.TrimSpace(t.Title)
	}
	if query == "" {
		return 0, "Could not identify — use Identify to pick a match"
	}
	year := parsed.Year
	if year == 0 {
		year = t.Year
	}
	list, err := s.Search(ctx, t.Kind, query, year)
	if err != nil {
		return 0, "TMDb search failed: " + err.Error()
	}
	if len(list) == 0 {
		return 0, "No TMDb match found — use Identify to pick one"
	}
	top := list[0]
	clear := len(list) == 1 || top.Score-list[1].Score >= clearMargin
	if !clear && year > 0 && top.Year == year && list[1].Year != year {
		clear = true
	}
	if top.Score >= confidentScore && clear {
		return top.ID, ""
	}
	return 0, "Ambiguous TMDb match — use Identify to pick the right title"
}

// resolveTMDb finds the TMDb id from existing NFO IDs, or by confident name
// matching when the title has no NFO yet.
func (s *Service) resolveTMDb(ctx context.Context, t *upkeepTitle) (int, string) {
	if t.tmdb > 0 {
		return t.tmdb, ""
	}
	if s.tmdb == nil {
		return 0, "TMDb is not configured"
	}
	source, external := "imdb_id", t.imdb
	if t.Kind == "tv" && t.tvdb > 0 {
		source, external = "tvdb_id", strconv.Itoa(t.tvdb)
	}
	if external != "" {
		var res struct {
			Movies []struct {
				ID int `json:"id"`
			} `json:"movie_results"`
			Shows []struct {
				ID int `json:"id"`
			} `json:"tv_results"`
		}
		key := fmt.Sprintf("find:%s:%s", source, external)
		if err := s.cached(ctx, key, &res, func() (any, error) {
			var r struct {
				Movies []struct {
					ID int `json:"id"`
				} `json:"movie_results"`
				Shows []struct {
					ID int `json:"id"`
				} `json:"tv_results"`
			}
			err := s.tmdb.Get(ctx, "/3/find/"+external, url.Values{"external_source": {source}}, &r)
			return r, err
		}); err == nil {
			if t.Kind == "movie" && len(res.Movies) > 0 {
				return res.Movies[0].ID, ""
			}
			if t.Kind == "tv" && len(res.Shows) > 0 {
				return res.Shows[0].ID, ""
			}
		}
	}
	return s.matchUpkeepTMDb(ctx, t)
}

// IdentifyUpkeepTitle assigns a chosen TMDb id to a library title and fills in
// its missing NFO and extras in place.
func (s *Service) IdentifyUpkeepTitle(id string, tmdbID int) error {
	if tmdbID <= 0 {
		return fmt.Errorf("invalid TMDb id")
	}
	resolveCtx, resolveCancel := context.WithTimeout(s.baseCtx, 15*time.Second)
	t := s.ensureUpkeepTitle(resolveCtx, id)
	resolveCancel()
	if t == nil {
		return ErrNotFound
	}
	ctx, err := s.startTask(TaskExtras, false)
	if err != nil {
		return err
	}
	s.clearUnavailable(ctx, t.ID, "")
	t.tmdb = tmdbID
	t.Unmatched = false
	s.refreshUpkeepTitle(t, nil)
	s.bump(func(k *UpkeepTask) { k.Total, k.Stage = 1, "Downloading" })
	go s.runFill(ctx, []*upkeepTitle{t}, nil)
	return nil
}

// NotifyItemsAdded inspects newly scanned library paths and adds any titles
// missing NFOs or extras to the upkeep audit without modifying library files.
func (s *Service) NotifyItemsAdded(paths []string) {
	if len(paths) == 0 || s.items == nil {
		return
	}
	pathSet := make(map[string]bool, len(paths))
	for _, p := range paths {
		pathSet[filepath.Clean(p)] = true
	}
	go func() {
		ctx, cancel := context.WithTimeout(s.baseCtx, 30*time.Second)
		defer cancel()
		items, err := s.items(ctx)
		if err != nil {
			return
		}
		libs := map[string]config.Library{}
		for _, l := range s.libs {
			libs[l.ID] = l
		}
		// Find which show folders or movie items were affected.
		showDirs := map[string]bool{}
		var matchedMovies []media.Item
		for _, it := range items {
			if !pathSet[filepath.Clean(it.Path)] {
				continue
			}
			lib, ok := libs[it.LibraryID]
			if !ok {
				continue
			}
			if it.Kind == "movie" {
				matchedMovies = append(matchedMovies, it)
			} else if it.Kind == "episode" {
				if rel, err := filepath.Rel(lib.Path, it.Path); err == nil && !strings.HasPrefix(rel, "..") {
					parts := strings.Split(filepath.ToSlash(rel), "/")
					if len(parts) >= 2 {
						showDirs[filepath.Join(lib.Path, parts[0])] = true
					}
				}
			}
		}
		if len(matchedMovies) == 0 && len(showDirs) == 0 {
			return
		}
		unavail := s.loadUnavailable(ctx)
		var added []*upkeepTitle
		for _, it := range matchedMovies {
			lib := libs[it.LibraryID]
			dir := filepath.Dir(it.Path)
			flat := filepath.Clean(dir) == filepath.Clean(lib.Path)
			t := &upkeepTitle{lib: lib, item: it, dir: dir, flat: flat}
			t.ID, t.Kind, t.Title, t.Year = "m:"+strconv.FormatInt(it.ID, 10), "movie", it.Title, it.Year
			if t.Year == 0 {
				if !flat {
					t.Year = ParseName(filepath.Base(dir)).Year
				}
				if t.Year == 0 {
					t.Year = ParseName(filepath.Base(it.Path)).Year
				}
			}
			t.tmdb, _ = strconv.Atoi(it.TMDbID)
			t.imdb = it.IMDbID
			t.nfo = strings.TrimSuffix(it.Path, filepath.Ext(it.Path)) + ".nfo"
			if !fileExists(t.nfo) {
				if movieNFOPath := filepath.Join(t.dir, "movie.nfo"); !flat && fileExists(movieNFOPath) {
					t.nfo = movieNFOPath
				}
			}
			s.refreshUpkeepTitle(t, unavail)
			added = append(added, t)
		}
		shows := map[string]*upkeepTitle{}
		if len(showDirs) > 0 {
			for _, it := range items {
				if it.Kind != "episode" {
					continue
				}
				lib, ok := libs[it.LibraryID]
				if !ok {
					continue
				}
				rel, err := filepath.Rel(lib.Path, it.Path)
				if err != nil || strings.HasPrefix(rel, "..") {
					continue
				}
				parts := strings.Split(filepath.ToSlash(rel), "/")
				if len(parts) < 2 {
					continue
				}
				dir := filepath.Join(lib.Path, parts[0])
				if !showDirs[dir] {
					continue
				}
				t := shows[dir]
				if t == nil {
					t = &upkeepTitle{lib: lib, item: it, dir: dir, nfo: filepath.Join(dir, "tvshow.nfo"), seasonOf: map[int]string{}}
					t.ID, t.Kind, t.Title = "s:"+dir, "tv", it.ShowTitle
					if m := reFolderYear.FindStringSubmatch(parts[0]); m != nil {
						t.Year, _ = strconv.Atoi(m[1])
					} else {
						t.Year = ParseName(parts[0]).Year
					}
					shows[dir] = t
				}
				t.episodes = append(t.episodes, episodeRef{it.SeasonNumber, it.EpisodeNumber, it.Path, it.ID})
				if seasonDir := filepath.Dir(it.Path); seasonDir != dir {
					if _, ok := t.seasonOf[it.SeasonNumber]; !ok {
						t.seasonOf[it.SeasonNumber] = seasonDir
					}
				}
			}
			for _, t := range shows {
				s.refreshUpkeepTitle(t, unavail)
				added = append(added, t)
			}
		}
		s.upkeep.mu.Lock()
		if s.upkeep.titles == nil {
			s.upkeep.titles = make(map[string]*upkeepTitle, len(added))
		}
		for _, t := range added {
			s.upkeep.titles[t.ID] = t
		}
		s.upkeep.mu.Unlock()
		s.rebuildAuditLocked()
		var unmatched []string
		for _, t := range added {
			if t.Unmatched {
				unmatched = append(unmatched, t.ID)
			}
		}
		s.fillNewUnmatched(unmatched)
	}()
}

// fillNewUnmatched runs Fill Missing on newly scanned titles that carry no
// provider IDs, when enabled in settings. Fill only identifies a title on a
// confident TMDb match, so ambiguous ones stay unmatched for Identify. When
// another upkeep action is running, the titles wait until it ends.
func (s *Service) fillNewUnmatched(ids []string) {
	if !s.fillNewTitlesEnabled() {
		return
	}
	s.upkeep.mu.Lock()
	if s.upkeep.newUnmatched == nil {
		s.upkeep.newUnmatched = map[string]bool{}
	}
	for _, id := range ids {
		s.upkeep.newUnmatched[id] = true
	}
	for {
		pending := make([]string, 0, len(s.upkeep.newUnmatched))
		for id := range s.upkeep.newUnmatched {
			pending = append(pending, id)
		}
		clear(s.upkeep.newUnmatched)
		s.upkeep.mu.Unlock()
		if len(pending) == 0 {
			return
		}
		err := s.StartFill(pending)
		if !errors.Is(err, ErrUpkeepBusy) {
			if err != nil {
				s.log.Info("library upkeep: new titles not filled", "titles", len(pending), "error", err)
			}
			return
		}
		s.upkeep.mu.Lock()
		for _, id := range pending {
			s.upkeep.newUnmatched[id] = true
		}
		// The action that blocked the fill retries these when it ends, unless
		// it ended in the meantime.
		if s.upkeep.audit.Auditing || (s.upkeep.task != nil && s.upkeep.task.Running) {
			s.upkeep.mu.Unlock()
			return
		}
	}
}

// fillTitle prepares the missing files in staging, then links them into the
// title's folder. A hard link can't replace anything, and a file only ever
// appears complete.
func (s *Service) fillTitle(ctx context.Context, t *upkeepTitle, worker int, kinds map[string]bool) (int, int, []string, error) {
	// Re-read the title's current NFO and files from disk so edits made since
	// the last audit (e.g. updated actor URLs or added TMDb IDs) are honored
	// instead of staging stale URLs and marking fresh assets unavailable.
	cur := *t
	s.refreshUpkeepTitle(&cur, nil)
	m := filterMissing(cur.Missing, kinds)
	expected := m.total()
	if expected == 0 {
		return 0, 0, nil, nil
	}
	root := filepath.Join(filepath.Dir(filepath.Clean(cur.lib.Path)), stagingName)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return 0, expected, nil, err
	}
	if same, err := sameDevice(root, cur.lib.Path); err != nil || !same {
		return 0, expected, nil, fmt.Errorf("staging folder is not on the library's filesystem")
	}
	dir := filepath.Join(root, fmt.Sprintf("job-fill-%d", worker))
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return 0, expected, nil, err
	}
	defer os.RemoveAll(dir)
	var warnings []string
	wantActors := len(kinds) == 0 || kinds["actors"]
	resolvedID := 0
	nfosAdded := 0
	actorsAdded := 0
	if m.Actors > 0 && !cur.flat {
		actorsAdded = s.stageActors(ctx, dir, &cur, cur.actors)
	}
	if m.NFO+m.Poster+m.Fanart+m.Logo+m.Theme+m.Trailer+m.Seasons+m.Stills > 0 {
		id, reason := s.resolveTMDb(ctx, &cur)
		resolvedID = id
		if id > 0 || (cur.Kind == "tv" && cur.tvdb > 0) {
			var err error
			if cur.Kind == "movie" {
				err = s.stageMovieArt(ctx, dir, id, &cur, m, wantActors, &warnings, &nfosAdded)
			} else {
				err = s.stageShowArt(ctx, dir, id, &cur, m, wantActors, &warnings, &nfosAdded)
			}
			if err != nil && ctx.Err() == nil {
				s.log.Warn("library upkeep: metadata failed", "title", cur.Title, "error", err)
				warnings = append(warnings, err.Error())
			}
			for _, w := range warnings {
				s.log.Warn("library upkeep: extra failed", "title", cur.Title, "warning", w)
			}
		} else if reason != "" && ctx.Err() == nil {
			warnings = append(warnings, reason)
		}
	}
	added, err := linkInto(dir, cur.dir)
	added += actorsAdded + nfosAdded
	// Record cleanly-checked assets that aren't available online so they don't
	// stay stuck in the actionable queue after Fill in finishes.
	if err == nil && len(warnings) == 0 && ctx.Err() == nil {
		probe := cur
		s.refreshUpkeepTitle(&probe, nil)
		if m.Actors > 0 && probe.Missing.Actors > 0 {
			s.markUnavailable(ctx, cur.ID, "actors")
		}
		if resolvedID > 0 || (cur.Kind == "tv" && cur.tvdb > 0) {
			if m.Poster > 0 && probe.Missing.Poster > 0 {
				s.markUnavailable(ctx, cur.ID, "poster")
			}
			if m.Fanart > 0 && probe.Missing.Fanart > 0 {
				s.markUnavailable(ctx, cur.ID, "fanart")
			}
			if m.Logo > 0 && probe.Missing.Logo > 0 {
				s.markUnavailable(ctx, cur.ID, "logo")
			}
			if m.Theme > 0 && probe.Missing.Theme > 0 {
				s.markUnavailable(ctx, cur.ID, "theme")
			}
			if m.Trailer > 0 && probe.Missing.Trailer > 0 {
				s.markUnavailable(ctx, cur.ID, "trailer")
			}
			if m.Seasons > 0 && probe.Missing.Seasons > 0 {
				s.markUnavailable(ctx, cur.ID, "seasons")
			}
			if m.Stills > 0 && probe.Missing.Stills > 0 {
				s.markUnavailable(ctx, cur.ID, "stills")
			}
		}
	}
	return added, expected, warnings, err
}

func (s *Service) stageActors(ctx context.Context, dir string, cur *upkeepTitle, actors []actorRef) int {
	shared := s.sharedActorsDir()
	target := shared
	if target == "" {
		target = filepath.Join(dir, ".actors")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return 0
	}

	// Only fetch TMDb credits when at least one missing actor lacks a valid NFO thumb
	// (or Wikidata fallback is active and benefits from exact TMDb person IDs).
	var byName map[string]tmdbPersonInfo
	if cur != nil && s.tmdb != nil {
		needCredits := s.fetchWikidata != nil
		if !needCredits {
			for _, a := range actors {
				if actorImageURL(a.thumb) == "" {
					needCredits = true
					break
				}
			}
		}
		if needCredits {
			if tmdbID, _ := s.resolveTMDb(ctx, cur); tmdbID > 0 {
				byName = s.tmdbCreditsByName(ctx, cur.Kind, tmdbID)
			}
		}
	}

	var added int
	var addMu sync.Mutex
	var wg sync.WaitGroup
	limit := make(chan struct{}, 4)
	for _, a := range actors {
		if shared != "" && media.FindActorThumb(a.name, shared) != "" {
			continue
		}
		wg.Add(1)
		limit <- struct{}{}
		go func(a actorRef) {
			defer wg.Done()
			defer func() { <-limit }()
			var data []byte
			info := byName[foldName(a.name)]
			if link := actorImageURL(a.thumb); link != "" {
				if b, err := s.fetchImage(ctx, link); err == nil && len(b) > 0 {
					data = b
				}
			}
			if len(data) == 0 && info.profile != "" {
				if b, err := s.fetchImage(ctx, actorImageSize+info.profile); err == nil && len(b) > 0 {
					data = b
				}
			}
			if len(data) == 0 && s.fetchWikidata != nil {
				if b, err := s.fetchWikidata(ctx, a.name, info.id); err == nil && len(b) > 0 {
					data = b
				}
			}
			if len(data) == 0 {
				return
			}
			if shared != "" {
				if written, werr := writeActorPortrait(target, a.name, data, false); werr == nil && written != "" {
					addMu.Lock()
					added++
					addMu.Unlock()
				}
				return
			}
			name := media.ActorImageFile(a.name)
			if strings.HasPrefix(string(data), "\x89PNG") {
				name = strings.TrimSuffix(name, ".jpg") + ".png"
			}
			_ = writeNew(filepath.Join(target, name), data)
		}(a)
	}
	wg.Wait()
	return added
}

func (s *Service) stageMovieArt(ctx context.Context, dir string, id int, t *upkeepTitle, m MissingCounts, wantActors bool, warnings *[]string, nfosAdded *int) error {
	if m.NFO+m.Poster+m.Fanart+m.Logo+m.Trailer == 0 {
		return nil
	}
	if m.NFO+m.Poster+m.Fanart+m.Logo > 0 {
		full, err := s.movieFull(ctx, id)
		if err != nil {
			return err
		}
		if m.NFO > 0 {
			nfo, err := s.movieNFO(ctx, full, filepath.Base(t.item.Path), s.nfoCertCountries()...)
			if err != nil {
				return err
			}
			if err := s.fillDocument(ctx, t, nil, nfo, nfosAdded); err != nil {
				return err
			}
			if wantActors && !t.flat {
				s.saveActors(ctx, dir, full.Credits, warnings)
			}
		}
		if m.Poster+m.Fanart+m.Logo > 0 {
			images, err := s.images(ctx, "movie", id, full.OriginalLang)
			if err != nil {
				return err
			}
			posterName, fanartName := "poster.jpg", "fanart.jpg"
			if t.flat {
				s := stem(t.item.Path)
				posterName, fanartName = s+"-poster.jpg", s+"-fanart.jpg"
			}
			if p := pickImage(images.Posters, "en", "de", "", full.OriginalLang); m.Poster > 0 && p != "" {
				s.saveArtwork(ctx, dir, posterName, p, warnings)
			}
			if p := pickImage(images.Backdrops, "", "en", "de", full.OriginalLang); m.Fanart > 0 && p != "" {
				s.saveArtwork(ctx, dir, fanartName, p, warnings)
			}
			if m.Logo > 0 && !t.flat && !s.saveFanartLogo(ctx, dir, "movies", id, full.OriginalLang, warnings) {
				s.saveLogo(ctx, dir, images.Logos, full.OriginalLang, warnings)
			}
		}
	}
	if m.Trailer > 0 && !t.flat {
		s.saveTrailer(ctx, dir, id, warnings)
	}
	return nil
}

func (s *Service) stageShowArt(ctx context.Context, dir string, id int, t *upkeepTitle, m MissingCounts, wantActors bool, warnings *[]string, nfosAdded *int) error {
	var full tmdbShow
	var err error
	useTVDb := false
	if id > 0 && s.tmdb != nil {
		full, err = s.showFull(ctx, id)
	} else {
		err = os.ErrNotExist
	}
	if err != nil {
		if !isNotFoundErr(err) {
			return err
		}
		if t.tvdb > 0 && s.tvdbClient() != nil {
			tvFull, tvErr := s.tvdbShowFull(ctx, t.tvdb)
			if tvErr == nil {
				full = tvFull
				useTVDb = true
			} else if !isNotFoundErr(tvErr) {
				return tvErr
			}
		}
		if !useTVDb {
			// Show is not on TMDb (deleted or TVDb-only) and TVDb fallback is
			// unavailable. Still try Fanart.tv (via TVDb ID) and ThemerrDB, then
			// return cleanly so fillTitle marks genuinely unfillable items unavailable
			// instead of failing forever on every upkeep run.
			if m.Logo > 0 && t.tvdb > 0 {
				s.saveFanartLogo(ctx, dir, "tv", t.tvdb, "", warnings)
			}
			if m.Theme > 0 && id > 0 {
				s.saveTheme(ctx, dir, id, warnings)
			}
			return nil
		}
	}
	if m.NFO > 0 && t.missingShowNFO {
		nfo, err := s.showNFO(ctx, full, s.nfoCertCountries()...)
		if err != nil {
			return err
		}
		if err := s.fillDocument(ctx, t, nil, nfo, nfosAdded); err != nil {
			return err
		}
		if wantActors {
			s.saveActors(ctx, dir, full.Credits, warnings)
		}
	}
	tvdb := t.tvdb
	if tvdb == 0 {
		tvdb = full.External.TVDb
	}
	var tvdbArt tvdbShowArtwork
	var tvdbArtLoaded bool
	loadTVDbArt := func() (tvdbShowArtwork, error) {
		if tvdbArtLoaded {
			return tvdbArt, nil
		}
		a, aerr := s.tvdbArtwork(ctx, tvdb)
		if aerr != nil {
			return tvdbShowArtwork{}, aerr
		}
		tvdbArt = a
		tvdbArtLoaded = true
		return tvdbArt, nil
	}
	if m.Poster+m.Fanart+m.Logo > 0 {
		var images tmdbImages
		if useTVDb {
			art, aerr := loadTVDbArt()
			if aerr != nil {
				return aerr
			}
			images = richToBasicImages(art.Show)
		} else {
			var ierr error
			images, ierr = s.images(ctx, "tv", id, full.OriginalLang)
			if ierr != nil {
				return ierr
			}
		}
		if p := pickImage(images.Posters, "en", "de", "", full.OriginalLang); m.Poster > 0 && p != "" {
			s.saveArtwork(ctx, dir, "poster.jpg", p, warnings)
		}
		if p := pickImage(images.Backdrops, "", "en", "de", full.OriginalLang); m.Fanart > 0 && p != "" {
			s.saveArtwork(ctx, dir, "fanart.jpg", p, warnings)
		}
		if m.Logo > 0 && !s.saveFanartLogo(ctx, dir, "tv", tvdb, full.OriginalLang, warnings) {
			s.saveLogo(ctx, dir, images.Logos, full.OriginalLang, warnings)
		}
	}
	if m.Theme > 0 && id > 0 {
		s.saveTheme(ctx, dir, id, warnings)
	}
	if m.Seasons > 0 {
		for _, n := range t.seasons {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var path string
			if useTVDb {
				if art, aerr := loadTVDbArt(); aerr == nil {
					path = pickImage(richToBasicList(art.Seasons[n]), "en", "de", "", full.OriginalLang)
				}
			} else {
				path = s.seasonPoster(ctx, id, n, full.OriginalLang)
			}
			if path == "" {
				continue
			}
			rel, err := filepath.Rel(t.dir, t.seasonOf[n])
			if err != nil {
				continue
			}
			target := filepath.Join(dir, rel)
			if n == 0 {
				target = dir
			}
			if os.MkdirAll(target, 0o755) == nil {
				s.saveArtwork(ctx, target, seasonPosterName(n), path, warnings)
			}
		}
	}
	seasons := map[int]map[int]tmdbEpisode{}
	loadSeason := func(season int) map[int]tmdbEpisode {
		if list, ok := seasons[season]; ok {
			return list
		}
		var list map[int]tmdbEpisode
		var serr error
		if useTVDb {
			list, serr = s.tvdbSeasonFull(ctx, tvdb, season)
		} else {
			list, serr = s.seasonFull(ctx, id, season)
		}
		if serr != nil {
			list = map[int]tmdbEpisode{}
		}
		seasons[season] = list
		return list
	}
	if m.NFO > 0 && len(t.missingEpNFOs) > 0 {
		showName := full.Name
		if showName == "" {
			showName = t.Title
		}
		for _, ep := range t.missingEpNFOs {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			list := loadSeason(ep.season)
			end := ep.episode
			if _, _, parsedEnd, _, ok := ParseEpisode(filepath.Base(ep.video)); ok && parsedEnd > end {
				end = parsedEnd
			}
			var docs []any
			for n := ep.episode; n <= end; n++ {
				meta, ok := list[n]
				if !ok {
					meta = tmdbEpisode{Name: fmt.Sprintf("Episode %d", n)}
				}
				var ext tmdbExternal
				if useTVDb {
					ext = tmdbExternal{TVDb: meta.TVDbID}
				} else {
					ext = s.episodeExternal(ctx, id, ep.season, n)
				}
				docs = append(docs, s.episodeDoc(ctx, showName, meta, ep.season, n, ext, filepath.Base(ep.video)))
			}
			nfo, err := renderNFO(docs...)
			if err != nil {
				continue
			}
			if err := s.fillDocument(ctx, t, &ep, nfo, nfosAdded); err != nil {
				return err
			}
		}
	}
	if m.Stills > 0 {
		for _, ep := range t.stills {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			still := loadSeason(ep.season)[ep.episode].Still
			if still == "" {
				continue
			}
			rel, err := filepath.Rel(t.dir, filepath.Dir(ep.video))
			if err != nil {
				continue
			}
			target := filepath.Join(dir, rel)
			if os.MkdirAll(target, 0o755) == nil {
				s.saveArtwork(ctx, target, stem(ep.video)+".jpg", still, warnings)
			}
		}
	}
	return nil
}

// linkInto adds every staged file to the title's folder. An existing file wins.
func linkInto(staged, target string) (int, error) {
	added := 0
	err := filepath.WalkDir(staged, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(staged, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(target, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := publishFileExclusive(p, dst); err != nil {
			if errors.Is(err, os.ErrExist) {
				return nil
			}
			return err
		}
		added++
		return nil
	})
	return added, err
}
