package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"popcorn/internal/config"
	"popcorn/internal/media"
	"popcorn/internal/organizer"
)

// The inbox: downloads waiting to become library titles. All of it is
// admin-only. Downloads are only ever read. The library is written to only by
// an import the admin started, and only by adding new files.

const inboxMaxAge = 5 * time.Minute

type organizerTMDb struct{ app *App }

func (t organizerTMDb) Get(ctx context.Context, path string, values url.Values, dest any) error {
	return t.app.tmdbGet(ctx, path, values, dest)
}

func (a *App) startOrganizer() {
	if a.store == nil {
		return
	}
	var tmdb organizer.TMDb
	if a.tmdbConfigured() {
		tmdb = organizerTMDb{a}
	}
	cfg := a.config()
	var imdbPath string
	if cfg.DatabasePath != "" && cfg.DatabasePath != ":memory:" {
		imdbPath = cfg.DatabasePath + ".imdb.tsv.gz"
	}
	a.organizer = organizer.New(a.ctx, organizer.Options{
		IMDbCachePath:    imdbPath,
		Agent:            a.agent,
		OnMetadataCommit: a.invalidateResponseCache,
		DB:               a.store.DB(),
		Log:              a.log,
		TMDb:             tmdb,
		Libraries:        cfg.Libraries,
		Items:            func(ctx context.Context) ([]media.Item, error) { return a.store.AllItems(ctx) },
		ItemByID:         func(ctx context.Context, id int64) (media.Item, error) { return a.store.GetItem(ctx, id) },
		EpisodesByDir:    func(ctx context.Context, dir string) ([]media.Item, error) { return a.store.EpisodesByDir(ctx, dir) },
		ShowTMDbID: func(ctx context.Context, libraryID, show string) string {
			_, id, _, _ := a.store.ShowIDs(ctx, libraryID, show)
			return id
		},
		Lister:              organizer.NewShellLister(),
		FanartKey:           cfg.FanartAPIKey,
		TVDbKey:             cfg.TVDbAPIKey,
		FFmpeg:              cfg.FFmpegPath,
		FFprobe:             cfg.FFprobePath,
		YtDlp:               cfg.YtDlpPath,
		YtDlpCookies:        cfg.YtDlpCookiesPath,
		DownloadTrailers:    &cfg.DownloadTrailers,
		DownloadThemes:      &cfg.DownloadThemes,
		FillNewTitles:       cfg.FillNewTitles,
		NFOLanguage:         cfg.NFOLanguage,
		NFOFallbackLanguage: &cfg.NFOFallbackLanguage,
		ActorsDir:           cfg.EffectiveActorsDir(),
		ScanPaths:           func(lib config.Library, paths []string) { a.enqueueScopedScan(lib, paths) },
		Indexed: func(ctx context.Context, paths []string) bool {
			items, err := a.store.ItemsByPaths(ctx, paths)
			return err == nil && len(items) >= len(paths)
		},
	})
	a.organizer.Start(a.ctx)

}

func (a *App) requireInbox(w http.ResponseWriter, r *http.Request) bool {
	if _, ok := a.requireAdmin(w, r); !ok {
		return false
	}
	if a.organizer == nil {
		http.Error(w, "inbox unavailable", http.StatusServiceUnavailable)
		return false
	}
	return true
}

func (a *App) inboxState(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	a.organizer.RefreshIfStale(a.ctx, inboxMaxAge)
	writeJSON(w, http.StatusOK, a.organizer.StateWithJobs(r.Context()))
}

func (a *App) inboxImport(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id, err := a.organizer.Import(r.Context(), r.PathValue("id"))
	if err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"job": id})
}

func (a *App) inboxPulse(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	pulse := map[string]int64{"revision": a.organizer.Pulse(a.ctx)}
	if job := a.storageJob.Load(); job != nil && job.Running {
		pulse["storageRunning"] = 1
	}
	// Reuse the Studio heartbeat. Only check the indexed conflict range,
	// leaving paths, messages and XML out of this frequent response.
	var conflicts int64
	if err := a.store.DB().QueryRowContext(r.Context(), "SELECT count(*) FROM studio_metadata WHERE state='conflict'").Scan(&conflicts); err == nil {
		pulse["exportConflicts"] = conflicts
	}
	writeJSON(w, http.StatusOK, pulse)
}

