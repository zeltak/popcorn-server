package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"popcorn/internal/media"
)

// Discovery for clients: people with full careers, combined ratings, Seerr
// search/requests, per-library video/audio specs and per-item media info.
// People and ratings use TMDb/OMDb when keys are configured and fall back to
// the user's Seerr instance (which proxies TMDb, IMDb and Rotten Tomatoes).

const tmdbImageBase = "https://image.tmdb.org/t/p/"

func tmdbImage(path, size string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return tmdbImageBase + size + "/" + strings.TrimPrefix(path, "/")
}

// --- Seerr client ---

func (a *App) seerrConfigured() bool { return a.config().Seerr.Enabled() }

var seerrHTTP = &http.Client{Timeout: 20 * time.Second}

func (a *App) seerrDo(ctx context.Context, method, path string, query url.Values, body, dest any) error {
	cfg := a.config().Seerr
	if !cfg.Enabled() {
		return errors.New("seerr is not configured")
	}
	u := strings.TrimRight(cfg.URL, "/") + "/api/v1/" + strings.TrimPrefix(path, "/")
	if len(query) > 0 {
		// Seerr rejects '+' for spaces in the query string.
		u += "?" + strings.ReplaceAll(query.Encode(), "+", "%20")
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", cfg.APIKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := seerrHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode/100 != 2 {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &msg)
		return fmt.Errorf("seerr %s: HTTP %d %s", path, resp.StatusCode, msg.Message)
	}
	if dest == nil {
		return nil
	}
	return json.Unmarshal(data, dest)
}

// --- small TTL cache ---

type ttlCache struct {
	mu   sync.Mutex
	data map[string]ttlEntry
}

type ttlEntry struct {
	value   any
	expires time.Time
}

func (c *ttlCache) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.data[key]
	if !ok || time.Now().After(e.expires) {
		return nil, false
	}
	return e.value, true
}

func (c *ttlCache) put(key string, value any, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.data == nil || len(c.data) > 4000 {
		c.data = map[string]ttlEntry{}
	}
	c.data[key] = ttlEntry{value: value, expires: time.Now().Add(ttl)}
}

func (c *ttlCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.data = nil
}

var discoverCache ttlCache

// --- library matching ---

type libraryMatch struct {
	LibraryID string `json:"libraryId"`
	ItemID    int64  `json:"itemId,omitempty"`
	ShowTitle string `json:"showTitle,omitempty"`
}

type libraryIndex struct {
	movies map[string]libraryMatch // tmdb id -> movie
	shows  map[string]libraryMatch // tmdb id -> show
}

// Only the worker touches the NAS. Publish immutable maps so cold-start
// requests can use the SQLite snapshot while missing show IDs are resolved.
func (a *App) libraryIndex(ctx context.Context) libraryIndex {
	if idx := a.discoveryIndex.Load(); idx != nil {
		return *idx
	}
	idx, _ := a.readLibraryIndex(ctx, false)
	return idx
}

