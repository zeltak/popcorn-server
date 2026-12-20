package server

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Discover rows and title details from Seerr for the Apple TV Discover screen.

type seerrListItem struct {
	ID           int     `json:"id"`
	MediaType    string  `json:"mediaType"`
	Title        string  `json:"title"`
	Name         string  `json:"name"`
	ReleaseDate  string  `json:"releaseDate"`
	FirstAirDate string  `json:"firstAirDate"`
	PosterPath   string  `json:"posterPath"`
	BackdropPath string  `json:"backdropPath"`
	Overview     string  `json:"overview"`
	VoteAverage  float64 `json:"voteAverage"`
	MediaInfo    *struct {
		Status int `json:"status"`
	} `json:"mediaInfo"`
}

type seerrDiscoverItem struct {
	seerrResult
	BackdropURL   string `json:"backdropUrl,omitempty"`
	Date          string `json:"date,omitempty"`
	AddedAt       string `json:"addedAt,omitempty"`
	RequestStatus int    `json:"requestStatus,omitempty"`
	RequestedBy   string `json:"requestedBy,omitempty"`
	Seasons       []int  `json:"seasons,omitempty"`
}

var seerrDiscoverSections = map[string]string{
	"trending":        "discover/trending",
	"upcoming-movies": "discover/movies/upcoming",
	"upcoming-tv":     "discover/tv/upcoming",
	"popular-movies":  "discover/movies",
	"popular-tv":      "discover/tv",
}

func (a *App) seerrDiscover(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	section := r.URL.Query().Get("section")
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	if !a.seerrConfigured() {
		writeJSON(w, http.StatusOK, map[string]any{"results": []seerrDiscoverItem{}, "configured": false})
		return
	}
	key := "seerr:discover:" + section + ":" + strconv.Itoa(page)
	var items []seerrDiscoverItem
	var total int
	if v, ok := discoverCache.get(key); ok {
		cached := v.(seerrDiscoverPage)
		items, total = cached.items, cached.totalPages
	} else {
		var err error
		switch section {
		case "recent":
			items, total, err = a.seerrRecent(r.Context(), page)
		case "requests":
			items, total, err = a.seerrRequests(r.Context(), page)
		default:
			path, known := seerrDiscoverSections[section]
			if !known {
				http.Error(w, "unknown section", http.StatusBadRequest)
				return
			}
			items, total, err = a.seerrList(r.Context(), path, page)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		ttl := 30 * time.Minute
		if section == "requests" || section == "recent" {
			ttl = 2 * time.Minute
		}
		if len(items) > 0 && r.Context().Err() == nil {
			discoverCache.put(key, seerrDiscoverPage{items: items, totalPages: total}, ttl)
		}
	}
	idx := a.libraryIndex(r.Context())
	out := make([]seerrDiscoverItem, len(items))
	for i, it := range items {
		out[i] = it
		out[i].Library = idx.match(it.MediaType, it.TMDbID, user)
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out, "page": page, "totalPages": total, "configured": true})
}

type seerrDiscoverPage struct {
	items      []seerrDiscoverItem
	totalPages int
}

func discoverItemFrom(it seerrListItem, fallbackType string) seerrDiscoverItem {
	mediaType := firstNonEmpty(it.MediaType, fallbackType)
	date := firstNonEmpty(it.ReleaseDate, it.FirstAirDate)
	out := seerrDiscoverItem{
		seerrResult: seerrResult{
			TMDbID: it.ID, MediaType: mediaType, Title: firstNonEmpty(it.Title, it.Name),
			PosterURL: tmdbImage(it.PosterPath, "w342"), Overview: it.Overview, Rating: it.VoteAverage,
		},
		BackdropURL: tmdbImage(it.BackdropPath, "w1280"),
		Date:        date,
	}
	if len(date) >= 4 {
		out.Year, _ = strconv.Atoi(date[:4])
	}
	if it.MediaInfo != nil {
		out.Status = it.MediaInfo.Status
	}
	return out
}

