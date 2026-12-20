package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"popcorn/internal/auth"
	"popcorn/internal/config"
	"popcorn/internal/database"
	"popcorn/internal/media"
	"popcorn/internal/organizer"
)

func TestCinnamonHomeAssistant(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "popcorn.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	app := New(Options{
		Config: config.Config{
			Listen: ":8097", LogLevel: "info", DatabasePath: dbPath, ScanTimeout: time.Minute,
			Libraries: []config.Library{
				{ID: "movies", Name: "Movies", Type: "movies", Path: t.TempDir()},
				{ID: "tv", Name: "TV", Type: "tv", Path: t.TempDir()},
			},
		},
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store: media.NewStore(db),
		Auth:  auth.NewStore(db),
	})
	defer app.Close()
	ctx := context.Background()
	for _, row := range [][]any{
		{"movies", "/m/a.mkv", "movie", "A", 100},
		{"movies", "/m/b.mkv", "movie", "B", 200},
		{"tv", "/t/s1e1.mkv", "episode", "Pilot", 50},
	} {
		if _, err := db.ExecContext(ctx, `INSERT INTO media_items(library_id, path, kind, title, sort_title, size_bytes, mtime_unix) VALUES (?, ?, ?, ?, ?, ?, 1)`,
			row[0], row[1], row[2], row[3], row[3], row[4]); err != nil {
			t.Fatal(err)
		}
	}

	as := app.auth
	admin, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "password123", IsAdmin: true})
	kid, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "kid", DisplayName: "Kid", Password: "password123"})
	mom, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "mom", Password: "password123"})
	adminTok, _ := as.CreateSession(ctx, admin.ID, time.Hour)
	kidTok, _ := as.CreateSession(ctx, kid.ID, time.Hour)
	momTok, _ := as.CreateSession(ctx, mom.ID, time.Hour)
	mux := app.Routes()
	call := func(tok, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// The Office TV registers under the kid's profile and reports playback.
	if rec := call(kidTok, "POST", "/api/devices/register", `{"id":"atv-office","name":"Office","kind":"appletv"}`); rec.Code != 200 {
		t.Fatalf("register = %d %s", rec.Code, rec.Body)
	}
	state := `{"itemId":3,"title":"Pilot","state":"playing","positionMs":5000,"durationMs":60000,"showTitle":"Dark","seasonNumber":1,"episodeNumber":1,"player":"libmpv"}`
	if rec := call(kidTok, "PUT", "/api/devices/atv-office/state", state); rec.Code != http.StatusNoContent {
		t.Fatalf("state = %d %s", rec.Code, rec.Body)
	}

	if rec := call(kidTok, "GET", "/api/cinnamon/overview", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin overview = %d, want 403", rec.Code)
	}
	rec := call(adminTok, "GET", "/api/cinnamon/overview", "")
	if rec.Code != 200 {
		t.Fatalf("overview = %d %s", rec.Code, rec.Body)
	}
	var overview struct {
		Clients   []cinnamonClient  `json:"clients"`
		Libraries []cinnamonLibrary `json:"libraries"`
		Settings  map[string]any    `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if len(overview.Clients) != 1 {
		t.Fatalf("clients = %+v", overview.Clients)
	}
	c := overview.Clients[0]
	if c.User != "Kid" || !c.Online || c.State["showTitle"] != "Dark" || c.State["player"] != "libmpv" || c.State["updatedAt"] == nil {
		t.Fatalf("client = %+v", c)
	}
	if len(overview.Libraries) != 2 || overview.Libraries[0].Movies != 2 || overview.Libraries[0].SizeBytes != 300 || overview.Libraries[1].Episodes != 1 {
		t.Fatalf("libraries = %+v", overview.Libraries)
	}
	if _, ok := overview.Settings["autoScan"]; !ok {
		t.Fatalf("settings = %+v", overview.Settings)
	}

	// The admin can command a TV that belongs to another user; the TV picks it up.
	if rec := call(kidTok, "POST", "/api/cinnamon/clients/atv-office/commands", `{"type":"pause"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin command = %d, want 403", rec.Code)
	}
	if rec := call(adminTok, "POST", "/api/cinnamon/clients/nope/commands", `{"type":"pause"}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown client = %d, want 404", rec.Code)
	}
	done := make(chan []remoteCommand, 1)
	go func() {
		// Long-poll: this waits until the command below arrives.
		rec := call(kidTok, "GET", "/api/devices/atv-office/commands?after=0&wait=5", "")
		var cmds []remoteCommand
		_ = json.Unmarshal(rec.Body.Bytes(), &cmds)
		done <- cmds
	}()
	time.Sleep(300 * time.Millisecond)
	if rec := call(adminTok, "POST", "/api/cinnamon/clients/atv-office/commands", `{"type":"seek","payload":{"positionMs":90000}}`); rec.Code != http.StatusAccepted {
		t.Fatalf("command = %d %s", rec.Code, rec.Body)
	}
	select {
	case cmds := <-done:
		if len(cmds) != 1 || cmds[0].Type != "seek" || !strings.Contains(string(cmds[0].Payload), "90000") {
			t.Fatalf("commands = %+v", cmds)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("long-poll did not return the command")
	}

	// Switching profiles on the Apple TV keeps the device and drops the old state.
	if rec := call(momTok, "POST", "/api/devices/register", `{"id":"atv-office","name":"Office","kind":"appletv"}`); rec.Code != 200 {
		t.Fatalf("re-register = %d %s", rec.Code, rec.Body)
	}
	clients, err := app.cinnamonClients(ctx)
	if err != nil || len(clients) != 1 || clients[0].UserID != mom.ID || clients[0].State != nil {
		t.Fatalf("after profile switch = %+v %v", clients, err)
	}
	// Other kinds of client still refuse to change hands.
	call(kidTok, "POST", "/api/devices/register", `{"id":"shield","name":"Shield","kind":"tv"}`)
	if rec := call(momTok, "POST", "/api/devices/register", `{"id":"shield","name":"Shield","kind":"tv"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("android takeover = %d, want 403", rec.Code)
	}

	if rec := call(adminTok, "POST", "/api/cinnamon/hygiene/apply", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty hygiene apply = %d, want 400", rec.Code)
	}
}

// Home Assistant's hygiene buttons run Studio's storage job, so Studio sees
// the run and cleanup only applies what the latest inspection found.
func TestCinnamonHygieneUsesStudioStorageJob(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "movies")
	dir := filepath.Join(root, "First")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte("<movie/>"), 0o644)
	notes := filepath.Join(dir, "release.nfo")
	os.WriteFile(notes, []byte("release notes"), 0o644)
	db, err := database.Open(filepath.Join(home, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := &App{log: slog.New(slog.NewTextHandler(io.Discard, nil)), ctx: ctx,
		organizer: organizer.New(ctx, organizer.Options{DB: db, Log: slog.Default(), Libraries: []config.Library{{ID: "movies", Path: root, Type: "movies"}}})}
	call := func(handler http.HandlerFunc, body string) int {
		req := httptest.NewRequestWithContext(context.WithValue(ctx, authUserContextKey{}, auth.User{ID: 1, IsAdmin: true}), "POST", "/", strings.NewReader(body))
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec.Code
	}
	waitIdle := func() hygieneRun {
		deadline := time.Now().Add(4 * time.Second)
		for {
			run := a.hygieneSnapshot()
			if !run.Running {
				return run
			}
			if time.Now().After(deadline) {
				t.Fatal("hygiene run did not finish")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	if code := call(a.cinnamonHygieneApply, `{"removeSceneNfos":true}`); code != http.StatusConflict {
		t.Fatalf("cleanup before any inspection = %d, want 409", code)
	}
	if code := call(a.cinnamonHygieneScan, `{}`); code != http.StatusAccepted {
		t.Fatalf("scan = %d", code)
	}
	scan := waitIdle()
	if scan.Kind != "scan" || scan.Error != "" || scan.Report == nil || scan.Report.SceneNFOCount != 1 || scan.Report.Items != nil {
		t.Fatalf("scan snapshot = %+v", scan)
	}
	if job := a.storageJob.Load(); job == nil || job.Report == nil {
		t.Fatal("scan not visible as a Studio storage job")
	}
	if code := call(a.cinnamonHygieneApply, `{"removeSceneNfos":true}`); code != http.StatusAccepted {
		t.Fatalf("cleanup = %d", code)
	}
	cleanup := waitIdle()
	if cleanup.Kind != "apply" || cleanup.Error != "" || cleanup.Result == nil || cleanup.Result.SceneNFOsRemoved != 1 {
		t.Fatalf("cleanup snapshot = %+v", cleanup)
	}
	if _, err := os.Stat(notes); !os.IsNotExist(err) {
		t.Fatalf("release notes still present: %v", err)
	}
}
