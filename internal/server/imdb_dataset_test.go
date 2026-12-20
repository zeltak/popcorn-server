package server

import "testing"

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