func (a *App) seerrList(ctx context.Context, path string, page int) ([]seerrDiscoverItem, int, error) {
	var resp struct {
		TotalPages int             `json:"totalPages"`
		Results    []seerrListItem `json:"results"`
	}
	if err := a.seerrDo(ctx, http.MethodGet, path, url.Values{"page": {strconv.Itoa(page)}}, nil, &resp); err != nil {
		return nil, 0, err
	}
	fallback := ""
	if strings.Contains(path, "/tv") {
		fallback = "tv"
	} else if strings.Contains(path, "/movies") {
		fallback = "movie"
	}
	out := make([]seerrDiscoverItem, 0, len(resp.Results))
	for _, it := range resp.Results {
		item := discoverItemFrom(it, fallback)
		if item.MediaType != "movie" && item.MediaType != "tv" {
			continue // people in trending
		}
		out = append(out, item)
	}
	return out, resp.TotalPages, nil
}

// seerrSummary is a title's card data, cached for a day: recently added media
// and requests only carry TMDb ids.
func (a *App) seerrSummary(ctx context.Context, mediaType string, tmdbID int) (seerrDiscoverItem, bool) {
	key := "seerr:summary:" + mediaType + ":" + strconv.Itoa(tmdbID)
	if v, ok := discoverCache.get(key); ok {
		return v.(seerrDiscoverItem), true
	}
	if (mediaType != "movie" && mediaType != "tv") || tmdbID <= 0 || ctx.Err() != nil {
		return seerrDiscoverItem{}, false
	}
	// Seerr detail pages aggregate many services. A full row of them can exceed
	// the TV's request timeout. Only the basic card fields are needed here.
	path := mediaType + "/" + strconv.Itoa(tmdbID)
	var it seerrListItem
	if a.tmdbConfigured() {
		var card struct {
			Title        string
			Name         string
			Overview     string
			ReleaseDate  string  `json:"release_date"`
			FirstAirDate string  `json:"first_air_date"`
			PosterPath   string  `json:"poster_path"`
			BackdropPath string  `json:"backdrop_path"`
			VoteAverage  float64 `json:"vote_average"`
		}
		lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := a.tmdbGet(lookup, "/3/"+path, nil, &card)
		cancel()
		if err == nil {
			it = seerrListItem{Title: card.Title, Name: card.Name, Overview: card.Overview,
				ReleaseDate: card.ReleaseDate, FirstAirDate: card.FirstAirDate,
				PosterPath: card.PosterPath, BackdropPath: card.BackdropPath, VoteAverage: card.VoteAverage}
		}
	}
	if it.Title == "" && it.Name == "" {
		lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := a.seerrDo(lookup, http.MethodGet, path, nil, nil, &it); err != nil {
			return seerrDiscoverItem{}, false
		}
	}
	it.ID = tmdbID
	item := discoverItemFrom(it, mediaType)
	item.MediaType = mediaType
	discoverCache.put(key, item, 24*time.Hour)
	return item, true
}

// summaries looks up many titles, eight at a time, keeping their order.
func (a *App) summaries(ctx context.Context, refs []seerrRef) []seerrDiscoverItem {
	out := make([]seerrDiscoverItem, len(refs))
	found := make([]bool, len(refs))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, ref := range refs {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, ref seerrRef) {
			defer wg.Done()
			defer func() { <-sem }()
			if item, ok := a.seerrSummary(ctx, ref.mediaType, ref.tmdbID); ok {
				out[i], found[i] = item, true
			}
		}(i, ref)
	}
	wg.Wait()
	kept := out[:0]
	for i := range out {
		if found[i] {
			kept = append(kept, out[i])
		}
	}
	return kept
}

type seerrRef struct {
	mediaType string
	tmdbID    int
}

const seerrPageSize = 20

func (a *App) seerrRecent(ctx context.Context, page int) ([]seerrDiscoverItem, int, error) {
	var resp struct {
		PageInfo struct {
			Pages int `json:"pages"`
		} `json:"pageInfo"`
		Results []struct {
			TMDbID       int    `json:"tmdbId"`
			MediaType    string `json:"mediaType"`
			Status       int    `json:"status"`
			MediaAddedAt string `json:"mediaAddedAt"`
		} `json:"results"`
	}
	q := url.Values{"filter": {"allavailable"}, "sort": {"mediaAdded"}, "take": {strconv.Itoa(seerrPageSize)},
		"skip": {strconv.Itoa((page - 1) * seerrPageSize)}}
	if err := a.seerrDo(ctx, http.MethodGet, "media", q, nil, &resp); err != nil {
		return nil, 0, err
	}
	refs := make([]seerrRef, 0, len(resp.Results))
	added := map[string]string{}
	statuses := map[string]int{}
	for _, m := range resp.Results {
		refs = append(refs, seerrRef{m.MediaType, m.TMDbID})
		key := m.MediaType + ":" + strconv.Itoa(m.TMDbID)
		added[key], statuses[key] = m.MediaAddedAt, m.Status
	}
	items := a.summaries(ctx, refs)
	for i := range items {
		key := items[i].MediaType + ":" + strconv.Itoa(items[i].TMDbID)
		items[i].AddedAt = added[key]
		if statuses[key] > 0 {
			items[i].Status = statuses[key]
		}
		if items[i].Status == 0 {
			items[i].Status = 5
		}
	}
	return items, resp.PageInfo.Pages, nil
}

