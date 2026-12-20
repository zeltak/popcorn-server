package organizer

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"popcorn/internal/media"
)

const sampleNFO = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<!--created on 2026-06-08 18:45:32 - tinyMediaManager-->
<movie>
  <title>Test &amp; Film</title>
  <ratings>
    <rating default="true" max="10" name="imdb">
      <value>7.2</value>
      <votes>100</votes>
    </rating>
    <rating default="false" max="100" name="metacritic">
      <value>76.0</value>
      <votes>0</votes>
    </rating>
    <rating default="false" max="10" name="themoviedb">
      <value>7.0</value>
      <votes>50</votes>
    </rating>
  </ratings>
  <userrating>9</userrating>
  <plot>Ein Plot.</plot>
  <uniqueid default="true" type="imdb">tt123</uniqueid>
  <actor><name>Some One</name><thumb>https://image.tmdb.org/t/p/h632/some.jpg</thumb></actor>
</movie>
`

func TestRatingsChangeOnlyTheirLines(t *testing.T) {
	next, changed := rewriteRatings(sampleNFO, func(string) (*ratingValue, *ratingValue) {
		return &ratingValue{7.6, 200}, &ratingValue{6.94, 60}
	})
	if !changed {
		t.Fatal("no change")
	}
	want := strings.NewReplacer("<value>7.2</value>\n      <votes>100</votes>", "<value>7.6</value>\n      <votes>200</votes>",
		"<value>7.0</value>\n      <votes>50</votes>", "<value>6.9</value>\n      <votes>60</votes>").Replace(sampleNFO)
	if next != want {
		t.Errorf("unexpected result:\n%s", next)
	}
}

func TestRatingsLeaveAFileAloneWhenOnlyVotesMoved(t *testing.T) {
	next, changed := rewriteRatings(sampleNFO, func(string) (*ratingValue, *ratingValue) {
		return &ratingValue{7.2, 999}, &ratingValue{7.04, 999}
	})
	if changed || next != sampleNFO {
		t.Error("rewrote a file whose ratings are the same")
	}
	next, changed = rewriteRatings(sampleNFO, func(string) (*ratingValue, *ratingValue) {
		return &ratingValue{0, 0}, nil
	})
	if changed || next != sampleNFO {
		t.Error("an empty rating changed the file")
	}
}

func TestRatingsAreAddedWhenMissing(t *testing.T) {
	doc := strings.Replace(sampleNFO, `name="themoviedb"`, `name="trakt"`, 1)
	next, changed := rewriteRatings(doc, func(string) (*ratingValue, *ratingValue) { return nil, &ratingValue{8.1, 10} })
	if !changed || !strings.Contains(next, `name="themoviedb"`) || !strings.Contains(next, "<value>8.1</value>") || !wellFormedXML(next) {
		t.Errorf("not added:\n%s", next)
	}
	if !strings.Contains(next, `name="trakt"`) {
		t.Error("lost another source")
	}
}

func TestMultiEpisodeNFOGetsEachOwnRating(t *testing.T) {
	ep := func(n, id string) string {
		return "<episodedetails>\n  <season>1</season>\n  <episode>" + n + "</episode>\n  <ratings>\n    <rating default=\"true\" max=\"10\" name=\"imdb\">\n      <value>5.0</value>\n      <votes>1</votes>\n    </rating>\n  </ratings>\n  <uniqueid type=\"imdb\">" + id + "</uniqueid>\n</episodedetails>\n"
	}
	text := "<?xml version=\"1.0\"?>\n" + ep("1", "tt1") + ep("2", "tt2")
	next, _ := rewriteRatings(text, func(doc string) (*ratingValue, *ratingValue) {
		if docIMDb(doc) == "tt1" {
			return &ratingValue{6.0, 9}, nil
		}
		return &ratingValue{8.0, 9}, nil
	})
	if strings.Index(next, "<value>6.0") > strings.Index(next, "<value>8.0") || strings.Count(next, "<value>5.0") != 0 {
		t.Errorf("mixed up:\n%s", next)
	}
}

func imdbFile(t *testing.T, rows string) io.ReadCloser {
	t.Helper()
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte("tconst\taverageRating\tnumVotes\n" + rows))
	_ = w.Close()
	return io.NopCloser(&b)
}

func (h *harness) libraryMovie(t *testing.T) (string, media.Item) {
	dir := filepath.Join(h.movies, "Ausloeschung (2018)")
	_ = os.MkdirAll(dir, 0o755)
	video := filepath.Join(dir, "Ausloeschung (2018).mkv")
	_ = os.WriteFile(video, []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Ausloeschung (2018).nfo"), []byte(sampleNFO), 0o644)
	it := media.Item{ID: 7, Kind: "movie", LibraryID: "movies", Title: "Auslöschung", Year: 2018, TMDbID: "10", IMDbID: "tt123", Path: video}
	h.items = []media.Item{it}
	return dir, it
}

func (h *harness) audit() UpkeepState {
	h.t.Helper()
	if err := h.s.StartAudit(); err != nil {
		h.t.Fatal(err)
	}
	h.wait("audit", func() bool { return !h.s.UpkeepState().Audit.Auditing })
	return h.s.UpkeepState()
}

func (h *harness) taskDone() UpkeepTask {
	h.t.Helper()
	h.wait("task", func() bool {
		st := h.s.UpkeepState()
		return st.Task != nil && !st.Task.Running && !st.Audit.Auditing
	})
	return *h.s.UpkeepState().Task
}

func TestFillAddsOnlyWhatIsMissing(t *testing.T) {
	h := newHarness(t)
	dir, _ := h.libraryMovie(t)
	mine := filepath.Join(dir, "poster.jpg")
	_ = os.WriteFile(mine, []byte("my poster"), 0o644)
	before := snapshot(t, dir)
	st := h.audit()
	if m := st.Audit.Totals; m.Poster != 0 || m.Fanart != 1 || m.Logo != 1 || m.Actors != 1 {
		t.Fatalf("audit: %+v", m)
	}
	if err := h.s.StartFill(nil); err != nil {
		t.Fatal(err)
	}
	task := h.taskDone()
	if task.Added != 3 || task.Failed != 0 {
		t.Fatalf("task: %+v", task)
	}
	after := snapshot(t, dir)
	for k, v := range before {
		if after[k] != v {
			t.Errorf("existing file changed: %s", k)
		}
	}
	for _, f := range []string{"fanart.jpg", "clearlogo.png", ".actors/Some_One.jpg"} {
		if _, ok := after[f]; !ok {
			t.Errorf("missing %s", f)
		}
	}
	if !contains(h.images, "h632/some.jpg") {
		t.Errorf("actor from the NFO not requested: %v", h.images)
	}
	if got := h.s.UpkeepState().Audit.Totals.total(); got != 0 {
		t.Errorf("still missing %d", got)
	}
	h.noStaging()
}

func TestFillOneTitleOnly(t *testing.T) {
	h := newHarness(t)
	dir, it := h.libraryMovie(t)
	other := filepath.Join(h.movies, "Other (2000)")
	_ = os.MkdirAll(other, 0o755)
	h.items = append(h.items, media.Item{ID: 8, Kind: "movie", LibraryID: "movies", Title: "Other", Year: 2000, TMDbID: "10", Path: filepath.Join(other, "Other (2000).mkv")})
	h.audit()
	if err := h.s.StartFill([]string{"m:7"}); err != nil {
		t.Fatal(err)
	}
	h.taskDone()
	_ = it
	if _, err := os.Stat(filepath.Join(dir, "fanart.jpg")); err != nil {
		t.Error("chosen title not filled")
	}
	if entries, _ := os.ReadDir(other); len(entries) != 0 {
		t.Errorf("another title was touched: %v", entries)
	}
}

func TestFillByKindOnlyFetchesRequestedAsset(t *testing.T) {
	h := newHarness(t)
	dir, _ := h.libraryMovie(t)
	h.audit()
	if err := h.s.StartFill(nil, "logo"); err != nil {
		t.Fatal(err)
	}
	task := h.taskDone()
	if task.Added != 1 || task.Failed != 0 {
		t.Fatalf("task: %+v", task)
	}
	if _, err := os.Stat(filepath.Join(dir, "clearlogo.png")); err != nil {
		t.Error("logo not added")
	}
	if _, err := os.Stat(filepath.Join(dir, "fanart.jpg")); err == nil {
		t.Error("fanart should not have been added when filtering by logo")
	}
	totals := h.s.UpkeepState().Audit.Totals
	if totals.Logo != 0 || totals.Fanart != 1 || totals.Poster != 1 {
		t.Errorf("audit totals after logo-only fill: %+v", totals)
	}
}

func TestFillGeneratesMissingMovieNFOAndExtras(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.movies, "Ausloeschung (2018)")
	_ = os.MkdirAll(dir, 0o755)
	video := filepath.Join(dir, "Ausloeschung (2018).mkv")
	_ = os.WriteFile(video, []byte("video"), 0o644)
	h.items = []media.Item{{ID: 42, Kind: "movie", LibraryID: "movies", Title: "Ausloeschung (2018)", Path: video}}

	// NotifyItemsAdded should immediately queue the title in upkeep without a full audit.
	h.s.NotifyItemsAdded([]string{video})
	h.wait("notify audit", func() bool { return h.s.UpkeepState().Audit.Totals.NFO == 1 })
	st := h.s.UpkeepState()
	if len(st.Audit.List) != 1 || !st.Audit.List[0].Unmatched || st.Audit.List[0].Missing.NFO != 1 {
		t.Fatalf("unexpected audit after notify: %+v", st.Audit)
	}

	if err := h.s.StartFill(nil); err != nil {
		t.Fatal(err)
	}
	task := h.taskDone()
	if task.Failed != 0 || task.Added < 4 {
		t.Fatalf("task: %+v", task)
	}
	for _, f := range []string{"Ausloeschung (2018).nfo", "poster.jpg", "fanart.jpg", "clearlogo.png", ".actors/Natalie_Portman.jpg"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
			t.Errorf("missing %s: %v", f, err)
		}
	}
	nfo, _ := os.ReadFile(filepath.Join(dir, "Ausloeschung (2018).nfo"))
	if !strings.Contains(string(nfo), "<title>Auslöschung</title>") || !strings.Contains(string(nfo), `type="tmdb"`) {
		t.Errorf("unexpected NFO:\n%s", nfo)
	}
	if got := h.s.UpkeepState().Audit.Totals.total(); got != 0 {
		t.Errorf("expected 0 missing after fill, got %+v", h.s.UpkeepState().Audit.Totals)
	}
}

func TestFillFlatMovieFolderUsesStemArtwork(t *testing.T) {
	h := newHarness(t)
	video := filepath.Join(h.movies, "Ausloeschung (2018).mkv")
	_ = os.WriteFile(video, []byte("video"), 0o644)
	h.items = []media.Item{{ID: 43, Kind: "movie", LibraryID: "movies", Title: "Ausloeschung (2018)", Path: video}}

	h.audit()
	if err := h.s.StartFill(nil); err != nil {
		t.Fatal(err)
	}
	task := h.taskDone()
	if task.Failed != 0 || task.Added != 3 {
		t.Fatalf("task: %+v", task)
	}
	for _, f := range []string{"Ausloeschung (2018).nfo", "Ausloeschung (2018)-poster.jpg", "Ausloeschung (2018)-fanart.jpg"} {
		if _, err := os.Stat(filepath.Join(h.movies, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(h.movies, "poster.jpg")); err == nil {
		t.Error("flat movie wrote shared poster.jpg in library root")
	}
}

func TestFillGeneratesMissingShowAndEpisodeNFOs(t *testing.T) {
	h := newHarness(t)
	showDir := filepath.Join(h.shows, "Stilles Wasser (2022)")
	seasonDir := filepath.Join(showDir, "Season 1")
	_ = os.MkdirAll(seasonDir, 0o755)
	ep1 := filepath.Join(seasonDir, "Stilles Wasser - S01E01.mkv")
	ep2 := filepath.Join(seasonDir, "Stilles Wasser - S01E02.mkv")
	_ = os.WriteFile(ep1, []byte("v1"), 0o644)
	_ = os.WriteFile(ep2, []byte("v2"), 0o644)
	h.items = []media.Item{
		{ID: 50, Kind: "episode", LibraryID: "tv", ShowTitle: "Stilles Wasser", SeasonNumber: 1, EpisodeNumber: 1, Path: ep1},
		{ID: 51, Kind: "episode", LibraryID: "tv", ShowTitle: "Stilles Wasser", SeasonNumber: 1, EpisodeNumber: 2, Path: ep2},
	}

	st := h.audit()
	if st.Audit.Totals.NFO != 3 { // tvshow.nfo + 2 episode NFOs
		t.Fatalf("expected 3 missing NFOs, got %+v", st.Audit.Totals)
	}
	if err := h.s.StartFill(nil); err != nil {
		t.Fatal(err)
	}
	task := h.taskDone()
	if task.Failed != 0 {
		t.Fatalf("task: %+v", task)
	}
	for _, f := range []string{
		"tvshow.nfo",
		"poster.jpg",
		"fanart.jpg",
		"clearlogo.png",
		"theme.mp3",
		"Season 1/season01-poster.jpg",
		"Season 1/Stilles Wasser - S01E01.nfo",
		"Season 1/Stilles Wasser - S01E02.nfo",
		"Season 1/Stilles Wasser - S01E02.jpg",
	} {
		if _, err := os.Stat(filepath.Join(showDir, f)); err != nil {
			t.Errorf("missing %s", f)
		}
	}
}

func TestIdentifyUpkeepTitleAssignsTMDbAndFills(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.movies, "Mystery Film")
	_ = os.MkdirAll(dir, 0o755)
	video := filepath.Join(dir, "mystery.mkv")
	_ = os.WriteFile(video, []byte("video"), 0o644)
	h.items = []media.Item{{ID: 60, Kind: "movie", LibraryID: "movies", Title: "Mystery Film", Path: video}}

	h.audit()
	if err := h.s.IdentifyUpkeepTitle("m:60", 10); err != nil {
		t.Fatal(err)
	}
	task := h.taskDone()
	if task.Failed != 0 || task.Added < 4 {
		t.Fatalf("task: %+v", task)
	}
	if _, err := os.Stat(filepath.Join(dir, "mystery.nfo")); err != nil {
		t.Errorf("missing mystery.nfo: %v", err)
	}
}

func TestUnavailableOnlineMovesOutOfActionableAndRechecks(t *testing.T) {
	h := newHarness(t)
	showDir := filepath.Join(h.shows, "Stilles Wasser (2022)")
	seasonDir := filepath.Join(showDir, "Season 1")
	_ = os.MkdirAll(seasonDir, 0o755)
	ep1 := filepath.Join(seasonDir, "Stilles Wasser - S01E01.mkv")
	_ = os.WriteFile(ep1, []byte("v1"), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "tvshow.nfo"), []byte(`<tvshow><title>Stilles Wasser</title><uniqueid type="tmdb">20</uniqueid></tvshow>`), 0o644)
	_ = os.WriteFile(filepath.Join(seasonDir, "Stilles Wasser - S01E01.nfo"), []byte(`<episodedetails><season>1</season><episode>1</episode></episodedetails>`), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "poster.jpg"), []byte("p"), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "fanart.jpg"), []byte("f"), 0o644)
	_ = os.WriteFile(filepath.Join(showDir, "clearlogo.png"), []byte("l"), 0o644)
	_ = os.WriteFile(filepath.Join(seasonDir, "season01-poster.jpg"), []byte("s"), 0o644)
	_ = os.WriteFile(filepath.Join(seasonDir, "Stilles Wasser - S01E01.jpg"), []byte("t"), 0o644)
	h.items = []media.Item{
		{ID: 70, Kind: "episode", LibraryID: "tv", ShowTitle: "Stilles Wasser", SeasonNumber: 1, EpisodeNumber: 1, Path: ep1},
	}
	// Theme is not available online (returns nil, nil).
	h.s.fetchTheme = func(context.Context, int) ([]byte, error) { return nil, nil }

	st := h.audit()
	if st.Audit.Totals.Theme != 1 || st.Audit.Unavailable.Theme != 0 {
		t.Fatalf("before fill: totals=%+v unavail=%+v", st.Audit.Totals, st.Audit.Unavailable)
	}
	if err := h.s.StartFill(nil, "theme"); err != nil {
		t.Fatal(err)
	}
	h.taskDone()

	st = h.s.UpkeepState()
	if st.Audit.Totals.Theme != 0 || st.Audit.Unavailable.Theme != 1 {
		t.Fatalf("after fill: totals=%+v unavail=%+v", st.Audit.Totals, st.Audit.Unavailable)
	}
	if len(st.History) != 1 || st.History[0].Kind != TaskExtras {
		t.Fatalf("expected 1 history entry, got %+v", st.History)
	}

	if err := h.s.RecheckUnavailable(context.Background(), "", "theme"); err != nil {
		t.Fatal(err)
	}
	st = h.s.UpkeepState()
	if st.Audit.Totals.Theme != 1 || st.Audit.Unavailable.Theme != 0 {
		t.Fatalf("after recheck: totals=%+v unavail=%+v", st.Audit.Totals, st.Audit.Unavailable)
	}
}

func TestRatingsTaskDryRunThenUpdate(t *testing.T) {
	h := newHarness(t)
	dir, _ := h.libraryMovie(t)
	nfo := filepath.Join(dir, "Ausloeschung (2018).nfo")
	h.s.fetchIMDb = func(context.Context) (io.ReadCloser, error) {
		return imdbFile(t, "tt123\t8.3\t555\ntt999\t1.0\t1\n"), nil
	}
	if err := h.s.StartRatings(true); err != nil {
		t.Fatal(err)
	}
	if task := h.taskDone(); task.Changed != 1 || !task.Dry {
		t.Fatalf("dry: %+v", task)
	}
	if got, _ := os.ReadFile(nfo); string(got) != sampleNFO {
		t.Fatal("a dry run changed the file")
	}
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	if err := h.s.StartRatings(false); err != nil {
		t.Fatal(err)
	}
	if task := h.taskDone(); task.Changed != 1 || task.Failed != 0 {
		t.Fatalf("update: %+v", task)
	}
	d, err := h.s.StudioTitleDetail(h.ctx, "m:7")
	if err != nil || d.Title.Rating != 8.3 {
		t.Fatal(d.Title.Rating, err)
	}
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	h.wait("ratings export", func() bool {
		d, _, err := h.s.savedDetail(h.ctx, "m:7")
		return err == nil && d.ExportState == "synced" && d.Revision > 0
	})
	got, _ := os.ReadFile(nfo)
	if !strings.Contains(string(got), "<value>8.3</value>\n      <votes>555</votes>") || !strings.Contains(string(got), "<value>6.9</value>") {
		t.Errorf("not updated:\n%s", got)
	}
	for _, keep := range []string{"<userrating>9</userrating>", `name="metacritic"`, "<value>76.0</value>", "Test &amp; Film"} {
		if !strings.Contains(string(got), keep) {
			t.Errorf("lost %s", keep)
		}
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, ".*popcorn-tmp")); len(entries) != 0 {
		t.Errorf("temp files left: %v", entries)
	}
}

func TestFillRefreshesModifiedNFO(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.movies, "Fresh Cast (2024)")
	_ = os.MkdirAll(dir, 0o755)
	video := filepath.Join(dir, "Fresh Cast (2024).mkv")
	nfo := filepath.Join(dir, "Fresh Cast (2024).nfo")
	_ = os.WriteFile(video, []byte("v"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("p"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "fanart.jpg"), []byte("f"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "clearlogo.png"), []byte("l"), 0o644)
	_ = os.WriteFile(nfo, []byte(`<movie><title>Fresh Cast</title><uniqueid type="tmdb">10</uniqueid><actor><name>Jane Doe</name><thumb>https://m.media-amazon.com/images/M/dead.jpg</thumb></actor></movie>`), 0o644)
	h.items = []media.Item{
		{ID: 80, Kind: "movie", LibraryID: "movies", Title: "Fresh Cast", Year: 2024, Path: video, TMDbID: "10"},
	}
	h.s.fetchImage = func(_ context.Context, path string) ([]byte, error) {
		if strings.Contains(path, "m.media-amazon.com") {
			return nil, errors.New("image: HTTP 404")
		}
		return []byte("\xff\xd8\xff\xe0jpeg"), nil
	}

	st := h.audit()
	if st.Audit.Totals.Actors != 1 {
		t.Fatalf("before edit: %+v", st.Audit.Totals)
	}

	// Update NFO on disk after audit without re-auditing first.
	_ = os.WriteFile(nfo, []byte(`<movie><title>Fresh Cast</title><uniqueid type="tmdb">10</uniqueid><actor><name>Jane Doe</name><thumb>https://image.tmdb.org/t/p/h632/live.jpg</thumb></actor></movie>`), 0o644)

	if err := h.s.StartFill(nil, "actors"); err != nil {
		t.Fatal(err)
	}
	task := h.taskDone()
	if task.Added != 1 || task.Unavailable != 0 || task.Failed != 0 {
		t.Fatalf("expected 1 added from refreshed NFO, got %+v", task)
	}
	if _, err := os.Stat(filepath.Join(dir, ".actors", "Jane_Doe.jpg")); err != nil {
		t.Fatalf("missing downloaded actor portrait: %v", err)
	}
}

