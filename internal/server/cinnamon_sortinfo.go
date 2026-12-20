package server

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"time"

	"popcorn/internal/media"
)

// GET /api/cinnamon/sortinfo?libraryId= gives the Cinnamon TV client what it
// needs to sort a whole library locally: when each title was added, when its
// newest episode arrived, when the signed-in user last played it, runtime, and
// critics', personal and community ratings. Movies are keyed by item id, series
// by show title. Ratings only come from local data (the external ratings cache,
// NFO files and already-fetched Discover ratings); nothing is fetched here.

type cinnamonSortInfo struct {
	Added        int64   `json:"added,omitempty"`        // unix seconds, first file
	EpisodeAdded int64   `json:"episodeAdded,omitempty"` // unix seconds, newest file
	Played       int64   `json:"played,omitempty"`       // unix seconds, last playback
	RuntimeMs    int64   `json:"runtimeMs,omitempty"`    // movie length, or all episodes
	Critics      int     `json:"critics,omitempty"`      // 0–100: Rotten Tomatoes, else Metacritic
	Personal     int     `json:"personal,omitempty"`     // the user's own rating
	Community    float64 `json:"community,omitempty"`    // 0–10
}

type cinnamonSortResponse struct {
	Items map[string]*cinnamonSortInfo `json:"items"`
	Shows map[string]*cinnamonSortInfo `json:"shows"`
}

// Show critics' scores come from NFO files on the media share, so they are kept for a while.
var cinnamonShowCritics = struct {
	sync.Mutex
	byLibrary map[string]cinnamonCriticsEntry
}{byLibrary: map[string]cinnamonCriticsEntry{}}

type cinnamonCriticsEntry struct {
	at     time.Time
	scores map[string]int
}

func (a *App) cinnamonSortInfo(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	libraryID := r.URL.Query().Get("libraryId")
	if libraryID == "" {
		http.Error(w, "libraryId required", http.StatusBadRequest)
		return
	}
	if _, ok := a.checkLibraryAccess(w, r, libraryID); !ok {
		return
	}
	out, err := a.buildCinnamonSortInfo(r.Context(), libraryID, user.ID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (a *App) buildCinnamonSortInfo(ctx context.Context, libraryID string, userID int64) (cinnamonSortResponse, error) {
	out := cinnamonSortResponse{Items: map[string]*cinnamonSortInfo{}, Shows: map[string]*cinnamonSortInfo{}}
	db := a.store.DB()

	rows, err := db.QueryContext(ctx, `
SELECT mi.id, mi.mtime_unix, COALESCE(mi.duration_ms, 0), COALESCE(mi.rating, 0),
	COALESCE(CAST(strftime('%s', pp.updated_at) AS INTEGER), 0),
	COALESCE(NULLIF(erc.rotten_tomatoes_rating, 0), erc.metacritic_rating, 0),
	COALESCE(ur.rating, 0)
FROM media_items mi
LEFT JOIN playback_progress pp ON pp.user_id = ? AND pp.item_id = mi.id
LEFT JOIN external_ratings_cache erc ON erc.item_id = mi.id
LEFT JOIN user_ratings ur ON ur.user_id = ? AND ur.item_id = mi.id AND ur.kind != 'show'
WHERE mi.library_id = ? AND mi.kind != 'episode'`, userID, userID, libraryID)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var id int64
		var v cinnamonSortInfo
		if err := rows.Scan(&id, &v.Added, &v.RuntimeMs, &v.Community, &v.Played, &v.Critics, &v.Personal); err != nil {
			rows.Close()
			return out, err
		}
		v.EpisodeAdded = v.Added
		out.Items[strconv.FormatInt(id, 10)] = &v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	rows, err = db.QueryContext(ctx, `
SELECT mi.show_title, MIN(mi.mtime_unix), MAX(mi.mtime_unix), COALESCE(SUM(mi.duration_ms), 0),
	COALESCE(MAX(ms.rating), MAX(mi.rating), 0),
	COALESCE(MAX(CAST(strftime('%s', pp.updated_at) AS INTEGER)), 0),
	COALESCE(MAX(ms.nfo_path), '')
FROM media_items mi
LEFT JOIN media_shows ms ON ms.library_id = mi.library_id AND ms.show_title = mi.show_title
LEFT JOIN playback_progress pp ON pp.user_id = ? AND pp.item_id = mi.id
WHERE mi.library_id = ? AND mi.kind = 'episode' AND COALESCE(mi.show_title, '') != ''
GROUP BY mi.show_title`, userID, libraryID)
	if err != nil {
		return out, err
	}
	nfos := map[string]string{}
	for rows.Next() {
		var show, nfo string
		var v cinnamonSortInfo
		if err := rows.Scan(&show, &v.Added, &v.EpisodeAdded, &v.RuntimeMs, &v.Community, &v.Played, &nfo); err != nil {
			rows.Close()
			return out, err
		}
		out.Shows[show] = &v
		nfos[show] = nfo
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}

	ratings, err := db.QueryContext(ctx, `SELECT show_title, rating FROM user_ratings WHERE user_id = ? AND kind = 'show' AND library_id = ?`, userID, libraryID)
	if err == nil {
		for ratings.Next() {
			var show string
			var rating int
			if ratings.Scan(&show, &rating) == nil && out.Shows[show] != nil {
				out.Shows[show].Personal = rating
			}
		}
		ratings.Close()
	}

	for show, score := range a.cinnamonShowCriticsFor(ctx, libraryID, nfos) {
		if v := out.Shows[show]; v != nil {
			v.Critics = score
		}
	}
	return out, nil
}

func (a *App) cinnamonShowCriticsFor(ctx context.Context, libraryID string, nfos map[string]string) map[string]int {
	cinnamonShowCritics.Lock()
	entry, ok := cinnamonShowCritics.byLibrary[libraryID]
	cinnamonShowCritics.Unlock()
	if ok && time.Since(entry.at) < time.Hour && len(entry.scores) > 0 {
		return entry.scores
	}
	scores := map[string]int{}
	for show, nfo := range nfos {
		// Each NFO is a read from the share; stop when the request goes away
		// and do not cache the partial result.
		if ctx.Err() != nil {
			return scores
		}
		score := 0
		if cached, ok := discoverCache.get("ratings:show:" + libraryID + ":" + show); ok {
			v := cached.(ratingsView)
			score = v.RTCritics
			if score == 0 {
				score = v.Metacritic
			}
		}
		if score == 0 && nfo != "" {
			src := media.ReadNFOSourceRatings(nfo)
			score = src.RottenTomatoes
			if score == 0 {
				score = src.Metacritic
			}
		}
		if score > 0 {
			scores[show] = score
		}
	}
	cinnamonShowCritics.Lock()
	cinnamonShowCritics.byLibrary[libraryID] = cinnamonCriticsEntry{at: time.Now(), scores: scores}
	cinnamonShowCritics.Unlock()
	return scores
}