func (a *App) seerrRequests(ctx context.Context, page int) ([]seerrDiscoverItem, int, error) {
	var resp struct {
		PageInfo struct {
			Pages int `json:"pages"`
		} `json:"pageInfo"`
		Results []struct {
			Status    int    `json:"status"`
			Type      string `json:"type"`
			CreatedAt string `json:"createdAt"`
			Media     struct {
				TMDbID int `json:"tmdbId"`
				Status int `json:"status"`
			} `json:"media"`
			Seasons []struct {
				SeasonNumber int `json:"seasonNumber"`
			} `json:"seasons"`
			RequestedBy struct {
				DisplayName string `json:"displayName"`
			} `json:"requestedBy"`
		} `json:"results"`
	}
	q := url.Values{"filter": {"all"}, "sort": {"added"}, "take": {strconv.Itoa(seerrPageSize)},
		"skip": {strconv.Itoa((page - 1) * seerrPageSize)}}
	if err := a.seerrDo(ctx, http.MethodGet, "request", q, nil, &resp); err != nil {
		return nil, 0, err
	}
	refs := make([]seerrRef, 0, len(resp.Results))
	for _, req := range resp.Results {
		refs = append(refs, seerrRef{req.Type, req.Media.TMDbID})
	}
	byKey := map[string]seerrDiscoverItem{}
	for _, item := range a.summaries(ctx, refs) {
		byKey[item.MediaType+":"+strconv.Itoa(item.TMDbID)] = item
	}
	out := make([]seerrDiscoverItem, 0, len(resp.Results))
	for _, req := range resp.Results {
		item, ok := byKey[req.Type+":"+strconv.Itoa(req.Media.TMDbID)]
		if !ok {
			continue
		}
		item.RequestStatus = req.Status
		item.Status = req.Media.Status
		item.RequestedBy = req.RequestedBy.DisplayName
		item.AddedAt = req.CreatedAt
		item.Seasons = nil
		for _, s := range req.Seasons {
			item.Seasons = append(item.Seasons, s.SeasonNumber)
		}
		out = append(out, item)
	}
	return out, resp.PageInfo.Pages, nil
}

// --- title details ---

type seerrSeason struct {
	Number   int    `json:"number"`
	Name     string `json:"name"`
	Episodes int    `json:"episodes"`
	AirDate  string `json:"airDate,omitempty"`
	Status   int    `json:"status,omitempty"`
}

type seerrTitleView struct {
	seerrDiscoverItem
	Tagline  string        `json:"tagline,omitempty"`
	Genres   []string      `json:"genres,omitempty"`
	Runtime  int           `json:"runtime,omitempty"`
	Network  string        `json:"network,omitempty"`
	State    string        `json:"state,omitempty"`
	Seasons  []seerrSeason `json:"seasons,omitempty"`
	Cast     []string      `json:"cast,omitempty"`
	Director string        `json:"director,omitempty"`
}

