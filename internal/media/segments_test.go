package media

import "testing"

func TestSegmentsPreferBestSourceAndReplacePerSource(t *testing.T) {
	store, ctx := newTestStore(t)
	if err := store.UpsertItem(ctx, Item{LibraryID: "tv", Path: "/tv/Show/S01E01.mkv", Kind: "episode", Title: "Show"}); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := store.db.QueryRowContext(ctx, `SELECT id FROM media_items`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	stored, skipped, err := store.ReplaceSegments(ctx, []Segment{
		{ItemID: id, Type: "intro", StartMS: 1000, EndMS: 60000, Source: "skipme"},
		{ItemID: id, Type: "credits", StartMS: 2500000, EndMS: 2600000, Source: "skipme"},
		{ItemID: id, Type: "intro", StartMS: 2000, EndMS: 62000, Source: "introskipper"},
		{ItemID: id + 99, Type: "intro", StartMS: 0, EndMS: 10, Source: "skipme"},
	})
	if err != nil || stored != 3 || skipped != 1 {
		t.Fatalf("stored=%d skipped=%d err=%v", stored, skipped, err)
	}
	segs, err := store.Segments(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 2 || segs[0].Type != "intro" || segs[0].Source != "introskipper" || segs[1].Type != "credits" {
		t.Fatalf("unexpected segments %+v", segs)
	}
	// A new skipme set replaces the old one, dropping its credits.
	if _, _, err := store.ReplaceSegments(ctx, []Segment{{ItemID: id, Type: "recap", StartMS: 0, EndMS: 30000, Source: "skipme"}}); err != nil {
		t.Fatal(err)
	}
	segs, _ = store.Segments(ctx, id)
	if len(segs) != 2 || segs[0].Type != "recap" || segs[1].Source != "introskipper" {
		t.Fatalf("unexpected segments after replace %+v", segs)
	}
}

func TestValidateSegment(t *testing.T) {
	if ValidateSegment(Segment{Type: "intro", StartMS: 5, EndMS: 5, Source: "x"}) == nil {
		t.Fatal("empty span accepted")
	}
	if ValidateSegment(Segment{Type: "ads", StartMS: 0, EndMS: 5, Source: "x"}) == nil {
		t.Fatal("unknown type accepted")
	}
	if err := ValidateSegment(Segment{Type: "credits", StartMS: 0, EndMS: 5, Source: "x"}); err != nil {
		t.Fatal(err)
	}
}
