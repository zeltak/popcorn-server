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
	"time"

	"popcorn/internal/config"
)

// Deletion for the Cinnamon Apple TV client. A movie or show is resolved to
// the folder it lives in, checked so that the folder holds nothing else the
// library knows about, and then removed permanently through the same
// organizer code Studio uses. GET previews what would go; POST deletes.

type cinnamonDeleteRequest struct {
	ItemID    int64  `json:"itemId"`
	LibraryID string `json:"libraryId"`
	ShowTitle string `json:"showTitle"`
}

type cinnamonDeleteTarget struct {
	studioID  string
	libraryID string
	path      string // folder (or, for a movie in the library root, the file)
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Folder    string `json:"folder"`
	Flat      bool   `json:"flat"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
}

func (a *App) cinnamonDeletePreview(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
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
	target.Files, target.Bytes = cinnamonMeasure(target.path)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, target)
}

func (a *App) cinnamonDelete(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var req cinnamonDeleteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	target, status, err := a.resolveCinnamonDelete(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	res, err := a.organizer.StudioDeleteTitle(ctx, target.studioID, true)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if res.DBPrefix != "" {
		if err := a.store.RemovePathPrefix(ctx, res.LibraryID, res.DBPrefix); err != nil {
			a.log.Warn("cinnamon delete: prune db prefix failed", "library", res.LibraryID, "prefix", res.DBPrefix, "error", err)
		}
	} else if len(res.DBPaths) > 0 {
		if err := a.store.RemovePaths(ctx, res.LibraryID, res.DBPaths); err != nil {
			a.log.Warn("cinnamon delete: prune db paths failed", "library", res.LibraryID, "error", err)
		}
	}
	if res.Kind == "tv" {
		if _, err := a.store.PruneOrphanShowRows(ctx, res.LibraryID); err != nil {
			a.log.Warn("cinnamon delete: prune orphan show rows failed", "library", res.LibraryID, "error", err)
		}
	}
	a.invalidateResponseCache()
	a.log.Info("cinnamon deleted title",
		"title", res.Title,
		"library", res.LibraryID,
		"paths", res.DeletedPaths,
		"files", res.RemovedFiles,
		"bytes", res.Reclaimed,
	)
	writeJSON(w, http.StatusOK, map[string]any{
		"title":          res.Title,
		"kind":           res.Kind,
		"folder":         target.Folder,
		"removedFiles":   res.RemovedFiles,
		"reclaimedBytes": res.Reclaimed,
	})
}

// resolveCinnamonDelete maps a request to the Studio title ID and the path that
// will be removed. It refuses when that folder also holds other indexed titles.
func (a *App) resolveCinnamonDelete(ctx context.Context, req cinnamonDeleteRequest) (*cinnamonDeleteTarget, int, error) {
	libs := map[string]config.Library{}
	for _, l := range a.config().Libraries {
		libs[l.ID] = l
	}
	db := a.store.DB()

	if req.ItemID > 0 {
		item, err := a.store.GetItem(ctx, req.ItemID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, http.StatusNotFound, fmt.Errorf("item not found")
			}
			return nil, http.StatusInternalServerError, err
		}
		if item.Kind != "movie" {
			return nil, http.StatusBadRequest, fmt.Errorf("only movies and whole shows can be deleted")
		}
		lib, ok := libs[item.LibraryID]
		if !ok {
			return nil, http.StatusNotFound, fmt.Errorf("library not found")
		}
		root := filepath.Clean(lib.Path)
		dir := filepath.Clean(filepath.Dir(item.Path))
		t := &cinnamonDeleteTarget{
			studioID: "m:" + strconv.FormatInt(item.ID, 10), libraryID: lib.ID,
			Title: item.Title, Kind: "movie",
		}
		if dir == root {
			t.Flat, t.path, t.Folder = true, item.Path, filepath.Base(item.Path)
			return t, 0, nil
		}
		if !cinnamonUnder(root, dir) {
			return nil, http.StatusBadRequest, fmt.Errorf("movie is outside its library")
		}
		var others int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE path >= ? AND path < ? AND id != ?`,
			dir+string(filepath.Separator), dir+string(filepath.Separator+1), item.ID).Scan(&others); err != nil {
			return nil, http.StatusInternalServerError, err
		}
		if others > 0 {
			return nil, http.StatusConflict, fmt.Errorf("the folder %q also holds %d other title(s); delete it in Studio instead", filepath.Base(dir), others)
		}
		t.path, t.Folder = dir, filepath.Base(dir)
		return t, 0, nil
	}

	libraryID, show := strings.TrimSpace(req.LibraryID), strings.TrimSpace(req.ShowTitle)
	if libraryID == "" || show == "" {
		return nil, http.StatusBadRequest, fmt.Errorf("itemId, or libraryId and showTitle, required")
	}
	lib, ok := libs[libraryID]
	if !ok {
		return nil, http.StatusNotFound, fmt.Errorf("library not found")
	}
	root := filepath.Clean(lib.Path)
	episodes, err := a.store.ListEpisodes(ctx, libraryID, show, -1)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if len(episodes) == 0 {
		return nil, http.StatusNotFound, fmt.Errorf("show not found")
	}
	showDir := ""
	for _, ep := range episodes {
		rel, err := filepath.Rel(root, ep.Path)
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if err != nil || len(parts) < 2 || parts[0] == ".." {
			return nil, http.StatusConflict, fmt.Errorf("%s has episodes outside a show folder; delete it in Studio instead", show)
		}
		dir := filepath.Join(root, parts[0])
		if showDir == "" {
			showDir = dir
		} else if dir != showDir {
			return nil, http.StatusConflict, fmt.Errorf("%s is spread over several folders; delete it in Studio instead", show)
		}
	}
	var others int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_items WHERE path >= ? AND path < ? AND NOT (library_id = ? AND kind = 'episode' AND show_title = ?)`,
		showDir+string(filepath.Separator), showDir+string(filepath.Separator+1), libraryID, show).Scan(&others); err != nil {
		return nil, http.StatusInternalServerError, err
	}
	if others > 0 {
		return nil, http.StatusConflict, fmt.Errorf("the folder %q also holds %d item(s) from other titles; delete it in Studio instead", filepath.Base(showDir), others)
	}
	return &cinnamonDeleteTarget{
		studioID: "s:" + showDir, libraryID: libraryID, path: showDir,
		Title: show, Kind: "tv", Folder: filepath.Base(showDir),
	}, 0, nil
}

func cinnamonUnder(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func cinnamonMeasure(p string) (files int, bytes int64) {
	_ = filepath.WalkDir(p, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		files++
		if fi, err := d.Info(); err == nil {
			bytes += fi.Size()
		}
		return nil
	})
	return files, bytes
}