func TestUpkeepAuditCacheSurvivesRestart(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.movies, "Cached Film (2021)")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "Cached Film (2021).mkv"), []byte("video"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Cached Film (2021).nfo"), []byte(`<movie><title>Cached Film</title><uniqueid type="tmdb" default="true">10</uniqueid></movie>`), 0o644)
	h.items = []media.Item{{ID: 11, LibraryID: "movies", Kind: "movie", Title: "Cached Film", Year: 2021, TMDbID: "10", Path: filepath.Join(dir, "Cached Film (2021).mkv")}}

	if err := h.s.StartAudit(); err != nil {
		t.Fatal(err)
	}
	h.wait("audit", func() bool { return !h.s.UpkeepState().Audit.Auditing })
	before := h.s.UpkeepState().Audit
	if before.At == "" || len(before.List) != 1 || before.Totals.Poster != 1 {
		t.Fatalf("unexpected initial audit: %+v", before)
	}

	// Simulate restart: brand-new Service pointing at the same DB.
	s2 := New(context.Background(), Options{
		DB:           h.s.db,
		Log:          h.s.log,
		TMDb:         h.s.tmdb,
		Libraries:    h.s.libs,
		Items:        h.s.items,
		FetchImage:   h.s.fetchImage,
		FetchTheme:   h.s.fetchTheme,
		FetchTrailer: h.s.fetchTrailer,
	})
	restored := s2.UpkeepState().Audit
	if restored.At != before.At || restored.Auditing || len(restored.List) != 1 || restored.Totals.Poster != 1 {
		t.Fatalf("restored audit mismatch: got %+v, want %+v", restored, before)
	}

	// Fill works directly from the restored cache without running another audit.
	if err := s2.StartFill(nil, "poster"); err != nil {
		t.Fatalf("StartFill from cache: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st := s2.UpkeepState()
		if st.Task != nil && !st.Task.Running {
			if st.Audit.Totals.Poster != 0 {
				t.Fatalf("expected poster filled and cache updated, got %+v", st.Audit)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("timed out waiting for cached fill")
}

func TestUpkeepAuditReportsProgress(t *testing.T) {
	h := newHarness(t)
	h.libraryMovie(t)
	dir2 := filepath.Join(h.movies, "Second Film (2020)")
	_ = os.MkdirAll(dir2, 0o755)
	v2 := filepath.Join(dir2, "Second Film (2020).mkv")
	_ = os.WriteFile(v2, []byte("v2"), 0o644)
	h.items = append(h.items, media.Item{ID: 2, Kind: "movie", LibraryID: "movies", Title: "Second Film", Year: 2020, Path: v2})

	type step struct {
		stage   string
		done    int
		total   int
		current string
	}
	var mu sync.Mutex
	var steps []step
	titles, err := h.s.upkeepScanWithProgress(context.Background(), func(stage string, done, total int, current string) {
		mu.Lock()
		steps = append(steps, step{stage: stage, done: done, total: total, current: current})
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("upkeepScanWithProgress: %v", err)
	}
	if len(titles) != 2 {
		t.Fatalf("expected 2 titles, got %d", len(titles))
	}
	var sawStart, sawFinal bool
	for _, st := range steps {
		if st.total == 2 && st.done == 0 {
			sawStart = true
		}
		if st.total == 2 && st.done == 2 && st.current != "" {
			sawFinal = true
		}
	}
	if !sawStart || !sawFinal {
		t.Fatalf("expected determinate start and final progress updates, got %+v", steps)
	}

	// Ensure finished audit clears transient progress fields.
	st := h.audit()
	if st.Audit.Auditing || st.Audit.Done != 0 || st.Audit.Total != 0 || st.Audit.Stage != "" || st.Audit.Current != "" {
		t.Fatalf("expected transient progress cleared after audit, got %+v", st.Audit)
	}
}

func (h *harness) newUnmatchedMovie(t *testing.T) (dir, video string) {
	dir = filepath.Join(h.movies, "Ausloeschung (2018)")
	_ = os.MkdirAll(dir, 0o755)
	video = filepath.Join(dir, "Ausloeschung (2018).mkv")
	_ = os.WriteFile(video, []byte("video"), 0o644)
	h.items = []media.Item{{ID: 42, Kind: "movie", LibraryID: "movies", Title: "Ausloeschung (2018)", Path: video}}
	return dir, video
}

func TestNewUnmatchedTitlesAreNotFilledByDefault(t *testing.T) {
	h := newHarness(t)
	dir, video := h.newUnmatchedMovie(t)
	h.s.NotifyItemsAdded([]string{video})
	h.wait("notify audit", func() bool { return h.s.UpkeepState().Audit.Totals.NFO == 1 })
	if task := h.s.UpkeepState().Task; task != nil {
		t.Fatalf("fill started while the setting is off: %+v", task)
	}
	if _, err := os.Stat(filepath.Join(dir, "Ausloeschung (2018).nfo")); err == nil {
		t.Error("NFO written while the setting is off")
	}
}

func TestNewUnmatchedTitlesAreFilledWhenEnabled(t *testing.T) {
	h := newHarness(t)
	h.s.SetFillNewTitles(true)
	dir, video := h.newUnmatchedMovie(t)
	h.s.NotifyItemsAdded([]string{video})
	task := h.taskDone()
	if task.Kind != TaskExtras || task.Failed != 0 || task.Added < 4 {
		t.Fatalf("task: %+v", task)
	}
	nfo, _ := os.ReadFile(filepath.Join(dir, "Ausloeschung (2018).nfo"))
	if !strings.Contains(string(nfo), `type="tmdb"`) {
		t.Errorf("title not identified:\n%s", nfo)
	}
}

func TestNewMatchedTitlesAreNotFilledAutomatically(t *testing.T) {
	h := newHarness(t)
	h.s.SetFillNewTitles(true)
	_, it := h.libraryMovie(t)
	h.s.NotifyItemsAdded([]string{it.Path})
	h.wait("notify audit", func() bool { return h.s.UpkeepState().Audit.Totals.Fanart == 1 })
	if task := h.s.UpkeepState().Task; task != nil {
		t.Fatalf("fill started for a title that already has IDs: %+v", task)
	}
}

func TestNewUnmatchedTitlesWaitForRunningUpkeep(t *testing.T) {
	h := newHarness(t)
	h.s.SetFillNewTitles(true)
	busy, err := h.s.startTask(TaskExtras, false)
	if err != nil {
		t.Fatal(err)
	}
	dir, video := h.newUnmatchedMovie(t)
	nfo := filepath.Join(dir, "Ausloeschung (2018).nfo")
	h.s.NotifyItemsAdded([]string{video})
	h.wait("notify audit", func() bool { return h.s.UpkeepState().Audit.Totals.NFO == 1 })
	if _, err := os.Stat(nfo); err == nil {
		t.Fatal("filled while another upkeep action was running")
	}
	h.s.endTask(busy, nil)
	h.wait("deferred fill", func() bool { _, err := os.Stat(nfo); return err == nil })
}
