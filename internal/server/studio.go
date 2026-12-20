package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"popcorn/internal/organizer"
)

func (a *App) studioCatalog(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	fresh := r.URL.Query().Get("fresh") == "1"
	var (
		cat organizer.StudioCatalog
		err error
	)
	if fresh {
		cat, err = a.organizer.StudioCatalogFresh(r.Context(), true)
	} else {
		cat, err = a.organizer.StudioCatalogFast(r.Context())
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, cat)
}

func (a *App) studioTitleDetail(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	detail, err := a.organizer.StudioTitleDetail(r.Context(), id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (a *App) studioSaveNFO(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	var in organizer.StudioNFO
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var expected *int64
	if v := r.URL.Query().Get("revision"); v != "" {
		rev, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			http.Error(w, "invalid revision", 400)
			return
		}
		expected = &rev
	}
	detail, err := a.organizer.SaveMetadata(r.Context(), id, in, expected)
	if errors.Is(err, organizer.ErrStaleMetadata) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.invalidateResponseCache()
	writeJSON(w, http.StatusOK, detail)
}

func (a *App) studioRescrape(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		ID       string   `json:"id"`
		IDs      []string `json:"ids"`
		TMDbID   int      `json:"tmdbId"`
		Sections []string `json:"sections"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if len(body.IDs) > 0 {
		if err := a.organizer.StartBatchRescrape(body.IDs, body.Sections); err != nil {
			inboxError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]any{"queued": true, "total": len(body.IDs)})
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	detail, err := a.organizer.StudioRescrape(r.Context(), id, body.TMDbID, body.Sections)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (a *App) studioRescrapePreview(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		ID       string   `json:"id"`
		TMDbID   int      `json:"tmdbId"`
		Sections []string `json:"sections"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	res, err := a.organizer.StudioRescrapePreview(r.Context(), id, body.TMDbID, body.Sections)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) studioArtworkOptions(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	kind := strings.TrimSpace(r.URL.Query().Get("kind"))
	season, _ := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("season")))
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	res, err := a.organizer.StudioArtworkOptions(r.Context(), id, kind, season)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) studioApplyArtwork(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		ID     string `json:"id"`
		Kind   string `json:"kind"`
		Season int    `json:"season"`
		URL    string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		id = strings.TrimSpace(r.URL.Query().Get("id"))
	}
	if id == "" || strings.TrimSpace(body.URL) == "" {
		http.Error(w, "missing id or url", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	st, err := a.organizer.StudioApplyArtwork(r.Context(), id, body.Kind, body.Season, body.URL)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (a *App) studioFetchTitleActors(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	id := strings.TrimSpace(body.ID)
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()
	added, checked, err := a.organizer.FetchTitleActorPortraits(ctx, id)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "checked": checked})
}