func (a *App) seerrTitle(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	mediaType := r.URL.Query().Get("mediaType")
	tmdbID, _ := strconv.Atoi(r.URL.Query().Get("tmdbId"))
	if (mediaType != "movie" && mediaType != "tv") || tmdbID <= 0 {
		http.Error(w, "mediaType movie|tv and tmdbId required", http.StatusBadRequest)
		return
	}
	if !a.seerrConfigured() {
		http.Error(w, "Seerr is not configured", http.StatusServiceUnavailable)
		return
	}
	var d struct {
		seerrListItem
		Tagline        string `json:"tagline"`
		Runtime        int    `json:"runtime"`
		EpisodeRunTime []int  `json:"episodeRunTime"`
		Status         string `json:"status"`
		Genres         []struct {
			Name string `json:"name"`
		} `json:"genres"`
		Networks []struct {
			Name string `json:"name"`
		} `json:"networks"`
		Seasons []struct {
			SeasonNumber int    `json:"seasonNumber"`
			Name         string `json:"name"`
			EpisodeCount int    `json:"episodeCount"`
			AirDate      string `json:"airDate"`
		} `json:"seasons"`
		Credits struct {
			Cast []struct {
				Name string `json:"name"`
			} `json:"cast"`
			Crew []struct {
				Name string `json:"name"`
				Job  string `json:"job"`
			} `json:"crew"`
		} `json:"credits"`
		MediaInfo *struct {
			Status  int `json:"status"`
			Seasons []struct {
				SeasonNumber int `json:"seasonNumber"`
				Status       int `json:"status"`
			} `json:"seasons"`
			Requests []struct {
				Status  int `json:"status"`
				Seasons []struct {
					SeasonNumber int `json:"seasonNumber"`
					Status       int `json:"status"`
				} `json:"seasons"`
			} `json:"requests"`
		} `json:"mediaInfo"`
	}
	path := "movie/"
	if mediaType == "tv" {
		path = "tv/"
	}
	if err := a.seerrDo(r.Context(), http.MethodGet, path+strconv.Itoa(tmdbID), nil, nil, &d); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	d.ID = tmdbID
	view := seerrTitleView{seerrDiscoverItem: discoverItemFrom(d.seerrListItem, mediaType), Tagline: d.Tagline, State: d.Status}
	view.MediaType = mediaType
	view.Runtime = d.Runtime
	if view.Runtime == 0 && len(d.EpisodeRunTime) > 0 {
		view.Runtime = d.EpisodeRunTime[0]
	}
	for _, g := range d.Genres {
		view.Genres = append(view.Genres, g.Name)
	}
	if len(d.Networks) > 0 {
		view.Network = d.Networks[0].Name
	}
	for i, c := range d.Credits.Cast {
		if i >= 6 {
			break
		}
		view.Cast = append(view.Cast, c.Name)
	}
	for _, c := range d.Credits.Crew {
		if c.Job == "Director" {
			view.Director = c.Name
			break
		}
	}
	seasonStatus := map[int]int{}
	if d.MediaInfo != nil {
		view.Status = d.MediaInfo.Status
		// Requested seasons first (pending/approved), then what the library has.
		for _, req := range d.MediaInfo.Requests {
			if req.Status == 3 { // declined
				continue
			}
			for _, s := range req.Seasons {
				seasonStatus[s.SeasonNumber] = max(seasonStatus[s.SeasonNumber], 2)
			}
		}
		for _, s := range d.MediaInfo.Seasons {
			seasonStatus[s.SeasonNumber] = max(seasonStatus[s.SeasonNumber], s.Status)
		}
	}
	for _, s := range d.Seasons {
		if s.SeasonNumber == 0 {
			continue // specials are not requestable in Seerr
		}
		view.Seasons = append(view.Seasons, seerrSeason{
			Number: s.SeasonNumber, Name: s.Name, Episodes: s.EpisodeCount, AirDate: s.AirDate,
			Status: seasonStatus[s.SeasonNumber],
		})
	}
	view.Library = a.libraryIndex(r.Context()).match(mediaType, tmdbID, user)
	writeJSON(w, http.StatusOK, view)
}

// forgetSeerrLists drops cached rows and summaries that a request changes.
func forgetSeerrLists() {
	discoverCache.mu.Lock()
	defer discoverCache.mu.Unlock()
	for k := range discoverCache.data {
		if strings.HasPrefix(k, "person:") || strings.HasPrefix(k, "seerr:discover:") {
			delete(discoverCache.data, k)
		}
	}
}

// seerrWarmWorker keeps the first page of Recently Added and Requests cached:
// both need a Seerr lookup per title, which takes half a minute when cold.
func (a *App) seerrWarmWorker() {
	time.Sleep(30 * time.Second)
	for {
		if a.seerrConfigured() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			if items, total, err := a.seerrRecent(ctx, 1); err == nil {
				discoverCache.put("seerr:discover:recent:1", seerrDiscoverPage{items: items, totalPages: total}, 12*time.Minute)
			}
			if items, total, err := a.seerrRequests(ctx, 1); err == nil {
				discoverCache.put("seerr:discover:requests:1", seerrDiscoverPage{items: items, totalPages: total}, 12*time.Minute)
			}
			cancel()
		}
		time.Sleep(10 * time.Minute)
	}
}
