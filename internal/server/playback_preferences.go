package server

import (
	"net/http"

	"popcorn/internal/media"
)

// Treat alternate encodes of one episode as a single position in the series.
func (a *App) continueSeries(w http.ResponseWriter, r *http.Request) {
	user, ok := a.requireUser(w, r)
	if !ok {
		return
	}
	lib, show := r.URL.Query().Get("libraryId"), r.URL.Query().Get("showTitle")
	if lib == "" || show == "" {
		http.Error(w, "libraryId and showTitle required", 400)
		return
	}
	if !user.CanAccessLibrary(lib) {
		http.Error(w, "forbidden", 403)
		return
	}
	rows, err := a.store.DB().QueryContext(r.Context(), `SELECT m.id,m.season_number,m.episode_number,
 COALESCE(p.position_ms,0),COALESCE(p.completed,0),COALESCE(p.updated_at,'')
 FROM media_items m LEFT JOIN playback_progress p ON p.item_id=m.id AND p.user_id=?
 WHERE m.library_id=? AND m.show_title=? AND m.kind='episode' AND m.season_number>0 AND m.episode_number>0
 ORDER BY m.season_number,m.episode_number,m.id`, user.ID, lib, show)
	if err != nil {
		http.Error(w, "episodes unavailable", 500)
		return
	}
	defer rows.Close()
	var list []episodeState
	for rows.Next() {
		var e episodeState
		if rows.Scan(&e.id, &e.season, &e.number, &e.position, &e.done, &e.date) != nil {
			http.Error(w, "invalid episode", 500)
			return
		}
		list = append(list, e)
	}
	if rows.Err() != nil {
		http.Error(w, "episodes unavailable", 500)
		return
	}
	id, active := continueEpisode(list)
	if id == 0 {
		writeJSON(w, 200, nil)
		return
	}
	item, err := a.store.GetItem(r.Context(), id)
	if err != nil {
		http.Error(w, "episode unavailable", 500)
		return
	}
	writeJSON(w, 200, map[string]any{"item": item, "active": active})
}

type episodeState struct {
	id, season, number, position int64
	done                         bool
	date                         string
}

func continueEpisode(list []episodeState) (int64, bool) {
	if len(list) == 0 {
		return 0, false
	}
	var partial episodeState
	var next, firstUnwatched int64
	started := false
	for i := 0; i < len(list); {
		e := list[i]
		j := i + 1
		for j < len(list) && list[j].season == e.season && list[j].number == e.number {
			if list[j].date > e.date {
				e = list[j]
			}
			j++
		}
		if e.done {
			started = true
			next = 0
		} else {
			if firstUnwatched == 0 {
				firstUnwatched = e.id
			}
			if next == 0 {
				next = e.id
			}
			if e.position > 0 && (partial.id == 0 || e.date > partial.date) {
				partial = e
			}
		}
		i = j
	}
	if partial.id != 0 {
		return partial.id, true
	}
	if next != 0 {
		return next, started
	}
	if firstUnwatched != 0 {
		return firstUnwatched, started
	}
	return list[0].id, false
}

func (a *App) itemVersions(w http.ResponseWriter, r *http.Request) {
	item, ok := a.lookupItem(w, r)
	if !ok {
		return
	}
	query := `SELECT id FROM media_items WHERE library_id=? AND kind=? AND id<>? AND `
	args := []any{item.LibraryID, item.Kind, item.ID}
	switch {
	case item.Kind == "episode" && item.ShowTitle != "" && item.EpisodeNumber > 0:
		query += `show_title=? AND season_number=? AND episode_number=?`
		args = append(args, item.ShowTitle, item.SeasonNumber, item.EpisodeNumber)
	case item.Kind == "movie":
		query += `((?<>'' AND imdb_id=?) OR (?<>'' AND tmdb_id=?) OR
 (title=? AND year=? AND ?>0 AND (?='' OR COALESCE(imdb_id,'') IN ('',?)) AND (?='' OR COALESCE(tmdb_id,'') IN ('',?))))`
		args = append(args, item.IMDbID, item.IMDbID, item.TMDbID, item.TMDbID, item.Title, item.Year, item.Year, item.IMDbID, item.IMDbID, item.TMDbID, item.TMDbID)
	default:
		writeJSON(w, 200, []media.Item{})
		return
	}
	rows, err := a.store.DB().QueryContext(r.Context(), query+" ORDER BY id", args...)
	if err != nil {
		http.Error(w, "versions unavailable", 500)
		return
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) != nil {
			http.Error(w, "invalid version", 500)
			return
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil {
		http.Error(w, "versions unavailable", 500)
		return
	}
	versions := []media.Item{}
	for _, id := range ids {
		if v, err := a.store.GetItem(r.Context(), id); err == nil {
			versions = append(versions, v)
		}
	}
	writeJSON(w, 200, versions)
}