func (a *App) studioSaveActorPortrait(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 11<<20)
	var name, titleID, imageURL string
	var data []byte
	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(11 << 20); err != nil {
			http.Error(w, "invalid upload (max 10 MB)", http.StatusBadRequest)
			return
		}
		name = strings.TrimSpace(r.FormValue("name"))
		titleID = strings.TrimSpace(r.FormValue("titleId"))
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing file", http.StatusBadRequest)
			return
		}
		defer file.Close()
		var rerr error
		data, rerr = io.ReadAll(io.LimitReader(file, 10<<20+1))
		if rerr != nil {
			http.Error(w, "could not read upload", http.StatusBadRequest)
			return
		}
		if len(data) > 10<<20 {
			http.Error(w, "image exceeds 10 MB limit", http.StatusRequestEntityTooLarge)
			return
		}
	} else {
		var body struct {
			Name    string `json:"name"`
			TitleID string `json:"titleId"`
			URL     string `json:"url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		name = strings.TrimSpace(body.Name)
		titleID = strings.TrimSpace(body.TitleID)
		imageURL = strings.TrimSpace(body.URL)
	}
	if name == "" {
		http.Error(w, "actor name is required", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	dest, err := a.organizer.SaveActorPortrait(r.Context(), name, titleID, data, imageURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"imageUrl": a.actorImageURL(name, dest, nil),
	})
}

func (a *App) studioSeasonPoster(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	season, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("season")))
	if id == "" || err != nil {
		http.NotFound(w, r)
		return
	}
	p, err := a.organizer.StudioSeasonPosterPath(r.Context(), id, season)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, p)
}

func (a *App) studioMetadataHealth(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rep, err := a.organizer.MetadataHealth(r.Context())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, 200, rep)
}

func (a *App) studioHygieneScan(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	a.startStorageJob(w, r, nil)
}

func (a *App) studioHygieneApply(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var req organizer.StudioHygieneApplyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("background") == "1" {
		if req.Fingerprint == "" || req.FixDeadThumbs || req.FillTMDbIDs || !(req.RemoveSceneNFOs || req.RemoveArtworkClutter || req.ConsolidateActors) {
			http.Error(w, "inspect storage and select cleanup actions first", 400)
			return
		}
		a.startStorageJob(w, r, &req)
		return
	}
	if req.RemoveSceneNFOs || req.RemoveArtworkClutter || req.ConsolidateActors {
		a.startStorageJob(w, r, &req)
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	res, err := a.organizer.StudioHygieneApply(ctx, req)
	if errors.Is(err, organizer.ErrStorageBusy) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) studioRenamePreview(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var req organizer.StudioRenameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	res, err := a.organizer.StudioRenamePreview(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) studioRenameApply(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var req organizer.StudioRenameRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Minute)
	defer cancel()
	res, err := a.organizer.StudioRenameApply(ctx, req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if res.Renamed > 0 {
		a.invalidateLibraryCache()
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *App) studioDeleteTitle(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var req struct {
		ID        string   `json:"id"`
		IDs       []string `json:"ids"`
		Permanent bool     `json:"permanent"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Minute)
	defer cancel()

	// Batch deletion when ids[] is supplied.
	if len(req.IDs) > 0 {
		seen := make(map[string]bool, len(req.IDs))
		ids := make([]string, 0, len(req.IDs))
		for _, raw := range req.IDs {
			id := strings.TrimSpace(raw)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			ids = append(ids, id)
		}
		if len(ids) == 0 {
			http.Error(w, "missing ids", http.StatusBadRequest)
			return
		}
		type batchFailure struct {
			ID    string `json:"id"`
			Error string `json:"error"`
		}
		deleted := make([]string, 0, len(ids))
		failed := make([]batchFailure, 0)
		tvLibs := map[string]bool{}
		var totalFiles int
		var totalBytes int64
		trashModes := map[string]bool{}
		for _, id := range ids {
			res, err := a.organizer.StudioDeleteTitle(ctx, id, req.Permanent)
			if err != nil {
				failed = append(failed, batchFailure{ID: id, Error: err.Error()})
				continue
			}
			a.removeDeletedTitleRows(ctx, res)
			if res.Kind == "tv" {
				tvLibs[res.LibraryID] = true
			}
			deleted = append(deleted, res.ID)
			totalFiles += res.RemovedFiles
			totalBytes += res.Reclaimed
			if res.TrashMode != "" {
				trashModes[res.TrashMode] = true
			}
			a.log.Info("studio deleted title",
				"id", res.ID,
				"title", res.Title,
				"library", res.LibraryID,
				"mode", res.TrashMode,
				"files", res.RemovedFiles,
				"bytes", res.Reclaimed,
				"trashedTo", res.TrashedTo,
			)
		}
		for libID := range tvLibs {
			if _, err := a.store.PruneOrphanShowRows(ctx, libID); err != nil {
				a.log.Warn("studio batch delete: prune orphan show rows failed", "library", libID, "error", err)
			}
		}
		if len(deleted) > 0 {
			a.invalidateLibraryCache()
		}
		mode := ""
		if len(trashModes) == 1 {
			for k := range trashModes {
				mode = k
			}
		} else if len(trashModes) > 1 {
			mode = "mixed"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"deleted":        deleted,
			"deletedCount":   len(deleted),
			"failed":         failed,
			"removedFiles":   totalFiles,
			"reclaimedBytes": totalBytes,
			"permanent":      req.Permanent,
			"trashMode":      mode,
		})
		return
	}

	id := strings.TrimSpace(req.ID)
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	res, err := a.organizer.StudioDeleteTitle(ctx, id, req.Permanent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title not found", http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.removeDeletedTitleRows(ctx, res)
	if res.Kind == "tv" {
		if _, err := a.store.PruneOrphanShowRows(ctx, res.LibraryID); err != nil {
			a.log.Warn("studio delete: prune orphan show rows failed", "library", res.LibraryID, "error", err)
		}
	}
	a.invalidateLibraryCache()
	a.log.Info("studio deleted title",
		"id", res.ID,
		"title", res.Title,
		"library", res.LibraryID,
		"mode", res.TrashMode,
		"files", res.RemovedFiles,
		"bytes", res.Reclaimed,
		"trashedTo", res.TrashedTo,
	)
	writeJSON(w, http.StatusOK, res)
}

