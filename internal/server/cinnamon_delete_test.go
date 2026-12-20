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
)

func TestCinnamonDelete(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "popcorn.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()
	moviesDir, tvDir := t.TempDir(), t.TempDir()
	app := New(Options{
		Config: config.Config{
			Listen: ":8097", LogLevel: "info", DatabasePath: dbPath, ScanTimeout: time.Minute,
			Libraries: []config.Library{
				{ID: "movies", Name: "Movies", Type: "movies", Path: moviesDir},
				{ID: "tv", Name: "TV", Type: "tv", Path: tvDir},
			},
		},
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store: media.NewStore(db),
		Auth:  auth.NewStore(db),
	})
	defer app.Close()
	ctx := context.Background()

	write := func(parts ...string) string {
		p := filepath.Join(parts...)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("12345"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	seed := func(lib, path, kind, title, show string) int64 {
		res, err := db.ExecContext(ctx, `INSERT INTO media_items(library_id, path, kind, title, sort_title, show_title, season_number, episode_number, mtime_unix) VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), 1, 1, 1)`,
			lib, path, kind, title, strings.ToLower(title), show)
		if err != nil {
			t.Fatalf("seed %s: %v", title, err)
		}
		id, _ := res.LastInsertId()
		return id
	}

	arrival := seed("movies", write(moviesDir, "Arrival (2016)", "Arrival.mkv"), "movie", "Arrival", "")
	write(moviesDir, "Arrival (2016)", "movie.nfo")
	write(moviesDir, "Arrival (2016)", "poster.jpg")
	shared1 := seed("movies", write(moviesDir, "Pack", "One.mkv"), "movie", "One", "")
	seed("movies", write(moviesDir, "Pack", "Two.mkv"), "movie", "Two", "")
	seed("tv", write(tvDir, "Dark (2017)", "Season 1", "S01E01.mkv"), "episode", "Secrets", "Dark")
	seed("tv", write(tvDir, "Dark (2017)", "Season 1", "S01E02.mkv"), "episode", "Lies", "Dark")
	write(tvDir, "Dark (2017)", "tvshow.nfo")
	seed("tv", write(tvDir, "Other", "S01E01.mkv"), "episode", "Pilot", "Other")

	as := app.auth
	admin, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "admin", Password: "password123", IsAdmin: true})
	user, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "viewer", Password: "password123"})
	adminTok, _ := as.CreateSession(ctx, admin.ID, time.Hour)
	userTok, _ := as.CreateSession(ctx, user.ID, time.Hour)
	mux := app.Routes()
	call := func(tok, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	if rec := call(userTok, "POST", "/api/cinnamon/delete", `{"itemId":`+itoa(arrival)+`}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin delete = %d, want 403", rec.Code)
	}
	rec := call(adminTok, "GET", "/api/cinnamon/delete?itemId="+itoa(arrival), "")
	var preview cinnamonDeleteTarget
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &preview) != nil ||
		preview.Folder != "Arrival (2016)" || preview.Files != 3 || preview.Bytes != 15 {
		t.Fatalf("preview = %d %s", rec.Code, rec.Body)
	}
	if rec := call(adminTok, "POST", "/api/cinnamon/delete", `{"itemId":`+itoa(shared1)+`}`); rec.Code != http.StatusConflict {
		t.Fatalf("shared folder delete = %d %s, want 409", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(moviesDir, "Pack", "One.mkv")); err != nil {
		t.Fatalf("shared folder touched: %v", err)
	}

	rec = call(adminTok, "POST", "/api/cinnamon/delete", `{"itemId":`+itoa(arrival)+`}`)
	var deleted struct {
		TrashMode string `json:"trashMode"`
	}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &deleted) != nil {
		t.Fatalf("movie delete = %d %s", rec.Code, rec.Body)
	}
	// The TV deletes permanently after its own confirmation: on a NAS a trash
	// folder would never be emptied and the space never freed.
	if deleted.TrashMode != "permanent" {
		t.Fatalf("movie delete trash mode = %q, want permanent", deleted.TrashMode)
	}
	if _, err := os.Stat(filepath.Join(moviesDir, "Arrival (2016)")); !os.IsNotExist(err) {
		t.Fatalf("movie folder still exists: %v", err)
	}
	if _, err := app.store.GetItem(ctx, arrival); err == nil {
		t.Fatal("movie still indexed")
	}

	if rec := call(adminTok, "POST", "/api/cinnamon/delete", `{"libraryId":"tv","showTitle":"Dark"}`); rec.Code != http.StatusOK {
		t.Fatalf("show delete = %d %s", rec.Code, rec.Body)
	}
	if _, err := os.Stat(filepath.Join(tvDir, "Dark (2017)")); !os.IsNotExist(err) {
		t.Fatalf("show folder still exists: %v", err)
	}
	if eps, _ := app.store.ListEpisodes(ctx, "tv", "Dark", -1); len(eps) != 0 {
		t.Fatalf("show still indexed: %d episodes", len(eps))
	}
	if _, err := os.Stat(filepath.Join(tvDir, "Other", "S01E01.mkv")); err != nil {
		t.Fatalf("other show touched: %v", err)
	}
	if _, err := os.Stat(tvDir); err != nil {
		t.Fatalf("library root removed: %v", err)
	}
}
