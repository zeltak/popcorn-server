package server

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"popcorn/internal/config"
	"popcorn/internal/media"
)

// Subtitle search and download for clients ("Search Subtitles" in the player).
// Providers: Wizdom (Hebrew, no account) and opensubtitles.com (needs an API
// consumer key and an account in config). Downloads are saved beside the video
// as <stem>.<lang>[.<n>].<ext> so every sidecar scanner picks them up.

type subtitleResult struct {
	Provider        string `json:"provider"`
	ID              string `json:"id"`
	Release         string `json:"release"`
	Language        string `json:"language"`
	HearingImpaired bool   `json:"hearingImpaired"`
	Downloads       int    `json:"downloads"`
	HashMatch       bool   `json:"hashMatch"`
	Score           int    `json:"score"`
}

type subtitleQuery struct {
	IMDbID    string // movie or show IMDb id (tt…)
	Season    int
	Episode   int
	Episodic  bool
	Languages []string
	Video     string
	Hash      string
}

type subtitleProvider interface {
	Name() string
	Search(ctx context.Context, q subtitleQuery) ([]subtitleResult, error)
	Download(ctx context.Context, id string) (name string, data []byte, err error)
}

var subtitleHTTP = &http.Client{Timeout: 25 * time.Second}

const subtitleUserAgent = "Cinnamon v0.1"

func (a *App) subtitleProviders() []subtitleProvider {
	out := []subtitleProvider{wizdomProvider{}}
	if a.config().OpenSubtitles.Enabled() {
		out = append(out, openSubtitlesFor(a.config().OpenSubtitles))
	}
	return out
}

func (a *App) subtitleSearch(w http.ResponseWriter, r *http.Request) {
	item, ok := a.lookupItem(w, r)
	if !ok {
		return
	}
	q, err := a.subtitleQueryFor(r.Context(), item, r.URL.Query().Get("languages"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		results  = []subtitleResult{}
		failures = []string{}
	)
	for _, p := range a.subtitleProviders() {
		wg.Add(1)
		go func(p subtitleProvider) {
			defer wg.Done()
			found, err := p.Search(r.Context(), q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				a.log.Warn("subtitle search failed", "provider", p.Name(), "item", item.ID, "error", err)
				failures = append(failures, p.Name())
				return
			}
			results = append(results, found...)
		}(p)
	}
	wg.Wait()
	stem := strings.TrimSuffix(filepath.Base(item.Path), filepath.Ext(item.Path))
	for i := range results {
		results[i].Score = releaseScore(stem, results[i].Release)
	}
	sort.SliceStable(results, func(i, j int) bool {
		x, y := results[i], results[j]
		if x.HashMatch != y.HashMatch {
			return x.HashMatch
		}
		if x.Score != y.Score {
			return x.Score > y.Score
		}
		return x.Downloads > y.Downloads
	})
	if len(results) > 60 {
		results = results[:60]
	}
	providers := []string{}
	for _, p := range a.subtitleProviders() {
		providers = append(providers, p.Name())
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results, "providers": providers, "failed": failures})
}