// removeDeletedTitleRows drops the index rows of a title whose files were
// just deleted or trashed.
func (a *App) removeDeletedTitleRows(ctx context.Context, res organizer.StudioDeleteResult) {
	if res.DBPrefix != "" {
		if err := a.store.RemovePathPrefix(ctx, res.LibraryID, res.DBPrefix); err != nil {
			a.log.Warn("delete: prune db prefix failed", "library", res.LibraryID, "prefix", res.DBPrefix, "error", err)
		}
	} else if len(res.DBPaths) > 0 {
		if err := a.store.RemovePaths(ctx, res.LibraryID, res.DBPaths); err != nil {
			a.log.Warn("delete: prune db paths failed", "library", res.LibraryID, "error", err)
		}
	}
}

func (a *App) studioExportControl(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var in struct {
		Rate    *int `json:"rate"`
		SyncNow bool `json:"syncNow"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || (in.Rate != nil) == in.SyncNow {
		http.Error(w, "specify rate or syncNow", 400)
		return
	}
	var err error
	if in.SyncNow {
		err = a.organizer.SyncNow(r.Context())
	} else {
		if *in.Rate < 1 || *in.Rate > 32 {
			http.Error(w, "choose 1 to 32 files per second", 400)
			return
		}
		err = a.organizer.SetExportRate(r.Context(), *in.Rate)
	}
	if err != nil {
		http.Error(w, "could not update exports", 500)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (a *App) studioExports(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	queue, err := a.organizer.ExportQueue(r.Context())
	if err != nil {
		http.Error(w, "could not load NFO export queue", 500)
		return
	}
	writeJSON(w, 200, queue)
}

func (a *App) studioExportReview(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id := r.URL.Query().Get("id")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		review, err := a.organizer.ReviewExport(r.Context(), id)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		writeJSON(w, 200, review)
		return
	}
	var in struct {
		Revision    int64  `json:"revision"`
		Fingerprint string `json:"fingerprint"`
		Choice      string `json:"choice"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		http.Error(w, "invalid decision", 400)
		return
	}
	d, err := a.organizer.ResolveExport(r.Context(), id, in.Revision, in.Fingerprint, in.Choice)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	writeJSON(w, 200, d)
}

func (a *App) studioUploadArtwork(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	q := r.URL.Query()
	id, kind := strings.TrimSpace(q.Get("id")), strings.ToLower(strings.TrimSpace(q.Get("kind")))
	season := 0
	if kind == "season" {
		var err error
		season, err = strconv.Atoi(q.Get("season"))
		if err != nil || season < 0 {
			http.Error(w, "invalid season", 400)
			return
		}
	}
	if id == "" || kind == "" {
		http.Error(w, "missing title or artwork kind", 400)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, organizer.MaxArtworkBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "image exceeds 16 MiB", 413)
		} else {
			http.Error(w, "could not read upload", 400)
		}
		return
	}
	st, err := a.organizer.StudioUploadArtwork(r.Context(), id, kind, season, data)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "title or media unavailable", 404)
			return
		}
		http.Error(w, err.Error(), 400)
		return
	}
	a.invalidateResponseCache()
	writeJSON(w, 200, st)
}

func (a *App) studioArtworkImage(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	q := r.URL.Query()
	p, err := a.organizer.StudioArtworkPath(r.Context(), q.Get("id"), q.Get("kind"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, p)
}
