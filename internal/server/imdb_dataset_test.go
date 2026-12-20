package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseIMDbRatingLine(t *testing.T) {
	if _, _, _, ok := parseIMDbRatingLine("tconst\taverageRating\tnumVotes"); ok {
		t.Fatal("header accepted")
	}
	id, rating, votes, ok := parseIMDbRatingLine("tt1160419\t8.0\t1123456")
	if !ok || id != "tt1160419" || rating != 8.0 || votes != 1123456 {
		t.Fatalf("got %q %v %v %v", id, rating, votes, ok)
	}
	if _, _, _, ok := parseIMDbRatingLine("tt1\tN/A\t3"); ok {
		t.Fatal("bad rating accepted")
	}
}

func TestRefreshIMDbRatingsSwapsInDownloadedTable(t *testing.T) {
	var body bytes.Buffer
	gz := gzip.NewWriter(&body)
	fmt.Fprintln(gz, "tconst\taverageRating\tnumVotes")
	for i := 1; i <= 100_001; i++ {
		fmt.Fprintf(gz, "tt%07d\t7.5\t%d\n", i, i)
	}
	gz.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(body.Bytes())
	}))
	defer srv.Close()
	old := imdbRatingsURL
	imdbRatingsURL = srv.URL
	t.Cleanup(func() { imdbRatingsURL = old })

	app := newAuthGateTestApp(t)
	ctx := context.Background()
	if err := app.refreshIMDbRatings(ctx, true); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if rating, votes, ok := app.imdbRating(ctx, "tt0100001"); !ok || rating != 7.5 || votes != 100001 {
		t.Fatalf("rating = %v %v %v", rating, votes, ok)
	}
	var staging int
	app.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'imdb_dataset_ratings_new'`).Scan(&staging)
	if staging != 0 {
		t.Fatal("staging table left behind")
	}
	// A second refresh replaces the table again.
	if err := app.refreshIMDbRatings(ctx, true); err != nil {
		t.Fatalf("second refresh: %v", err)
	}
}