func (a *App) inboxBatch(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		Action string   `json:"action"`
		IDs    []string `json:"ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	result, err := a.organizer.Batch(r.Context(), body.Action, body.IDs)
	if err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (a *App) inboxJobs(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jobs := a.organizer.Jobs(r.Context())
	if jobs == nil {
		http.Error(w, "job history unavailable", 503)
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (a *App) inboxJobCancel(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "invalid job", http.StatusBadRequest)
		return
	}
	if err := a.organizer.CancelJob(r.Context(), id); err != nil {
		inboxError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) inboxScan(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	a.organizer.Refresh(a.ctx)
	w.WriteHeader(http.StatusAccepted)
}

func (a *App) inboxSettings(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"folders":         a.organizer.Folders(),
		"incoming":        a.organizer.IncomingDir(),
		"defaultIncoming": a.organizer.DefaultIncomingDir(),
		"incomingCustom":  a.organizer.IncomingCustom(),
	})
}

func (a *App) inboxSettingsSave(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var in struct {
		Folders       []string `json:"folders"`
		Incoming      *string  `json:"incoming"`
		ResetIncoming bool     `json:"resetIncoming"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if in.ResetIncoming {
		if err := a.organizer.SetIncoming(r.Context(), "", true); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	} else if in.Incoming != nil {
		if err := a.organizer.SetIncoming(r.Context(), *in.Incoming, false); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := a.organizer.SetFolders(r.Context(), in.Folders); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.organizer.Refresh(a.ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"folders":         a.organizer.Folders(),
		"incoming":        a.organizer.IncomingDir(),
		"defaultIncoming": a.organizer.DefaultIncomingDir(),
		"incomingCustom":  a.organizer.IncomingCustom(),
	})
}

func (a *App) inboxSearch(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	kind := r.URL.Query().Get("kind")
	if q == "" || (kind != "movie" && kind != "tv") {
		http.Error(w, "q and kind are required", http.StatusBadRequest)
		return
	}
	year, _ := strconv.Atoi(r.URL.Query().Get("year"))
	list, err := a.organizer.Search(r.Context(), kind, q, year)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if list == nil {
		list = []organizer.Candidate{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (a *App) inboxBrowse(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	out, err := a.organizer.Browse(r.URL.Query().Get("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *App) inboxManualAdd(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var in struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	id, err := a.organizer.AddManual(r.Context(), in.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (a *App) inboxManualRemove(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	if err := a.organizer.RemoveManual(r.Context(), r.PathValue("id")); err != nil {
		inboxError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) inboxRelease(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	detail, err := a.organizer.Detail(r.Context(), r.PathValue("id"))
	if err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (a *App) inboxReleaseDelete(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	if err := a.organizer.DeleteIncoming(r.Context(), r.PathValue("id")); err != nil {
		inboxError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) inboxInfo(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	info, err := a.organizer.Info(r.Context(), r.PathValue("id"))
	if err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (a *App) upkeepState(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, a.organizer.UpkeepState())
}

func (a *App) upkeepAudit(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if err := a.organizer.StartAudit(); err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, a.organizer.UpkeepState())
}

func (a *App) upkeepFill(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		All   bool     `json:"all"`
		IDs   []string `json:"ids"`
		Kinds []string `json:"kinds"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil || (!body.All && len(body.IDs) == 0) {
		http.Error(w, "choose titles or all", http.StatusBadRequest)
		return
	}
	if body.All {
		body.IDs = nil
	}
	if err := a.organizer.StartFill(body.IDs, body.Kinds...); err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, a.organizer.UpkeepState())
}

func (a *App) upkeepIdentify(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		ID     string `json:"id"`
		TMDbID int    `json:"tmdbId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || body.ID == "" || body.TMDbID <= 0 {
		http.Error(w, "id and tmdbId are required", http.StatusBadRequest)
		return
	}
	if err := a.organizer.IdentifyUpkeepTitle(body.ID, body.TMDbID); err != nil {
		inboxError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusAccepted, a.organizer.UpkeepState())
}

func (a *App) upkeepRecheck(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		ID   string `json:"id"`
		Kind string `json:"kind"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body)
	if err := a.organizer.RecheckUnavailable(r.Context(), body.ID, body.Kind); err != nil {
		inboxError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, a.organizer.UpkeepState())
}

func (a *App) upkeepRatings(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var body struct {
		Dry bool `json:"dry"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if err := a.organizer.StartRatings(body.Dry); err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, a.organizer.UpkeepState())
}

func (a *App) upkeepCancel(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	a.organizer.CancelUpkeep()
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) inboxPreview(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil {
		http.Error(w, "invalid title", http.StatusBadRequest)
		return
	}
	preview, err := a.organizer.Preview(r.Context(), r.URL.Query().Get("kind"), id)
	if err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (a *App) inboxChoiceSave(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var choice organizer.Choice
	if err := json.NewDecoder(r.Body).Decode(&choice); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	a.inboxApplyChoice(w, r, &choice)
}

func (a *App) inboxChoiceDelete(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	a.inboxApplyChoice(w, r, nil)
}

func (a *App) inboxApplyChoice(w http.ResponseWriter, r *http.Request, choice *organizer.Choice) {
	id := r.PathValue("id")
	if err := a.organizer.SetChoice(r.Context(), id, choice); err != nil {
		inboxError(w, err)
		return
	}
	detail, err := a.organizer.Detail(r.Context(), id)
	if err != nil {
		inboxError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func inboxError(w http.ResponseWriter, err error) {
	if errors.Is(err, organizer.ErrNotFound) {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	http.Error(w, err.Error(), http.StatusBadRequest)
}
