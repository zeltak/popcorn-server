package server

import (
	"net/http"
	"net/http/httptest"
	"popcorn/internal/config"
	"testing"
)

func TestDiscoverItemFrom(t *testing.T) {
	it := seerrListItem{ID: 1396, Name: "Breaking Bad", FirstAirDate: "2008-01-20", PosterPath: "/p.jpg", BackdropPath: "/b.jpg"}
	got := discoverItemFrom(it, "tv")
	if got.MediaType != "tv" || got.Title != "Breaking Bad" || got.Year != 2008 || got.Date != "2008-01-20" {
		t.Fatalf("got %+v", got)
	}
	if got.PosterURL == "" || got.BackdropURL == "" {
		t.Fatal("images missing")
	}
	movie := discoverItemFrom(seerrListItem{ID: 1, MediaType: "movie", Title: "Dune", ReleaseDate: "2021-09-15"}, "")
	if movie.MediaType != "movie" || movie.Year != 2021 {
		t.Fatalf("movie %+v", movie)
	}
}

func TestRecentCardUsesBasicMetadata(t *testing.T) {
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/3/tv/7654321" {
			t.Errorf("unexpected request %v", r.URL.Path)
		}
		w.Write([]byte(`{"name":"Series","first_air_date":"2025-02-01","poster_path":"/tv.jpg","vote_average":8.4}`))
	}))
	defer mock.Close()
	withTMDbBaseURL(t, mock.URL)
	t.Cleanup(discoverCache.clear)
	app := &App{cfg: config.Config{TMDbAPIKey: "test"}}
	item, ok := app.seerrSummary(t.Context(), "tv", 7654321)
	if !ok || item.Title != "Series" || item.Year != 2025 || item.PosterURL == "" || item.Rating != 8.4 || item.MediaType != "tv" {
		t.Fatalf("got %+v", item)
	}
}
