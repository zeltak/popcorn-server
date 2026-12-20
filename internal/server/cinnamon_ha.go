package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"popcorn/internal/media"
	"popcorn/internal/organizer"
	"popcorn/internal/version"
)

// Home Assistant support, admin only:
//
//	GET  /api/cinnamon/overview              clients, scans, upkeep, inbox, libraries and settings in one poll
//	POST /api/cinnamon/clients/{id}/commands queue a remote command for any user's client
//	POST /api/cinnamon/hygiene/scan          start an NFO hygiene scan in the background
//	POST /api/cinnamon/hygiene/apply         start a hygiene cleanup in the background
//
// Clients poll GET /api/devices/{id}/commands (long-polled with ?wait=) and
// report PUT /api/devices/{id}/state, the same protocol as the Android TV app.

// A client that has not polled for this long is shown as offline.
const clientOnlineWindow = 75 * time.Second

type cinnamonClient struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	UserID     int64          `json:"userId"`
	User       string         `json:"user"`
	LastSeenAt string         `json:"lastSeenAt"`
	Online     bool           `json:"online"`
	State      map[string]any `json:"state,omitempty"`
}

func (a *App) cinnamonClients(ctx context.Context) ([]cinnamonClient, error) {
	rows, err := a.store.DB().QueryContext(ctx, `
SELECT d.id, d.name, d.kind, d.user_id, COALESCE(NULLIF(u.display_name, ''), u.username), d.last_seen_at,
	COALESCE(s.payload, ''), COALESCE(s.updated_at, '')
FROM remote_devices d
JOIN users u ON u.id = d.user_id
LEFT JOIN remote_device_state s ON s.device_id = d.id
ORDER BY d.name, d.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := []cinnamonClient{}
	for rows.Next() {
		var c cinnamonClient
		var payload, updated string
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.UserID, &c.User, &c.LastSeenAt, &payload, &updated); err != nil {
			return nil, err
		}
		c.Name = cleanRemoteName(c.Name, "Popcorn TV")
		c.Kind = cleanRemoteKind(c.Kind)
		if seen, err := time.Parse(time.DateTime, c.LastSeenAt); err == nil {
			c.Online = now.Sub(seen) < clientOnlineWindow
			c.LastSeenAt = seen.Format(time.RFC3339)
		}
		if payload != "" && json.Unmarshal([]byte(payload), &c.State) == nil {
			if at, err := time.Parse(time.DateTime, updated); err == nil {
				c.State["updatedAt"] = at.Format(time.RFC3339)
			}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// cinnamonClientCommands queues a command for a client signed in as any user.
func (a *App) cinnamonClientCommands(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	deviceID := cleanRemoteID(r.PathValue("id"))
	owner, ok := a.remoteDeviceOwner(r.Context(), deviceID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	typ := strings.TrimSpace(in.Type)
	if typ == "" {
		http.Error(w, "command type is required", http.StatusBadRequest)
		return
	}
	payload := strings.TrimSpace(string(in.Payload))
	if payload == "" || payload == "null" {
		payload = "{}"
	}
	// Commands nobody picked up within a minute are stale; a TV that wakes
	// later must not start playing something requested an hour ago.
	_, _ = a.store.DB().ExecContext(r.Context(),
		`DELETE FROM remote_commands WHERE device_id = ? AND created_at < datetime('now', '-1 minute')`, deviceID)
	res, err := a.store.DB().ExecContext(r.Context(), `
INSERT INTO remote_commands(device_id, user_id, type, payload)
VALUES (?, ?, ?, ?)`, deviceID, owner, typ, payload)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	id, _ := res.LastInsertId()
	writeJSON(w, http.StatusAccepted, map[string]any{"id": id})
}

type cinnamonLibrary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Movies    int64  `json:"movies"`
	Shows     int64  `json:"shows"`
	Episodes  int64  `json:"episodes"`
	SizeBytes int64  `json:"sizeBytes"`
}

// Library totals change only with scans; counting them on every poll is wasted work.
var cinnamonLibraryCache struct {
	sync.Mutex
	at   time.Time
	libs []cinnamonLibrary
}

func (a *App) cinnamonLibraries(ctx context.Context) []cinnamonLibrary {
	cinnamonLibraryCache.Lock()
	defer cinnamonLibraryCache.Unlock()
	if time.Since(cinnamonLibraryCache.at) < time.Minute && cinnamonLibraryCache.libs != nil {
		return cinnamonLibraryCache.libs
	}
	counts := map[string]*cinnamonLibrary{}
	libs := []cinnamonLibrary{}
	for _, l := range a.config().Libraries {
		libs = append(libs, cinnamonLibrary{ID: l.ID, Name: l.Name, Type: l.Type})
	}
	for i := range libs {
		counts[libs[i].ID] = &libs[i]
	}
	if rows, err := a.store.DB().QueryContext(ctx,
		`SELECT library_id, kind, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM media_items GROUP BY library_id, kind`); err == nil {
		for rows.Next() {
			var id, kind string
			var n, size int64
			if rows.Scan(&id, &kind, &n, &size) != nil {
				continue
			}
			if l := counts[id]; l != nil {
				if kind == "episode" {
					l.Episodes += n
				} else {
					l.Movies += n
				}
				l.SizeBytes += size
			}
		}
		rows.Close()
	}
	if rows, err := a.store.DB().QueryContext(ctx, `SELECT library_id, COUNT(*) FROM media_shows GROUP BY library_id`); err == nil {
		for rows.Next() {
			var id string
			var n int64
			if rows.Scan(&id, &n) == nil && counts[id] != nil {
				counts[id].Shows = n
			}
		}
		rows.Close()
	}
	cinnamonLibraryCache.at = time.Now()
	cinnamonLibraryCache.libs = libs
	return libs
}

// Hygiene runs are Studio's storage job (startStorageJob), so Studio shows a
// run started from Home Assistant and the same busy and review guards apply.
// Home Assistant keeps its own compact view of the job in the overview.
type hygieneRun struct {
	Running bool                           `json:"running"`
	Kind    string                         `json:"kind,omitempty"`
	Error   string                         `json:"error,omitempty"`
	Report  *organizer.StudioHygieneReport `json:"report,omitempty"`
	Result  *organizer.StudioHygieneResult `json:"result,omitempty"`
}

func (a *App) hygieneSnapshot() hygieneRun {
	job := a.storageJob.Load()
	if job == nil {
		return hygieneRun{}
	}
	run := hygieneRun{Running: job.Running, Kind: "scan", Error: job.Error, Result: job.Result}
	if job.Applying {
		run.Kind = "apply"
	}
	if job.Report != nil {
		rep := *job.Report
		rep.Items = nil // counts only
		run.Report = &rep
	}
	return run
}

// inBackground marks a request as a background storage job, which is how
// Studio asks startStorageJob not to wait for the result.
func inBackground(r *http.Request) *http.Request {
	r = r.Clone(r.Context())
	q := r.URL.Query()
	q.Set("background", "1")
	r.URL.RawQuery = q.Encode()
	return r
}

func (a *App) cinnamonHygieneScan(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	a.startStorageJob(w, inBackground(r), nil)
}

// cinnamonHygieneApply cleans up what the latest inspection found. Home
// Assistant shows that inspection's counts but does not hold its
// fingerprint, so the stored one is used; the cleanup still re-inspects and
// refuses when the candidates changed since.
func (a *App) cinnamonHygieneApply(w http.ResponseWriter, r *http.Request) {
	if !a.requireInbox(w, r) {
		return
	}
	var req organizer.StudioHygieneApplyRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if !req.FixDeadThumbs && !req.FillTMDbIDs && !req.RemoveSceneNFOs && !req.RemoveArtworkClutter && !req.ConsolidateActors {
		http.Error(w, "choose at least one cleanup", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if job := a.storageJob.Load(); job != nil && job.Report != nil {
		req.Fingerprint = job.Report.Fingerprint
	}
	a.startStorageJob(w, inBackground(r), &req)
}

func (a *App) cinnamonOverview(w http.ResponseWriter, r *http.Request) {
	if _, ok := a.requireAdmin(w, r); !ok {
		return
	}
	ctx := r.Context()
	clients, err := a.cinnamonClients(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	scans, _ := a.store.ScanStatus(ctx)
	if scans == nil {
		scans = []media.ScanStatus{}
	}
	settings := a.buildAdminSettingsResponse(a.config())
	out := map[string]any{
		"server": map[string]any{
			"version": version.Version,
			"time":    time.Now().UTC().Format(time.RFC3339),
		},
		"clients":   clients,
		"scanning":  media.ScanInProgress(),
		"scans":     scans,
		"libraries": a.cinnamonLibraries(ctx),
		"hygiene":   a.hygieneSnapshot(),
		"settings": map[string]any{
			"logLevel":          settings.LogLevel,
			"nfoLanguage":       settings.NFOLanguage,
			"scanOnStart":       settings.Scanner.ScanOnStart,
			"autoScan":          settings.Scanner.AutoScan,
			"autoScanInterval":  settings.Scanner.AutoScanInterval,
			"scanTimeout":       settings.Scanner.ScanTimeout,
			"reconcileInterval": settings.Scanner.ReconcileInterval,
			"downloadTrailers":  settings.Transcode.DownloadTrailers,
			"downloadThemes":    settings.Transcode.DownloadThemes,
			"hwAccel":           settings.Transcode.HWAccel,
			"lockedByEnv":       settings.LockedByEnv,
		},
	}
	if a.organizer != nil {
		out["upkeep"] = a.organizer.UpkeepSummary()
		out["inbox"] = a.organizer.InboxSummary()
		var active int
		for _, job := range a.organizer.Jobs(ctx) {
			if job.Status == "queued" || job.Status == "running" {
				active++
			}
		}
		out["importsActive"] = active
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, out)
}