func (a *App) libraryIndexWorker() {
	if idx, err := a.readLibraryIndex(a.ctx, false); err == nil {
		a.discoveryIndex.Store(&idx)
	}
	ticker := time.NewTicker(10 * time.Minute)
	defer ticker.Stop()
	for {
		if idx, err := a.readLibraryIndex(a.ctx, true); err == nil {
			a.discoveryIndex.Store(&idx)
		}
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

type showSource struct {
	path     string
	modified int64
	match    libraryMatch
}
type showID struct {
	Modified int64
	ID       string
}

const showIndexKey = "cinnamon.showIDs.v1"

func (a *App) readLibraryIndex(ctx context.Context, refresh bool) (libraryIndex, error) {
	idx := libraryIndex{movies: map[string]libraryMatch{}, shows: map[string]libraryMatch{}}
	db := a.store.DB()
	rows, err := db.QueryContext(ctx, `SELECT id, library_id, tmdb_id FROM media_items WHERE kind='movie' AND COALESCE(tmdb_id,'')!=''`)
	if err != nil {
		return idx, err
	}
	for rows.Next() {
		var m libraryMatch
		var id string
		if err := rows.Scan(&m.ItemID, &m.LibraryID, &id); err != nil {
			rows.Close()
			return idx, err
		}
		idx.movies[id] = m
	}
	if err := rows.Err(); err != nil {
		return idx, err
	}
	var raw string
	var cached map[string]showID
	if db.QueryRowContext(ctx, `SELECT value FROM app_settings WHERE key=?`, showIndexKey).Scan(&raw) == nil {
		if json.Unmarshal([]byte(raw), &cached) != nil {
			cached = nil
		}
	}
	rows, err = db.QueryContext(ctx, `SELECT library_id,show_title,nfo_path,nfo_mtime_unix FROM media_shows WHERE COALESCE(nfo_path,'')!=''`)
	if err != nil {
		return idx, err
	}
	var shows []showSource
	for rows.Next() {
		var s showSource
		if err := rows.Scan(&s.match.LibraryID, &s.match.ShowTitle, &s.path, &s.modified); err != nil {
			rows.Close()
			return idx, err
		}
		shows = append(shows, s)
	}
	if err := rows.Err(); err != nil {
		return idx, err
	}
	next := make(map[string]showID, len(shows))
	for _, s := range shows {
		if err := ctx.Err(); err != nil {
			return idx, err
		}
		entry := cached[s.path]
		if entry.Modified != s.modified || entry.ID == "" || s.modified == 0 {
			if !refresh {
				continue
			}
			_, id, _ := media.ReadNFOExternalIDs(s.path)
			entry = showID{s.modified, id}
		}
		if entry.ID != "" {
			idx.shows[entry.ID] = s.match
			next[s.path] = entry
		}
	}
	if refresh {
		data, _ := json.Marshal(next)
		if string(data) != raw {
			if _, err := db.ExecContext(ctx, `INSERT INTO app_settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, showIndexKey, string(data)); err != nil && a.log != nil {
				a.log.Warn("could not persist Discover show IDs", "error", err)
			}
		}
	}
	return idx, nil
}

func (idx libraryIndex) match(mediaType string, tmdbID int, user interface{ CanAccessLibrary(string) bool }) *libraryMatch {
	key := strconv.Itoa(tmdbID)
	var m libraryMatch
	var ok bool
	if mediaType == "movie" {
		m, ok = idx.movies[key]
	} else {
		m, ok = idx.shows[key]
	}
	if !ok || (user != nil && !user.CanAccessLibrary(m.LibraryID)) {
		return nil
	}
	return &m
}

// --- people ---

type careerCredit struct {
	TMDbID        int           `json:"tmdbId"`
	MediaType     string        `json:"mediaType"`
	Title         string        `json:"title"`
	Year          int           `json:"year,omitempty"`
	Date          string        `json:"date,omitempty"`
	Character     string        `json:"character,omitempty"`
	PosterURL     string        `json:"posterUrl,omitempty"`
	Overview      string        `json:"overview,omitempty"`
	VoteCount     int           `json:"voteCount,omitempty"`
	Rating        float64       `json:"rating,omitempty"`
	Episodes      int           `json:"episodes,omitempty"`
	Library       *libraryMatch `json:"library,omitempty"`
	RequestStatus int           `json:"requestStatus,omitempty"`
	IMDbID        string        `json:"imdbId,omitempty"`
	IMDb          float64       `json:"imdb,omitempty"`
	IMDbVotes     int           `json:"imdbVotes,omitempty"`
	genres        []int
}

type personDiscovery struct {
	TMDbID       int            `json:"tmdbId"`
	Name         string         `json:"name"`
	Biography    string         `json:"biography,omitempty"`
	Birthday     string         `json:"birthday,omitempty"`
	Deathday     string         `json:"deathday,omitempty"`
	PlaceOfBirth string         `json:"placeOfBirth,omitempty"`
	IMDbID       string         `json:"imdbId,omitempty"`
	ProfileURL   string         `json:"profileUrl,omitempty"`
	Department   string         `json:"department,omitempty"`
	AlsoKnownAs  []string       `json:"alsoKnownAs,omitempty"`
	Homepage     string         `json:"homepage,omitempty"`
	Source       string         `json:"source"`
	Career       []careerCredit `json:"career"`
	KnownFor     []careerCredit `json:"knownFor"`
	Upcoming     []careerCredit `json:"upcoming"`
}

// splitUpcoming moves credits dated after today out of the career list.
func splitUpcoming(career []careerCredit, today string) (released, upcoming []careerCredit) {
	released, upcoming = []careerCredit{}, []careerCredit{}
	for _, c := range career {
		if c.Date > today {
			upcoming = append(upcoming, c)
		} else {
			released = append(released, c)
		}
	}
	// Soonest first.
	for i, j := 0, len(upcoming)-1; i < j; i, j = i+1, j-1 {
		upcoming[i], upcoming[j] = upcoming[j], upcoming[i]
	}
	return released, upcoming
}

var timestampTitle = regexp.MustCompile(`^\d{1,2}:\d{2}(:\d{2})?([.,]\d+)?$`)

var selfCredit = regexp.MustCompile(`(?i)^\s*(self|himself|herself|themselves|narrator \(voice\)|host)\b`)

// cleanCareer drops talk shows, news and appearances as themselves, removes
// duplicates and orders by release date, newest first.
func cleanCareer(credits []careerCredit) (career, knownFor []careerCredit) {
	seen := map[string]bool{}
	for _, c := range credits {
		key := c.MediaType + ":" + strconv.Itoa(c.TMDbID)
		if c.TMDbID == 0 || c.Title == "" || seen[key] || selfCredit.MatchString(c.Character) {
			continue
		}
		skip := false
		for _, g := range c.genres {
			if g == 10767 || g == 10763 { // talk, news
				skip = true
			}
		}
		if skip {
			continue
		}
		seen[key] = true
		if len(c.Date) >= 4 {
			c.Year, _ = strconv.Atoi(c.Date[:4])
		}
		career = append(career, c)
	}
	sort.SliceStable(career, func(i, j int) bool {
		if (career[i].Date == "") != (career[j].Date == "") {
			return career[j].Date == ""
		}
		return career[i].Date > career[j].Date
	})
	knownFor = append([]careerCredit(nil), career...)
	sort.SliceStable(knownFor, func(i, j int) bool { return knownFor[i].VoteCount > knownFor[j].VoteCount })
	if len(knownFor) > 12 {
		knownFor = knownFor[:12]
	}
	if len(career) > 80 {
		career = career[:80]
	}
	return career, knownFor
}

func (a *App) discoverPerson(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	tmdbID, _ := strconv.Atoi(r.URL.Query().Get("tmdbId"))
	if name == "" && tmdbID == 0 {
		http.Error(w, "name or tmdbId required", http.StatusBadRequest)
		return
	}
	cacheKey := "person:" + strings.ToLower(name) + ":" + strconv.Itoa(tmdbID)
	var p personDiscovery
	if v, ok := discoverCache.get(cacheKey); ok {
		p = v.(personDiscovery)
	} else {
		var err error
		if a.seerrConfigured() {
			p, err = a.personFromSeerr(r.Context(), name, tmdbID)
		}
		if (!a.seerrConfigured() || err != nil) && a.tmdbConfigured() {
			p, err = a.personFromTMDb(r.Context(), name, tmdbID)
		}
		if !a.seerrConfigured() && !a.tmdbConfigured() {
			err = errors.New("configure TMDb or Seerr to look up people")
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		discoverCache.put(cacheKey, p, 12*time.Hour)
	}
	idx := a.libraryIndex(r.Context())
	out := p
	out.Career = append([]careerCredit(nil), p.Career...)
	out.KnownFor = append([]careerCredit(nil), p.KnownFor...)
	out.Career, out.Upcoming = splitUpcoming(out.Career, time.Now().Format("2006-01-02"))
	for _, list := range [][]careerCredit{out.Career, out.KnownFor, out.Upcoming} {
		for i := range list {
			list[i].Library = idx.match(list[i].MediaType, list[i].TMDbID, user)
		}
	}
	a.attachIMDbRatings(r.Context(), out.Career, out.KnownFor, out.Upcoming)
	writeJSON(w, http.StatusOK, out)
}

func (a *App) personFromSeerr(ctx context.Context, name string, id int) (personDiscovery, error) {
	if id == 0 {
		var search struct {
			Results []struct {
				ID         int     `json:"id"`
				MediaType  string  `json:"mediaType"`
				Name       string  `json:"name"`
				Popularity float64 `json:"popularity"`
				Department string  `json:"knownForDepartment"`
			} `json:"results"`
		}
		if err := a.seerrDo(ctx, http.MethodGet, "search", url.Values{"query": {name}, "page": {"1"}}, nil, &search); err != nil {
			return personDiscovery{}, err
		}
		best := -1.0
		for _, r := range search.Results {
			if r.MediaType != "person" {
				continue
			}
			score := r.Popularity
			if strings.EqualFold(strings.TrimSpace(r.Name), name) {
				score += 1000
			}
			if r.Department == "Acting" {
				score += 100
			}
			if score > best {
				best, id = score, r.ID
			}
		}
		if id == 0 {
			return personDiscovery{}, errors.New("person not found")
		}
	}
	var detail struct {
		ID           int      `json:"id"`
		Name         string   `json:"name"`
		Biography    string   `json:"biography"`
		Birthday     string   `json:"birthday"`
		Deathday     string   `json:"deathday"`
		PlaceOfBirth string   `json:"placeOfBirth"`
		IMDbID       string   `json:"imdbId"`
		ProfilePath  string   `json:"profilePath"`
		Department   string   `json:"knownForDepartment"`
		AlsoKnownAs  []string `json:"alsoKnownAs"`
		Homepage     string   `json:"homepage"`
	}
	if err := a.seerrDo(ctx, http.MethodGet, "person/"+strconv.Itoa(id), nil, nil, &detail); err != nil {
		return personDiscovery{}, err
	}
	var credits struct {
		Cast []struct {
			ID           int     `json:"id"`
			MediaType    string  `json:"mediaType"`
			Title        string  `json:"title"`
			Name         string  `json:"name"`
			ReleaseDate  string  `json:"releaseDate"`
			FirstAirDate string  `json:"firstAirDate"`
			Character    string  `json:"character"`
			PosterPath   string  `json:"posterPath"`
			Overview     string  `json:"overview"`
			VoteCount    int     `json:"voteCount"`
			VoteAverage  float64 `json:"voteAverage"`
			EpisodeCount int     `json:"episodeCount"`
			GenreIDs     []int   `json:"genreIds"`
			MediaInfo    *struct {
				Status int `json:"status"`
			} `json:"mediaInfo"`
		} `json:"cast"`
	}
	if err := a.seerrDo(ctx, http.MethodGet, "person/"+strconv.Itoa(id)+"/combined_credits", nil, nil, &credits); err != nil {
		return personDiscovery{}, err
	}
	var list []careerCredit
	for _, c := range credits.Cast {
		cr := careerCredit{
			TMDbID: c.ID, MediaType: c.MediaType, Title: firstNonEmpty(c.Title, c.Name),
			Date: firstNonEmpty(c.ReleaseDate, c.FirstAirDate), Character: c.Character,
			PosterURL: tmdbImage(c.PosterPath, "w342"), Overview: c.Overview, VoteCount: c.VoteCount,
			Rating: c.VoteAverage, Episodes: c.EpisodeCount, genres: c.GenreIDs,
		}
		if c.MediaInfo != nil {
			cr.RequestStatus = c.MediaInfo.Status
		}
		list = append(list, cr)
	}
	p := personDiscovery{
		TMDbID: detail.ID, Name: detail.Name, Biography: detail.Biography, Birthday: detail.Birthday,
		Deathday: detail.Deathday, PlaceOfBirth: detail.PlaceOfBirth, IMDbID: detail.IMDbID,
		ProfileURL: tmdbImage(detail.ProfilePath, "h632"), Department: detail.Department, Source: "seerr",
		AlsoKnownAs: detail.AlsoKnownAs, Homepage: detail.Homepage,
	}
	p.Career, p.KnownFor = cleanCareer(list)
	return p, nil
}

func (a *App) personFromTMDb(ctx context.Context, name string, id int) (personDiscovery, error) {
	if id == 0 {
		info, ok := a.fetchActorInfoFromTMDb(ctx, name)
		if !ok {
			return personDiscovery{}, errors.New("person not found")
		}
		id, _ = strconv.Atoi(info.TMDbID)
	}
	var detail struct {
		ID           int      `json:"id"`
		Name         string   `json:"name"`
		Biography    string   `json:"biography"`
		Birthday     string   `json:"birthday"`
		Deathday     string   `json:"deathday"`
		PlaceOfBirth string   `json:"place_of_birth"`
		IMDbID       string   `json:"imdb_id"`
		ProfilePath  string   `json:"profile_path"`
		Department   string   `json:"known_for_department"`
		AlsoKnownAs  []string `json:"also_known_as"`
		Homepage     string   `json:"homepage"`
		Credits      struct {
			Cast []struct {
				ID           int     `json:"id"`
				MediaType    string  `json:"media_type"`
				Title        string  `json:"title"`
				Name         string  `json:"name"`
				ReleaseDate  string  `json:"release_date"`
				FirstAirDate string  `json:"first_air_date"`
				Character    string  `json:"character"`
				PosterPath   string  `json:"poster_path"`
				Overview     string  `json:"overview"`
				VoteCount    int     `json:"vote_count"`
				VoteAverage  float64 `json:"vote_average"`
				EpisodeCount int     `json:"episode_count"`
				GenreIDs     []int   `json:"genre_ids"`
			} `json:"cast"`
		} `json:"combined_credits"`
	}
	if err := a.tmdbGet(ctx, "/3/person/"+strconv.Itoa(id), url.Values{"append_to_response": {"combined_credits"}}, &detail); err != nil {
		return personDiscovery{}, err
	}
	var list []careerCredit
	for _, c := range detail.Credits.Cast {
		list = append(list, careerCredit{
			TMDbID: c.ID, MediaType: c.MediaType, Title: firstNonEmpty(c.Title, c.Name),
			Date: firstNonEmpty(c.ReleaseDate, c.FirstAirDate), Character: c.Character,
			PosterURL: tmdbImage(c.PosterPath, "w342"), Overview: c.Overview, VoteCount: c.VoteCount,
			Rating: c.VoteAverage, Episodes: c.EpisodeCount, genres: c.GenreIDs,
		})
	}
	p := personDiscovery{
		TMDbID: detail.ID, Name: detail.Name, Biography: detail.Biography, Birthday: detail.Birthday,
		Deathday: detail.Deathday, PlaceOfBirth: detail.PlaceOfBirth, IMDbID: detail.IMDbID,
		ProfileURL: tmdbImage(detail.ProfilePath, "h632"), Department: detail.Department, Source: "tmdb",
		AlsoKnownAs: detail.AlsoKnownAs, Homepage: detail.Homepage,
	}
	p.Career, p.KnownFor = cleanCareer(list)
	return p, nil
}

// --- ratings ---

type ratingsView struct {
	IMDb             float64 `json:"imdb,omitempty"`
	IMDbVotes        int     `json:"imdbVotes,omitempty"`
	TMDb             float64 `json:"tmdb,omitempty"`
	RTCritics        int     `json:"rtCritics,omitempty"`
	RTCriticsRating  string  `json:"rtCriticsRating,omitempty"`
	RTAudience       int     `json:"rtAudience,omitempty"`
	RTAudienceRating string  `json:"rtAudienceRating,omitempty"`
	Metacritic       int     `json:"metacritic,omitempty"`
}

type seerrRT struct {
	CriticsRating  string `json:"criticsRating"`
	CriticsScore   int    `json:"criticsScore"`
	AudienceRating string `json:"audienceRating"`
	AudienceScore  int    `json:"audienceScore"`
}

func (v *ratingsView) applyRT(rt *seerrRT) {
	if rt == nil {
		return
	}
	if rt.CriticsScore > 0 {
		v.RTCritics, v.RTCriticsRating = rt.CriticsScore, rt.CriticsRating
	}
	if rt.AudienceScore > 0 {
		v.RTAudience, v.RTAudienceRating = rt.AudienceScore, rt.AudienceRating
	}
}

func (a *App) discoverRatings(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if idText := q.Get("itemId"); idText != "" {
		r.SetPathValue("id", idText)
		item, ok := a.lookupItem(w, r)
		if !ok {
			return
		}
		writeJSON(w, http.StatusOK, a.itemRatingsView(r.Context(), item))
		return
	}
	libraryID, show := q.Get("libraryId"), q.Get("showTitle")
	if _, ok := a.checkLibraryAccess(w, r, libraryID); !ok {
		return
	}
	if libraryID == "" || show == "" {
		http.Error(w, "itemId or libraryId and showTitle required", http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, a.showRatingsView(r.Context(), libraryID, show))
}

func (a *App) itemRatingsView(ctx context.Context, item media.Item) ratingsView {
	key := "ratings:item:" + strconv.FormatInt(item.ID, 10)
	if v, ok := discoverCache.get(key); ok {
		return v.(ratingsView)
	}
	var out ratingsView
	if base, err := a.ratingsForItem(ctx, item); err == nil {
		out.IMDb, out.TMDb, out.RTCritics, out.Metacritic = base.IMDbRating, base.TMDbRating, base.RottenTomatoesRating, base.MetacriticRating
	}
	if item.Kind == "movie" && item.TMDbID != "" && a.seerrConfigured() {
		var combined struct {
			RT   *seerrRT `json:"rt"`
			IMDb *struct {
				CriticsScore      float64 `json:"criticsScore"`
				CriticsScoreCount int     `json:"criticsScoreCount"`
			} `json:"imdb"`
		}
		if a.seerrDo(ctx, http.MethodGet, "movie/"+item.TMDbID+"/ratingscombined", nil, nil, &combined) == nil {
			out.applyRT(combined.RT)
			if combined.IMDb != nil && combined.IMDb.CriticsScore > 0 {
				out.IMDb, out.IMDbVotes = combined.IMDb.CriticsScore, combined.IMDb.CriticsScoreCount
			}
		}
		if out.TMDb == 0 {
			var movie struct {
				VoteAverage float64 `json:"voteAverage"`
			}
			if a.seerrDo(ctx, http.MethodGet, "movie/"+item.TMDbID, nil, nil, &movie) == nil {
				out.TMDb = movie.VoteAverage
			}
		}
	}
	// IMDb's own weekly dataset is the most current rating and vote count.
	imdbID := strings.TrimSpace(item.IMDbID)
	if imdbID == "" && item.Kind == "movie" {
		if n, err := strconv.Atoi(item.TMDbID); err == nil && n > 0 {
			imdbID = a.imdbIDsFor(ctx, []careerCredit{{MediaType: "movie", TMDbID: n}}, 3*time.Second)["movie:"+item.TMDbID]
		}
	}
	a.applyIMDbDataset(ctx, imdbID, &out)
	discoverCache.put(key, out, 6*time.Hour)
	return out
}

func (a *App) showRatingsView(ctx context.Context, libraryID, show string) ratingsView {
	key := "ratings:show:" + libraryID + ":" + show
	if v, ok := discoverCache.get(key); ok {
		return v.(ratingsView)
	}
	var out ratingsView
	var nfo string
	_ = a.store.DB().QueryRowContext(ctx, `SELECT COALESCE(nfo_path, '') FROM media_shows WHERE library_id = ? AND show_title = ?`, libraryID, show).Scan(&nfo)
	imdbID, tmdbID := "", ""
	if nfo != "" {
		imdbID, tmdbID, _ = media.ReadNFOExternalIDs(nfo)
		src := media.ReadNFOSourceRatings(nfo)
		out.IMDb, out.TMDb, out.RTCritics, out.Metacritic = src.IMDb, src.TMDb, src.RottenTomatoes, src.Metacritic
	}
	if imdbID == "" && tmdbID != "" {
		imdbID = a.showIMDbID(ctx, tmdbID)
	}
	if imdbID != "" && strings.TrimSpace(a.config().OMDbAPIKey) != "" {
		var omdb externalRatings
		a.fillRatingsFromOMDb(ctx, imdbID, &omdb)
		if omdb.IMDbRating > 0 {
			out.IMDb = omdb.IMDbRating
		}
		if omdb.RottenTomatoesRating > 0 && out.RTCritics == 0 {
			out.RTCritics = omdb.RottenTomatoesRating
		}
		if omdb.MetacriticRating > 0 {
			out.Metacritic = omdb.MetacriticRating
		}
	}
	if tmdbID != "" && a.seerrConfigured() {
		var tv struct {
			VoteAverage float64 `json:"voteAverage"`
		}
		if a.seerrDo(ctx, http.MethodGet, "tv/"+tmdbID, nil, nil, &tv) == nil && tv.VoteAverage > 0 {
			out.TMDb = tv.VoteAverage
		}
		var rt seerrRT
		if a.seerrDo(ctx, http.MethodGet, "tv/"+tmdbID+"/ratings", nil, nil, &rt) == nil {
			out.applyRT(&rt)
		}
	}
	a.applyIMDbDataset(ctx, imdbID, &out)
	discoverCache.put(key, out, 6*time.Hour)
	return out
}

// --- Seerr search and requests ---

type seerrResult struct {
	TMDbID     int           `json:"tmdbId"`
	MediaType  string        `json:"mediaType"`
	Title      string        `json:"title"`
	Year       int           `json:"year,omitempty"`
	PosterURL  string        `json:"posterUrl,omitempty"`
	Overview   string        `json:"overview,omitempty"`
	Rating     float64       `json:"rating,omitempty"`
	Status     int           `json:"status,omitempty"`
	Department string        `json:"department,omitempty"`
	Library    *libraryMatch `json:"library,omitempty"`
}

func (a *App) seerrSearch(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" || !a.seerrConfigured() {
		writeJSON(w, http.StatusOK, map[string]any{"results": []seerrResult{}, "configured": a.seerrConfigured()})
		return
	}
	var resp struct {
		Results []struct {
			ID           int     `json:"id"`
			MediaType    string  `json:"mediaType"`
			Title        string  `json:"title"`
			Name         string  `json:"name"`
			ReleaseDate  string  `json:"releaseDate"`
			FirstAirDate string  `json:"firstAirDate"`
			PosterPath   string  `json:"posterPath"`
			ProfilePath  string  `json:"profilePath"`
			Overview     string  `json:"overview"`
			VoteAverage  float64 `json:"voteAverage"`
			Department   string  `json:"knownForDepartment"`
			MediaInfo    *struct {
				Status int `json:"status"`
			} `json:"mediaInfo"`
		} `json:"results"`
	}
	if err := a.seerrDo(r.Context(), http.MethodGet, "search", url.Values{"query": {query}, "page": {"1"}}, nil, &resp); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	idx := a.libraryIndex(r.Context())
	out := []seerrResult{}
	for _, it := range resp.Results {
		res := seerrResult{TMDbID: it.ID, MediaType: it.MediaType, Title: firstNonEmpty(it.Title, it.Name),
			Overview: it.Overview, Rating: it.VoteAverage, Department: it.Department}
		if date := firstNonEmpty(it.ReleaseDate, it.FirstAirDate); len(date) >= 4 {
			res.Year, _ = strconv.Atoi(date[:4])
		}
		if it.MediaType == "person" {
			res.PosterURL = tmdbImage(it.ProfilePath, "w185")
		} else {
			res.PosterURL = tmdbImage(it.PosterPath, "w342")
			res.Library = idx.match(it.MediaType, it.ID, user)
		}
		if it.MediaInfo != nil {
			res.Status = it.MediaInfo.Status
		}
		out = append(out, res)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out, "configured": true})
}

func (a *App) seerrRequest(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireUser(w, r); !ok {
		return
	}
	var req struct {
		MediaType string `json:"mediaType"`
		TMDbID    int    `json:"tmdbId"`
		Seasons   []int  `json:"seasons"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil ||
		(req.MediaType != "movie" && req.MediaType != "tv") || req.TMDbID <= 0 {
		http.Error(w, "mediaType movie|tv and tmdbId required", http.StatusBadRequest)
		return
	}
	body := map[string]any{"mediaType": req.MediaType, "mediaId": req.TMDbID}
	if req.MediaType == "tv" {
		// Specific seasons when chosen on the TV; otherwise every season.
		var seasons []int
		for _, n := range req.Seasons {
			if n > 0 && n < 200 {
				seasons = append(seasons, n)
			}
		}
		if len(seasons) > 0 {
			body["seasons"] = seasons
		} else {
			body["seasons"] = "all"
		}
	}
	var created struct {
		ID     int `json:"id"`
		Status int `json:"status"`
		Media  struct {
			Status int `json:"status"`
		} `json:"media"`
	}
	if err := a.seerrDo(r.Context(), http.MethodPost, "request", nil, body, &created); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	forgetSeerrLists()
	writeJSON(w, http.StatusOK, map[string]int{"requestId": created.ID, "status": created.Media.Status})
}

// --- per-library specs for filters ---

type titleSpecs struct {
	Resolution string   `json:"resolution,omitempty"`
	HDR        string   `json:"hdr,omitempty"`
	Audio      []string `json:"audio,omitempty"`
	Channels   int      `json:"channels,omitempty"`
}

func resolutionLabel(width, height int) string {
	switch {
	case width >= 3200 || height >= 1800:
		return "4K"
	case width >= 1800 || height >= 1000:
		return "1080p"
	case width >= 1200 || height >= 700:
		return "720p"
	case width > 0 || height > 0:
		return "SD"
	}
	return ""
}

func hdrLabel(format string) string {
	switch strings.ToLower(format) {
	case "dolby_vision":
		return "Dolby Vision"
	case "hdr10":
		return "HDR10"
	case "hdr10plus", "hdr10+":
		return "HDR10+"
	case "hlg":
		return "HLG"
	}
	return ""
}

// audioLabels names an audio stream the way players do (Atmos, TrueHD, DTS-HD MA…).
func audioLabels(codec, profile, title string) []string {
	c, p, t := strings.ToLower(codec), strings.ToLower(profile), strings.ToLower(title)
	var out []string
	if strings.Contains(p, "atmos") || strings.Contains(t, "atmos") {
		out = append(out, "Atmos")
	}
	switch {
	case c == "truehd":
		out = append(out, "TrueHD")
	case c == "dts" && (strings.Contains(p, "ma") || strings.Contains(p, "x")):
		if strings.Contains(p, "x") || strings.Contains(t, "dts:x") {
			out = append(out, "DTS:X")
		} else {
			out = append(out, "DTS-HD MA")
		}
	case c == "dts":
		out = append(out, "DTS")
	case c == "eac3":
		out = append(out, "Dolby Digital+")
	case c == "ac3":
		out = append(out, "Dolby Digital")
	case c == "aac":
		out = append(out, "AAC")
	case c == "flac":
		out = append(out, "FLAC")
	case strings.HasPrefix(c, "pcm"):
		out = append(out, "PCM")
	case c == "opus":
		out = append(out, "Opus")
	case c == "mp3":
		out = append(out, "MP3")
	case c != "":
		out = append(out, strings.ToUpper(c))
	}
	return out
}

func mergeSpecs(dst *titleSpecs, src titleSpecs) {
	rank := map[string]int{"": 0, "SD": 1, "720p": 2, "1080p": 3, "4K": 4}
	if rank[src.Resolution] > rank[dst.Resolution] {
		dst.Resolution = src.Resolution
	}
	if dst.HDR == "" || src.HDR == "Dolby Vision" {
		if src.HDR != "" {
			dst.HDR = src.HDR
		}
	}
	for _, a := range src.Audio {
		found := false
		for _, b := range dst.Audio {
			found = found || a == b
		}
		if !found {
			dst.Audio = append(dst.Audio, a)
		}
	}
	if src.Channels > dst.Channels {
		dst.Channels = src.Channels
	}
}

func (a *App) librarySpecs(w http.ResponseWriter, r *http.Request) {
	libraryID := r.URL.Query().Get("libraryId")
	user, ok := a.checkLibraryAccess(w, r, libraryID)
	if !ok {
		return
	}
	if libraryID == "" {
		http.Error(w, "libraryId required", http.StatusBadRequest)
		return
	}
	a.writeCachedJSON(w, r, cacheKey(r, "library-specs", user.ID), 5*time.Minute, func() (any, error) {
		rows, err := a.store.DB().QueryContext(r.Context(), `
SELECT m.id, m.kind, COALESCE(m.show_title, ''), COALESCE(m.width, 0), COALESCE(m.height, 0),
	COALESCE((SELECT s.hdr_format FROM media_streams s WHERE s.item_id = m.id AND s.type = 'video' ORDER BY s.stream_index LIMIT 1), ''),
	COALESCE(m.audio_codec, ''),
	COALESCE((SELECT group_concat(COALESCE(s.codec, '') || '|' || COALESCE(s.profile, '') || '|' || COALESCE(s.title, ''), ';;') FROM media_streams s WHERE s.item_id = m.id AND s.type = 'audio'), ''),
	COALESCE((SELECT MAX(s.channels) FROM media_streams s WHERE s.item_id = m.id AND s.type = 'audio'), 0)
FROM media_items m WHERE m.library_id = ?`, libraryID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := map[string]titleSpecs{}
		shows := map[string]titleSpecs{}
		for rows.Next() {
			var (
				id                                int64
				kind, show, hdr, codec, audioList string
				width, height, channels           int
			)
			if err := rows.Scan(&id, &kind, &show, &width, &height, &hdr, &codec, &audioList, &channels); err != nil {
				return nil, err
			}
			spec := titleSpecs{Resolution: resolutionLabel(width, height), HDR: hdrLabel(hdr), Channels: channels}
			if audioList == "" {
				spec.Audio = audioLabels(codec, "", "")
			}
			for _, stream := range strings.Split(audioList, ";;") {
				if parts := strings.SplitN(stream, "|", 3); len(parts) == 3 {
					mergeSpecs(&spec, titleSpecs{Audio: audioLabels(parts[0], parts[1], parts[2])})
				}
			}
			if kind == "episode" && show != "" {
				cur := shows[show]
				mergeSpecs(&cur, spec)
				shows[show] = cur
			} else {
				items[strconv.FormatInt(id, 10)] = spec
			}
		}
		return map[string]any{"items": items, "shows": shows}, rows.Err()
	})
}

// --- per-item media info and chapters ---

type mediaInfoView struct {
	Container string             `json:"container,omitempty"`
	SizeBytes int64              `json:"sizeBytes,omitempty"`
	BitRate   int64              `json:"bitRate,omitempty"`
	Duration  float64            `json:"duration,omitempty"`
	Video     *mediaInfoVideo    `json:"video,omitempty"`
	Audio     []mediaInfoAudio   `json:"audio"`
	Subtitles []mediaInfoText    `json:"subtitles"`
	Chapters  []mediaInfoChapter `json:"chapters"`
	Tags      []string           `json:"tags"`
}

type mediaInfoVideo struct {
	Codec      string  `json:"codec"`
	Profile    string  `json:"profile,omitempty"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	FPS        float64 `json:"fps,omitempty"`
	BitRate    int64   `json:"bitRate,omitempty"`
	HDR        string  `json:"hdr,omitempty"`
	Resolution string  `json:"resolution,omitempty"`
	BitDepth   int     `json:"bitDepth,omitempty"`
}

type mediaInfoAudio struct {
	Index      int      `json:"index"`
	Codec      string   `json:"codec"`
	Labels     []string `json:"labels"`
	Channels   int      `json:"channels,omitempty"`
	Layout     string   `json:"layout,omitempty"`
	SampleRate int      `json:"sampleRate,omitempty"`
	BitRate    int64    `json:"bitRate,omitempty"`
	Language   string   `json:"language,omitempty"`
	Title      string   `json:"title,omitempty"`
	Default    bool     `json:"default,omitempty"`
}

type mediaInfoText struct {
	Index    int    `json:"index"`
	Codec    string `json:"codec"`
	Language string `json:"language,omitempty"`
	Title    string `json:"title,omitempty"`
	Forced   bool   `json:"forced,omitempty"`
}

type mediaInfoChapter struct {
	StartMS int64  `json:"startMs"`
	EndMS   int64  `json:"endMs"`
	Title   string `json:"title,omitempty"`
}

func channelLabel(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "Mono"
	case 2:
		return "Stereo"
	case 6:
		return "5.1"
	case 8:
		return "7.1"
	}
	return strconv.Itoa(n) + "ch"
}

func parseRate(v string) float64 {
	num, den, ok := strings.Cut(v, "/")
	n, _ := strconv.ParseFloat(num, 64)
	if !ok {
		return n
	}
	d, _ := strconv.ParseFloat(den, 64)
	if d == 0 {
		return 0
	}
	return n / d
}

func (a *App) itemMediaInfo(w http.ResponseWriter, r *http.Request) {
	item, ok := a.lookupItem(w, r)
	if !ok {
		return
	}
	key := fmt.Sprintf("mediainfo:%d:%d:%d", item.ID, item.SizeBytes, item.MTimeUnix)
	if v, ok := discoverCache.get(key); ok {
		writeJSON(w, http.StatusOK, v)
		return
	}
	path := media.ResolveExistingPath(item.Path)
	if path == "" {
		http.Error(w, "video file not found", http.StatusNotFound)
		return
	}
	ffprobe := a.config().FFprobePath
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, ffprobe, "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", "-show_chapters", path).Output()
	if err != nil {
		http.Error(w, "probe failed", http.StatusBadGateway)
		return
	}
	info, err := parseMediaInfo(raw)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	discoverCache.put(key, info, 24*time.Hour)
	writeJSON(w, http.StatusOK, info)
}

func parseMediaInfo(raw []byte) (mediaInfoView, error) {
	var probe struct {
		Format struct {
			FormatName string `json:"format_name"`
			Size       string `json:"size"`
			BitRate    string `json:"bit_rate"`
			Duration   string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Index         int               `json:"index"`
			CodecType     string            `json:"codec_type"`
			CodecName     string            `json:"codec_name"`
			Profile       string            `json:"profile"`
			Width         int               `json:"width"`
			Height        int               `json:"height"`
			AvgFrameRate  string            `json:"avg_frame_rate"`
			RFrameRate    string            `json:"r_frame_rate"`
			BitRate       string            `json:"bit_rate"`
			Channels      int               `json:"channels"`
			ChannelLayout string            `json:"channel_layout"`
			SampleRate    string            `json:"sample_rate"`
			ColorTransfer string            `json:"color_transfer"`
			BitsPerRaw    string            `json:"bits_per_raw_sample"`
			PixFmt        string            `json:"pix_fmt"`
			SideData      []map[string]any  `json:"side_data_list"`
			Tags          map[string]string `json:"tags"`
			Disposition   map[string]int    `json:"disposition"`
		} `json:"streams"`
		Chapters []struct {
			StartTime string            `json:"start_time"`
			EndTime   string            `json:"end_time"`
			Tags      map[string]string `json:"tags"`
		} `json:"chapters"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return mediaInfoView{}, err
	}
	out := mediaInfoView{Audio: []mediaInfoAudio{}, Subtitles: []mediaInfoText{}, Chapters: []mediaInfoChapter{}, Tags: []string{}}
	out.Container = strings.Split(probe.Format.FormatName, ",")[0]
	out.SizeBytes, _ = strconv.ParseInt(probe.Format.Size, 10, 64)
	out.BitRate, _ = strconv.ParseInt(probe.Format.BitRate, 10, 64)
	out.Duration, _ = strconv.ParseFloat(probe.Format.Duration, 64)
	for _, s := range probe.Streams {
		tag := func(k string) string {
			for key, v := range s.Tags {
				if strings.EqualFold(key, k) {
					return v
				}
			}
			return ""
		}
		switch s.CodecType {
		case "video":
			if out.Video != nil || s.Disposition["attached_pic"] == 1 {
				continue
			}
			v := &mediaInfoVideo{Codec: s.CodecName, Profile: s.Profile, Width: s.Width, Height: s.Height,
				FPS: parseRate(s.AvgFrameRate), Resolution: resolutionLabel(s.Width, s.Height)}
			if v.FPS == 0 {
				v.FPS = parseRate(s.RFrameRate)
			}
			v.BitRate, _ = strconv.ParseInt(s.BitRate, 10, 64)
			v.BitDepth, _ = strconv.Atoi(s.BitsPerRaw)
			if v.BitDepth == 0 && strings.Contains(s.PixFmt, "10") {
				v.BitDepth = 10
			}
			sideData, _ := json.Marshal(s.SideData)
			low := strings.ToLower(string(sideData))
			switch {
			case strings.Contains(low, "dovi") || strings.Contains(low, "dolby vision"):
				v.HDR = "Dolby Vision"
			case strings.Contains(low, "hdr10+") || strings.Contains(low, "hdr dynamic metadata smpte2094-40"):
				v.HDR = "HDR10+"
			case s.ColorTransfer == "smpte2084":
				v.HDR = "HDR10"
			case s.ColorTransfer == "arib-std-b67":
				v.HDR = "HLG"
			}
			out.Video = v
		case "audio":
			au := mediaInfoAudio{Index: s.Index, Codec: s.CodecName, Channels: s.Channels, Layout: s.ChannelLayout,
				Language: tag("language"), Title: tag("title"), Default: s.Disposition["default"] == 1}
			au.SampleRate, _ = strconv.Atoi(s.SampleRate)
			au.BitRate, _ = strconv.ParseInt(s.BitRate, 10, 64)
			au.Labels = audioLabels(s.CodecName, s.Profile, au.Title)
			out.Audio = append(out.Audio, au)
		case "subtitle":
			out.Subtitles = append(out.Subtitles, mediaInfoText{Index: s.Index, Codec: s.CodecName,
				Language: tag("language"), Title: tag("title"), Forced: s.Disposition["forced"] == 1})
		}
	}
	for i, c := range probe.Chapters {
		start, _ := strconv.ParseFloat(c.StartTime, 64)
		end, _ := strconv.ParseFloat(c.EndTime, 64)
		title := strings.TrimSpace(c.Tags["title"])
		// Some rips name chapters by timestamp ("00:03:25.789") or "Chapter 01".
		if title == "" || timestampTitle.MatchString(title) {
			title = "Chapter " + strconv.Itoa(i+1)
		}
		out.Chapters = append(out.Chapters, mediaInfoChapter{StartMS: int64(start * 1000), EndMS: int64(end * 1000), Title: title})
	}
	// Badges for detail pages: resolution, HDR, codec, primary audio, channels.
	if v := out.Video; v != nil {
		for _, t := range []string{v.Resolution, v.HDR} {
			if t != "" {
				out.Tags = append(out.Tags, t)
			}
		}
		out.Tags = append(out.Tags, map[string]string{"hevc": "HEVC", "h264": "H.264", "av1": "AV1", "vp9": "VP9", "mpeg4": "MPEG-4", "mpeg2video": "MPEG-2"}[v.Codec])
	}
	if len(out.Audio) > 0 {
		primary := out.Audio[0]
		for _, au := range out.Audio {
			if au.Default {
				primary = au
				break
			}
		}
		out.Tags = append(out.Tags, primary.Labels...)
		out.Tags = append(out.Tags, channelLabel(primary.Channels))
	}
	if len(out.Subtitles) > 0 {
		out.Tags = append(out.Tags, "CC")
	}
	clean := out.Tags[:0]
	for _, t := range out.Tags {
		if t != "" {
			clean = append(clean, t)
		}
	}
	out.Tags = clean
	return out, nil
}

// Look up a trailer only when requested. No downloader or API credentials on the TV.
func (a *App) discoverTrailer(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("mediaType")
	id, err := strconv.Atoi(r.URL.Query().Get("tmdbId"))
	if err != nil || id <= 0 || (kind != "tv" && kind != "movie") {
		http.Error(w, "invalid title", http.StatusBadRequest)
		return
	}
	if !a.tmdbConfigured() {
		http.Error(w, "TMDb unavailable", http.StatusServiceUnavailable)
		return
	}
	a.writeCachedJSON(w, r, cacheKey(r, "discoverTrailer", user.ID), time.Hour, func() (any, error) {
		var videos struct {
			Results []trailerVideo `json:"results"`
		}
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		if err := a.tmdbGet(ctx, fmt.Sprintf("/3/%s/%d/videos", kind, id), url.Values{"language": {"en-US"}}, &videos); err != nil {
			return nil, errors.New("trailer lookup failed")
		}
		return map[string]string{"videoId": preferredTrailer(videos.Results)}, nil
	})
}

type trailerVideo struct {
	Site, Type, Key, Name string
	Official              bool
}

var youtubeVideoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

func preferredTrailer(videos []trailerVideo) string {
	best, score := "", -1
	for _, v := range videos {
		if v.Site != "YouTube" || !youtubeVideoID.MatchString(v.Key) || (v.Type != "Trailer" && v.Type != "Teaser") {
			continue
		}
		rank := 0
		if v.Type == "Trailer" {
			rank += 4
		}
		if v.Official {
			rank += 2
		}
		if strings.Contains(strings.ToLower(v.Name), "official trailer") {
			rank++
		}
		if rank > score {
			best, score = v.Key, rank
		}
	}
	return best
}
