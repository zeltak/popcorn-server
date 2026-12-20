package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"popcorn/internal/auth"
	"popcorn/internal/config"
	"popcorn/internal/database"
	"popcorn/internal/media"
)

func TestCinnamonSortInfo(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "popcorn.db")
	db, err := database.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	dir := t.TempDir()
	app := New(Options{
		Config: config.Config{
			Listen: ":8097", LogLevel: "info", DatabasePath: dbPath, ScanTimeout: time.Minute,
			Libraries: []config.Library{
				{ID: "movies", Name: "Movies", Type: "movies", Path: filepath.Join(dir, "m")},
				{ID: "tv", Name: "TV", Type: "tv", Path: filepath.Join(dir, "t")},
			},
		},
		Log:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store: media.NewStore(db),
		Auth:  auth.NewStore(db),
	})
	defer app.Close()
	ctx := context.Background()
	exec := func(q string, args ...any) int64 {
		res, err := db.ExecContext(ctx, q, args...)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	movie := exec(`INSERT INTO media_items(library_id, path, kind, title, sort_title, mtime_unix, duration_ms, rating) VALUES ('movies', '/m/a.mkv', 'movie', 'A', 'a', 100, 7200000, 7.5)`)
	ep1 := exec(`INSERT INTO media_items(library_id, path, kind, title, sort_title, show_title, season_number, episode_number, mtime_unix, duration_ms) VALUES ('tv', '/t/S/1.mkv', 'episode', 'One', 'one', 'Show', 1, 1, 200, 1000)`)
	exec(`INSERT INTO media_items(library_id, path, kind, title, sort_title, show_title, season_number, episode_number, mtime_unix, duration_ms) VALUES ('tv', '/t/S/2.mkv', 'episode', 'Two', 'two', 'Show', 1, 2, 300, 2000)`)
	exec(`INSERT INTO external_ratings_cache(item_id, rotten_tomatoes_rating, metacritic_rating) VALUES (?, 0, 64)`, movie)

	as := app.auth
	user, _ := as.CreateUser(ctx, auth.CreateUserInput{Username: "viewer", Password: "password123"})
	tok, _ := as.CreateSession(ctx, user.ID, time.Hour)
	exec(`INSERT INTO playback_progress(user_id, item_id, position_ms, duration_ms, updated_at) VALUES (?, ?, 5000, 1000000, '2026-01-02 03:04:05')`, user.ID, ep1)
	exec(`INSERT INTO user_ratings(user_id, rate_key, kind, item_id, library_id, rating) VALUES (?, 'item:1', 'movie', ?, 'movies', 9)`, user.ID, movie)
	exec(`INSERT INTO user_ratings(user_id, rate_key, kind, library_id, show_title, rating) VALUES (?, 'show:tv:Show', 'show', 'tv', 'Show', 4)`, user.ID)

	get := func(lib string) cinnamonSortResponse {
		req := httptest.NewRequest(http.MethodGet, "/api/cinnamon/sortinfo?libraryId="+lib, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		app.Routes().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", lib, rec.Code, rec.Body)
		}
		var out cinnamonSortResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	m := get("movies").Items[itoa(movie)]
	if m == nil || m.Added != 100 || m.RuntimeMs != 7200000 || m.Community != 7.5 || m.Critics != 64 || m.Personal != 9 || m.Played != 0 {
		t.Fatalf("movie = %+v", m)
	}
	s := get("tv").Shows["Show"]
	if s == nil || s.Added != 200 || s.EpisodeAdded != 300 || s.RuntimeMs != 3000 || s.Personal != 4 ||
		s.Played != time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
		t.Fatalf("show = %+v", s)
	}
}

func TestShowCriticsStopsOnCancelledRequest(t *testing.T) {
	nfo := filepath.Join(t.TempDir(), "tvshow.nfo")
	mustWrite(t, nfo, `<tvshow><ratings><rating name="rottentomatoes" max="100"><value>91</value></rating></ratings></tvshow>`)
	app := &App{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := app.cinnamonShowCriticsFor(ctx, "critics-cancel", map[string]string{"Show": nfo}); len(got) != 0 {
		t.Fatalf("cancelled request read NFOs: %v", got)
	}
	// The partial result was not cached.
	if got := app.cinnamonShowCriticsFor(t.Context(), "critics-cancel", map[string]string{"Show": nfo}); got["Show"] != 91 {
		t.Fatalf("critics = %v, want Show: 91", got)
	}
}