func (a *App) subtitleDownload(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	// Downloading writes a file into the library, so it needs the same trust
	// as adding content without review. Searching stays open to everyone.
	if !a.userCanAutoApprove(r.Context(), user) {
		http.Error(w, "subtitle downloads need approval; ask an admin", http.StatusForbidden)
		return
	}
	item, ok := a.lookupItem(w, r)
	if !ok {
		return
	}
	var req struct {
		Provider string `json:"provider"`
		ID       string `json:"id"`
		Language string `json:"language"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	var provider subtitleProvider
	for _, p := range a.subtitleProviders() {
		if p.Name() == req.Provider {
			provider = p
		}
	}
	lang := normalizeSubtitleLanguage(req.Language)
	if provider == nil || req.ID == "" || lang == "" {
		http.Error(w, "unknown provider, id or language", http.StatusBadRequest)
		return
	}
	video := media.ResolveExistingPath(item.Path)
	if video == "" {
		http.Error(w, "video file not found", http.StatusNotFound)
		return
	}
	name, data, err := provider.Download(r.Context(), req.ID)
	if err != nil {
		a.log.Warn("subtitle download failed", "provider", req.Provider, "item", item.ID, "error", err)
		http.Error(w, "download failed: "+err.Error(), http.StatusBadGateway)
		return
	}
	path, err := saveSubtitle(video, lang, name, data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	a.log.Info("subtitle downloaded", "provider", req.Provider, "item", item.ID, "path", path)
	if bin := a.config().AlassPath; bin != "" {
		if err := a.retimeSubtitle(r.Context(), bin, video, path); err != nil {
			a.log.Warn("subtitle re-timing failed; kept as downloaded", "item", item.ID, "error", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": filepath.Base(path), "language": lang})
}

// retimeSubtitle aligns a downloaded subtitle to the video's speech with alass,
// which also fixes framerate mismatches and mid-file jumps (ad breaks, cuts).
// Subtitles made for another release are often seconds off. On any failure the
// file stays exactly as downloaded.
func (a *App) retimeSubtitle(ctx context.Context, bin, video, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	tmp := strings.TrimSuffix(path, filepath.Ext(path)) + ".retimed" + filepath.Ext(path)
	defer os.Remove(tmp)
	cmd := exec.CommandContext(ctx, bin, video, path, tmp)
	cmd.Env = append(os.Environ(), "ALASS_FFMPEG_PATH="+a.config().FFmpegPath, "ALASS_FFPROBE_PATH="+a.config().FFprobePath)
	if out, err := cmd.CombinedOutput(); err != nil {
		if len(out) > 300 {
			out = out[len(out)-300:]
		}
		return fmt.Errorf("%w: %s", err, out)
	}
	if info, err := os.Stat(tmp); err != nil || info.Size() == 0 {
		return errors.New("alass wrote no subtitle")
	}
	return os.Rename(tmp, path)
}

func (a *App) subtitleQueryFor(ctx context.Context, item media.Item, languages string) (subtitleQuery, error) {
	q := subtitleQuery{Video: media.ResolveExistingPath(item.Path)}
	for _, l := range strings.Split(languages, ",") {
		if l = normalizeSubtitleLanguage(l); l != "" {
			q.Languages = append(q.Languages, l)
		}
	}
	if len(q.Languages) == 0 {
		q.Languages = []string{"he", "en"}
	}
	if item.Kind == "episode" {
		q.Episodic, q.Season, q.Episode = true, item.SeasonNumber, item.EpisodeNumber
		if q.Season <= 0 || q.Episode <= 0 {
			return q, errors.New("this episode has no season and episode number to search by")
		}
		tmdbID := ""
		for _, lib := range a.config().Libraries {
			if lib.ID == item.LibraryID {
				if nfo := media.ShowNFOPath(lib.Path, item.Path); nfo != "" {
					q.IMDbID, tmdbID, _ = media.ReadNFOExternalIDs(nfo)
				}
			}
		}
		if q.IMDbID == "" {
			q.IMDbID = a.subtitleIMDbID(ctx, "tv", tmdbID, item.ShowTitle, 0)
		}
		if q.IMDbID == "" {
			return q, fmt.Errorf("could not find an IMDb id for %q to search by", item.ShowTitle)
		}
	} else {
		q.IMDbID = item.IMDbID
		if q.IMDbID == "" {
			q.IMDbID = a.subtitleIMDbID(ctx, "movie", item.TMDbID, item.Title, item.Year)
		}
		if q.IMDbID == "" {
			return q, fmt.Errorf("could not find an IMDb id for %q to search by", item.Title)
		}
	}
	if q.Video != "" {
		q.Hash, _ = openSubtitlesHash(q.Video)
	}
	return q, nil
}

// subtitleIMDbID fills in an IMDb id the NFO lacks: from the TMDb id when there
// is one, otherwise from a Seerr title search that only accepts an exact title
// (and year, for movies), so a near-miss never fetches another title's subtitles.
func (a *App) subtitleIMDbID(ctx context.Context, mediaType, tmdbID, title string, year int) string {
	n, _ := strconv.Atoi(tmdbID)
	if n == 0 && title != "" && a.config().Seerr.Enabled() {
		var search struct {
			Results []struct {
				ID           int    `json:"id"`
				MediaType    string `json:"mediaType"`
				Title        string `json:"title"`
				Name         string `json:"name"`
				ReleaseDate  string `json:"releaseDate"`
				FirstAirDate string `json:"firstAirDate"`
			} `json:"results"`
		}
		if a.seerrDo(ctx, http.MethodGet, "search", url.Values{"query": {title}, "page": {"1"}}, nil, &search) == nil {
			for _, r := range search.Results {
				date := firstNonEmpty(r.ReleaseDate, r.FirstAirDate)
				if r.MediaType == mediaType && strings.EqualFold(firstNonEmpty(r.Title, r.Name), title) &&
					(year == 0 || strings.HasPrefix(date, strconv.Itoa(year))) {
					n = r.ID
					break
				}
			}
		}
	}
	if n == 0 {
		return ""
	}
	id := strconv.Itoa(n)
	return a.imdbIDsFor(ctx, []careerCredit{{MediaType: mediaType, TMDbID: n}}, 5*time.Second)[mediaType+":"+id]
}

var subtitleLangPattern = regexp.MustCompile(`^[a-z]{2,3}$`)

func normalizeSubtitleLanguage(l string) string {
	l = strings.ToLower(strings.TrimSpace(l))
	if i := strings.IndexAny(l, "-_"); i > 0 {
		l = l[:i]
	}
	switch l {
	case "heb", "iw":
		l = "he"
	case "eng":
		l = "en"
	}
	if !subtitleLangPattern.MatchString(l) {
		return ""
	}
	return l
}

var releaseTokens = regexp.MustCompile(`[a-z0-9]+`)

// releaseScore counts shared release tokens (resolution, source, codec, group)
// between the video file name and a subtitle's release name.
func releaseScore(video, release string) int {
	have := map[string]bool{}
	for _, t := range releaseTokens.FindAllString(strings.ToLower(video), -1) {
		have[t] = true
	}
	score := 0
	seen := map[string]bool{}
	for _, t := range releaseTokens.FindAllString(strings.ToLower(release), -1) {
		if have[t] && !seen[t] {
			seen[t] = true
			score++
		}
	}
	return score
}

var subtitleExts = map[string]bool{".srt": true, ".ass": true, ".ssa": true, ".vtt": true, ".sub": true}

func saveSubtitle(video, lang, name string, data []byte) (string, error) {
	ext := strings.ToLower(filepath.Ext(name))
	if !subtitleExts[ext] {
		ext = ".srt"
	}
	if ext != ".sub" {
		data = toUTF8(data, lang)
	}
	stem := strings.TrimSuffix(video, filepath.Ext(video))
	for n := 0; n < 50; n++ {
		path := stem + "." + lang + ext
		if n > 0 {
			path = stem + "." + lang + "." + strconv.Itoa(n) + ext
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if _, err := f.Write(data); err != nil {
			f.Close()
			os.Remove(path)
			return "", err
		}
		return path, f.Close()
	}
	return "", errors.New("too many subtitle files for this language")
}

// toUTF8 converts legacy single-byte subtitles (cp1255 Hebrew, cp1252 otherwise).
func toUTF8(data []byte, lang string) []byte {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if utf8.Valid(data) {
		return data
	}
	var b strings.Builder
	b.Grow(len(data) * 2)
	for _, c := range data {
		b.WriteRune(decodeLegacy(c, lang == "he"))
	}
	return []byte(b.String())
}

var cp1252High = [32]rune{
	0x20AC, 0xFFFD, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021, 0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0xFFFD, 0x017D, 0xFFFD,
	0xFFFD, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014, 0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0xFFFD, 0x017E, 0x0178,
}

func decodeLegacy(c byte, hebrew bool) rune {
	switch {
	case c < 0x80:
		return rune(c)
	case c < 0xA0:
		return cp1252High[c-0x80]
	case !hebrew:
		return rune(c)
	case c == 0xA4:
		return 0x20AA // ₪
	case c == 0xAA:
		return 0x00D7
	case c == 0xBA:
		return 0x00F7
	case c < 0xC0:
		return rune(c)
	case c <= 0xC9:
		return 0x05B0 + rune(c-0xC0)
	case c >= 0xCB && c <= 0xD3:
		return 0x05BB + rune(c-0xCB)
	case c >= 0xD4 && c <= 0xD8:
		return 0x05F0 + rune(c-0xD4)
	case c >= 0xE0 && c <= 0xFA:
		return 0x05D0 + rune(c-0xE0)
	case c == 0xFD:
		return 0x200E
	case c == 0xFE:
		return 0x200F
	}
	return 0xFFFD
}

// openSubtitlesHash is the 64-bit OpenSubtitles hash: size plus the
// little-endian uint64 sum of the first and last 64 KiB.
func openSubtitlesHash(path string) (string, error) {
	const chunk = 65536
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	size := info.Size()
	if size < chunk*2 {
		return "", errors.New("file too small to hash")
	}
	hash := uint64(size)
	buf := make([]byte, chunk)
	for _, off := range []int64{0, size - chunk} {
		if _, err := f.ReadAt(buf, off); err != nil {
			return "", err
		}
		for i := 0; i < chunk; i += 8 {
			hash += binary.LittleEndian.Uint64(buf[i:])
		}
	}
	return fmt.Sprintf("%016x", hash), nil
}

func getJSON(ctx context.Context, req *http.Request, v any) error {
	req = req.WithContext(ctx)
	req.Header.Set("User-Agent", subtitleUserAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := subtitleHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(v)
}

func fetch(ctx context.Context, rawURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", subtitleUserAgent)
	resp, err := subtitleHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 20<<20))
}

// unpackSubtitle returns the first subtitle file inside a zip, or the data itself.
func unpackSubtitle(name string, data []byte) (string, []byte, error) {
	if !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return name, data, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", nil, err
	}
	for _, f := range zr.File {
		if !subtitleExts[strings.ToLower(filepath.Ext(f.Name))] || f.UncompressedSize64 > 10<<20 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", nil, err
		}
		body, err := io.ReadAll(io.LimitReader(rc, 10<<20))
		rc.Close()
		return filepath.Base(f.Name), body, err
	}
	return "", nil, errors.New("archive has no subtitle file")
}

// Wizdom: Hebrew subtitles by IMDb id.

type wizdomProvider struct{}

func (wizdomProvider) Name() string { return "wizdom" }

func (wizdomProvider) Search(ctx context.Context, q subtitleQuery) ([]subtitleResult, error) {
	wantsHebrew := false
	for _, l := range q.Languages {
		wantsHebrew = wantsHebrew || l == "he"
	}
	if !wantsHebrew {
		return nil, nil
	}
	v := url.Values{"action": {"by_id"}, "imdb": {q.IMDbID}, "season": {""}, "episode": {""}, "version": {""}}
	if q.Episodic {
		v.Set("season", strconv.Itoa(q.Season))
		v.Set("episode", strconv.Itoa(q.Episode))
	}
	req, _ := http.NewRequest(http.MethodGet, "https://wizdom.xyz/api/search?"+v.Encode(), nil)
	var rows []struct {
		ID      json.Number `json:"id"`
		Version string      `json:"versioname"`
	}
	if err := getJSON(ctx, req, &rows); err != nil {
		return nil, err
	}
	out := make([]subtitleResult, 0, len(rows))
	for _, row := range rows {
		out = append(out, subtitleResult{Provider: "wizdom", ID: row.ID.String(), Release: row.Version, Language: "he"})
	}
	return out, nil
}

func (wizdomProvider) Download(ctx context.Context, id string) (string, []byte, error) {
	if _, err := strconv.Atoi(id); err != nil {
		return "", nil, errors.New("invalid id")
	}
	data, err := fetch(ctx, "https://wizdom.xyz/api/files/sub/"+id)
	if err != nil {
		return "", nil, err
	}
	return unpackSubtitle(id+".srt", data)
}

// opensubtitles.com REST API.

type openSubtitlesProvider struct {
	cfg config.OpenSubtitles
}

var openSubtitlesSession struct {
	sync.Mutex
	token, base string
	expires     time.Time
}

func openSubtitlesFor(cfg config.OpenSubtitles) openSubtitlesProvider {
	return openSubtitlesProvider{cfg: cfg}
}

func (openSubtitlesProvider) Name() string { return "opensubtitles" }

func (p openSubtitlesProvider) request(method, rawURL string, body any) (*http.Request, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, rawURL, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Api-Key", p.cfg.APIKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (p openSubtitlesProvider) Search(ctx context.Context, q subtitleQuery) ([]subtitleResult, error) {
	id := strings.TrimPrefix(q.IMDbID, "tt")
	if _, err := strconv.Atoi(id); err != nil {
		return nil, errors.New("invalid IMDb id")
	}
	// The API redirects unless parameters are sorted and lower-case.
	v := url.Values{"languages": {strings.Join(q.Languages, ",")}}
	if q.Episodic {
		v.Set("parent_imdb_id", id)
		v.Set("season_number", strconv.Itoa(q.Season))
		v.Set("episode_number", strconv.Itoa(q.Episode))
	} else {
		v.Set("imdb_id", id)
	}
	if q.Hash != "" {
		v.Set("moviehash", q.Hash)
	}
	req, err := p.request(http.MethodGet, "https://api.opensubtitles.com/api/v1/subtitles?"+v.Encode(), nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Data []struct {
			Attributes struct {
				Language        string `json:"language"`
				Downloads       int    `json:"download_count"`
				HearingImpaired bool   `json:"hearing_impaired"`
				HashMatch       bool   `json:"moviehash_match"`
				Release         string `json:"release"`
				Files           []struct {
					FileID   int    `json:"file_id"`
					FileName string `json:"file_name"`
				} `json:"files"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := getJSON(ctx, req, &resp); err != nil {
		return nil, err
	}
	out := []subtitleResult{}
	for _, d := range resp.Data {
		a := d.Attributes
		if len(a.Files) == 0 {
			continue
		}
		out = append(out, subtitleResult{
			Provider: "opensubtitles", ID: strconv.Itoa(a.Files[0].FileID), Release: a.Release,
			Language: normalizeSubtitleLanguage(a.Language), HearingImpaired: a.HearingImpaired,
			Downloads: a.Downloads, HashMatch: a.HashMatch,
		})
	}
	return out, nil
}

func (p openSubtitlesProvider) login(ctx context.Context) (string, string, error) {
	s := &openSubtitlesSession
	s.Lock()
	defer s.Unlock()
	if s.token != "" && time.Now().Before(s.expires) {
		return s.token, s.base, nil
	}
	req, err := p.request(http.MethodPost, "https://api.opensubtitles.com/api/v1/login",
		map[string]string{"username": p.cfg.Username, "password": p.cfg.Password})
	if err != nil {
		return "", "", err
	}
	var resp struct {
		Token   string `json:"token"`
		BaseURL string `json:"base_url"`
	}
	if err := getJSON(ctx, req, &resp); err != nil {
		return "", "", fmt.Errorf("login: %w", err)
	}
	base := "api.opensubtitles.com"
	if resp.BaseURL != "" && strings.HasSuffix(resp.BaseURL, "opensubtitles.com") {
		base = resp.BaseURL
	}
	s.token, s.base, s.expires = resp.Token, base, time.Now().Add(12*time.Hour)
	return s.token, s.base, nil
}

func (p openSubtitlesProvider) Download(ctx context.Context, id string) (string, []byte, error) {
	fileID, err := strconv.Atoi(id)
	if err != nil {
		return "", nil, errors.New("invalid id")
	}
	token, base, err := p.login(ctx)
	if err != nil {
		return "", nil, err
	}
	req, err := p.request(http.MethodPost, "https://"+base+"/api/v1/download", map[string]any{"file_id": fileID})
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	var resp struct {
		Link     string `json:"link"`
		FileName string `json:"file_name"`
		Message  string `json:"message"`
	}
	if err := getJSON(ctx, req, &resp); err != nil {
		return "", nil, err
	}
	if resp.Link == "" {
		return "", nil, fmt.Errorf("no download link: %s", resp.Message)
	}
	data, err := fetch(ctx, resp.Link)
	if err != nil {
		return "", nil, err
	}
	return unpackSubtitle(resp.FileName, data)
}
