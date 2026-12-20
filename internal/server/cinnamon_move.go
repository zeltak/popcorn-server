package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"popcorn/internal/config"
)

// Moving a movie or a whole show to another library of the same type, for the
// Cinnamon Apple TV client. The title's own folder (video, NFO, artwork,
// subtitles and anything else in it) is renamed into the destination library's
// root, then every database row that names the old library or path is rewritten
// in one transaction. Item IDs stay the same, so watch progress, ratings,
// watchlists, segments and streams follow the title.
//
// The rename happens first and the database follows within milliseconds. The
// file watcher waits several seconds before scanning, and the scanner removes
// rows by (library, path), so a scan of either library afterwards finds the
// rows already in place.

type cinnamonMoveRequest struct {
	cinnamonDeleteRequest
	Destination string `json:"destination"`
}

type cinnamonMoveLibrary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type cinnamonMovePreview struct {
	Title        string                `json:"title"`
	Kind         string                `json:"kind"`
	Folder       string                `json:"folder"`
	From         cinnamonMoveLibrary   `json:"from"`
	Destinations []cinnamonMoveLibrary `json:"destinations"`
}

var cinnamonMoveMu sync.Mutex

func (a *App) cinnamonMovePreview(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	q := r.URL.Query()
	req := cinnamonDeleteRequest{LibraryID: q.Get("libraryId"), ShowTitle: q.Get("showTitle")}
	if raw := q.Get("itemId"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			http.Error(w, "invalid itemId", http.StatusBadRequest)
			return
		}
		req.ItemID = id
	}
	target, status, err := a.resolveCinnamonDelete(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	src, ok := a.cinnamonLibrary(target.libraryID)
	if !ok {
		http.Error(w, "library not found", http.StatusNotFound)
		return
	}
	out := cinnamonMovePreview{
		Title: target.Title, Kind: target.Kind, Folder: target.Folder,
		From:         cinnamonMoveLibrary{ID: src.ID, Name: src.Name},
		Destinations: []cinnamonMoveLibrary{},
	}
	for _, l := range a.config().Libraries {
		if l.ID != src.ID && cinnamonKind(l) == target.Kind {
			out.Destinations = append(out.Destinations, cinnamonMoveLibrary{ID: l.ID, Name: l.Name})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}

func (a *App) cinnamonMove(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	var req cinnamonMoveRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cinnamonMoveMu.Lock()
	defer cinnamonMoveMu.Unlock()
	res, status, err := a.moveCinnamonTitle(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) cinnamonLibrary(id string) (config.Library, bool) {
	for _, l := range a.config().Libraries {
		if l.ID == id {
			return l, true
		}
	}
	return config.Library{}, false
}

// cinnamonKind maps a library type to the kind resolveCinnamonDelete reports.
func cinnamonKind(l config.Library) string {
	if l.Type == "tv" {
		return "tv"
	}
	return "movie"
}

func (a *App) moveCinnamonTitle(ctx context.Context, req cinnamonMoveRequest) (map[string]any, int, error) {
	target, status, err := a.resolveCinnamonDelete(ctx, req.cinnamonDeleteRequest)
	if err != nil {
		return nil, status, err
	}
	src, ok := a.cinnamonLibrary(target.libraryID)
	if !ok {
		return nil, http.StatusNotFound, fmt.Errorf("library not found")
	}
	dst, ok := a.cinnamonLibrary(strings.TrimSpace(req.Destination))
	if !ok {
		return nil, http.StatusBadRequest, fmt.Errorf("destination library not found")
	}
	if dst.ID == src.ID {
		return nil, http.StatusBadRequest, fmt.Errorf("%s is already in %s", target.Title, dst.Name)
	}
	if cinnamonKind(dst) != target.Kind {
		return nil, http.StatusBadRequest, fmt.Errorf("%s is not a %s library", dst.Name, map[string]string{"tv": "TV", "movie": "movie"}[target.Kind])
	}
	if target.Flat {
		return nil, http.StatusConflict, fmt.Errorf("%s sits directly in the library folder, not in its own folder; move it in Studio instead", target.Title)
	}
	oldDir := filepath.Clean(target.path)
	newDir := filepath.Join(filepath.Clean(dst.Path), filepath.Base(oldDir))
	if _, err := os.Lstat(newDir); err == nil {
		return nil, http.StatusConflict, fmt.Errorf("%s already has a folder named %q", dst.Name, filepath.Base(oldDir))
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, http.StatusInternalServerError, err
	}
	db := a.store.DB()
	if target.Kind == "tv" {
		var clash int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE library_id = ? AND kind = 'episode' AND show_title = ?`,
			dst.ID, target.Title).Scan(&clash); err != nil {
			return nil, http.StatusInternalServerError, err
		}
		if clash > 0 {
			return nil, http.StatusConflict, fmt.Errorf("%s already has a show called %s", dst.Name, target.Title)
		}
	}

	if pending, err := cinnamonPendingStudio(ctx, db, src.ID, oldDir); err != nil {
		return nil, http.StatusInternalServerError, err
	} else if pending {
		return nil, http.StatusConflict, fmt.Errorf("%s has Studio metadata edits that are not yet written to its NFO files; wait for the export or resolve it in Studio first", target.Title)
	}

	if err := os.Rename(oldDir, newDir); err != nil {
		if errors.Is(err, syscall.EXDEV) {
			return nil, http.StatusConflict, fmt.Errorf("%s and %s are on different volumes; move it in Studio instead", src.Name, dst.Name)
		}
		return nil, http.StatusInternalServerError, fmt.Errorf("move folder: %w", err)
	}
	moved, err := a.moveCinnamonRows(ctx, target, src.ID, dst.ID, oldDir, newDir)
	if err != nil {
		if back := os.Rename(newDir, oldDir); back != nil {
			a.log.Error("cinnamon move: database update failed and the folder could not be moved back",
				"from", oldDir, "to", newDir, "error", err, "rollback", back)
			return nil, http.StatusInternalServerError, fmt.Errorf("database update failed and the folder is now at %s: %v", newDir, err)
		}
		return nil, http.StatusInternalServerError, fmt.Errorf("database update failed, nothing was moved: %v", err)
	}
	a.invalidateResponseCache()
	if a.organizer != nil {
		a.organizer.InvalidateStudioCatalog()
	}
	a.log.Info("cinnamon moved title", "title", target.Title, "kind", target.Kind,
		"from", src.ID, "to", dst.ID, "folder", newDir, "items", moved)
	return map[string]any{
		"title": target.Title, "kind": target.Kind, "folder": filepath.Base(newDir),
		"from": src.ID, "to": dst.ID, "items": moved,
	}, 0, nil
}

// moveCinnamonRows rewrites library IDs and paths for everything in the moved
// folder. Paths are compared by prefix ranges and rewritten with SQLite's
// character-based substr, which matches length() for non-ASCII names too.
func (a *App) moveCinnamonRows(ctx context.Context, target *cinnamonDeleteTarget, src, dst, oldDir, newDir string) (int64, error) {
	sep := string(filepath.Separator)
	oldPrefix, newPrefix := oldDir+sep, newDir+sep
	upper := oldDir + string(filepath.Separator+1)
	// rewrite(col) maps a path column under the old folder to the new one.
	rewrite := func(col string) string {
		return col + ` = CASE WHEN ` + col + ` >= ?1 AND ` + col + ` < ?2 THEN ?3 || substr(` + col + `, length(?1) + 1) ELSE ` + col + ` END`
	}
	tx, err := a.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	// The moved item IDs, before their paths change.
	rows, err := tx.QueryContext(ctx, `SELECT id FROM media_items WHERE path >= ? AND path < ?`, oldPrefix, upper)
	if err != nil {
		return 0, err
	}
	var ids []any
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, fmt.Errorf("no indexed items under %s", oldDir)
	}
	in := "(" + strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",") + ")"

	exec := func(query string, args ...any) error {
		_, err := tx.ExecContext(ctx, query, args...)
		return err
	}
	if err := exec(`UPDATE media_items SET library_id = ?4, `+rewrite("path")+`, `+rewrite("nfo_path")+`, `+
		rewrite("poster_path")+`, `+rewrite("backdrop_path")+`, updated_at = CURRENT_TIMESTAMP
		WHERE path >= ?1 AND path < ?2`, oldPrefix, upper, newPrefix, dst); err != nil {
		return 0, fmt.Errorf("media items: %w", err)
	}
	for _, table := range []string{"user_watchlist", "user_ratings", "recommendation_exclusions", "media_actors"} {
		if err := exec(`UPDATE `+table+` SET library_id = ? WHERE library_id IS NOT NULL AND item_id IN `+in,
			append([]any{dst}, ids...)...); err != nil {
			return 0, fmt.Errorf("%s: %w", table, err)
		}
	}
	// Studio keeps a database copy of each NFO (studio_metadata). Synced copies
	// only mirror files that move with the folder, so drop them and let the
	// inventory queue (re-armed by the path change) rebuild them. An unsynced
	// edit would be exported to the old path, so it blocks the move.
	if pending, err := cinnamonPendingStudio(ctx, tx, src, oldDir); err != nil {
		return 0, err
	} else if pending {
		return 0, fmt.Errorf("a Studio metadata export started during the move")
	}
	if err := exec(`DELETE FROM studio_metadata WHERE library_id = ? AND (media_path = ? OR (media_path >= ? AND media_path < ?))`,
		src, oldDir, oldPrefix, upper); err != nil {
		return 0, fmt.Errorf("studio metadata: %w", err)
	}
	for _, id := range ids {
		if err := exec(`INSERT INTO library_events(library_id, topic, resource) VALUES(?, 'library.item.removed', ?), (?, 'library.item.added', ?)`,
			src, id, dst, id); err != nil {
			return 0, fmt.Errorf("library events: %w", err)
		}
	}
	if target.Kind == "tv" {
		show := target.Title
		if err := exec(`UPDATE media_shows SET library_id = ?4, `+rewrite("nfo_path")+`
			WHERE library_id = ?5 AND show_title = ?6`, oldPrefix, upper, newPrefix, dst, src, show); err != nil {
			return 0, fmt.Errorf("media shows: %w", err)
		}
		if err := exec(`UPDATE media_seasons SET library_id = ?4, `+rewrite("nfo_path")+`, `+rewrite("poster_path")+`
			WHERE library_id = ?5 AND show_title = ?6`, oldPrefix, upper, newPrefix, dst, src, show); err != nil {
			return 0, fmt.Errorf("media seasons: %w", err)
		}
		if err := exec(`UPDATE media_actors SET library_id = ? WHERE library_id = ? AND show_title = ?`, dst, src, show); err != nil {
			return 0, fmt.Errorf("show actors: %w", err)
		}
		// Show-level watchlist, rating and exclusion keys embed the library ID
		// (see showWatchKey in internal/media).
		key := "show:" + strings.ToLower(strings.TrimSpace(dst)) + ":" + strings.ToLower(strings.TrimSpace(show))
		for _, k := range []struct{ table, col string }{
			{"user_watchlist", "watch_key"}, {"user_ratings", "rate_key"}, {"recommendation_exclusions", "exclusion_key"},
		} {
			if err := exec(`UPDATE OR REPLACE `+k.table+` SET library_id = ?, `+k.col+` = ? WHERE item_id IS NULL AND library_id = ? AND show_title = ?`,
				dst, key, src, show); err != nil {
				return 0, fmt.Errorf("%s: %w", k.table, err)
			}
		}
		// New episodes of a monitored show should arrive in the new library.
		if err := exec(`UPDATE monitored_shows SET library_id = ? WHERE library_id = ? AND tmdb_id IN
			(SELECT CAST(tmdb_id AS INTEGER) FROM media_items WHERE tmdb_id IS NOT NULL AND tmdb_id != '' AND id IN `+in+`)`,
			append([]any{dst, src}, ids...)...); err != nil {
			return 0, fmt.Errorf("monitored shows: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int64(len(ids)), nil
}

// cinnamonPendingStudio reports Studio metadata under dir that has not been
// written to disk yet, or is being written right now.
func cinnamonPendingStudio(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, library, dir string) (bool, error) {
	var pending bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM studio_metadata WHERE library_id = ?
		AND (media_path = ? OR (media_path >= ? AND media_path < ?)) AND (state != 'synced' OR writing IS NOT NULL))`,
		library, dir, dir+string(filepath.Separator), dir+string(filepath.Separator+1)).Scan(&pending)
	return pending, err
}
