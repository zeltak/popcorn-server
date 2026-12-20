package server

import (
	"path/filepath"
	"testing"

	"popcorn/internal/database"
	"popcorn/internal/media"
)

func TestCleanCareerDropsSelfTalkAndDuplicates(t *testing.T) {
	career, known := cleanCareer([]careerCredit{
		{TMDbID: 1, MediaType: "movie", Title: "Old", Date: "2001-05-01", VoteCount: 900},
		{TMDbID: 2, MediaType: "tv", Title: "New Show", Date: "2023-01-01", VoteCount: 50},
		{TMDbID: 3, MediaType: "movie", Title: "Doc", Date: "2020-01-01", Character: "Himself"},
		{TMDbID: 4, MediaType: "tv", Title: "Late Night", Date: "2015-01-01", genres: []int{10767}},
		{TMDbID: 2, MediaType: "tv", Title: "New Show", Date: "2023-01-01"},
		{TMDbID: 5, MediaType: "movie", Title: "Undated"},
	})
	if len(career) != 3 || career[0].Title != "New Show" || career[0].Year != 2023 || career[2].Title != "Undated" {
		t.Fatalf("career %+v", career)
	}
	if known[0].Title != "Old" {
		t.Fatalf("known %+v", known)
	}
}

func TestAudioLabels(t *testing.T) {
	cases := map[[3]string]string{
		{"truehd", "", "TrueHD Atmos 7.1"}:               "Atmos TrueHD",
		{"eac3", "Dolby Digital Plus + Dolby Atmos", ""}: "Atmos Dolby Digital+",
		{"dts", "DTS-HD MA", ""}:                         "DTS-HD MA",
		{"dts", "", ""}:                                  "DTS",
		{"aac", "LC", ""}:                                "AAC",
	}
	for in, want := range cases {
		got := ""
		for i, l := range audioLabels(in[0], in[1], in[2]) {
			if i > 0 {
				got += " "
			}
			got += l
		}
		if got != want {
			t.Errorf("%v: got %q want %q", in, got, want)
		}
	}
}

func TestParseMediaInfo(t *testing.T) {
	raw := []byte(`{"format":{"format_name":"matroska,webm","size":"4294967296","bit_rate":"8000000","duration":"7200.5"},
	"streams":[
	 {"index":0,"codec_type":"video","codec_name":"hevc","profile":"Main 10","width":3840,"height":2160,"avg_frame_rate":"24000/1001","pix_fmt":"yuv420p10le","color_transfer":"smpte2084","side_data_list":[{"side_data_type":"DOVI configuration record"}]},
	 {"index":1,"codec_type":"audio","codec_name":"truehd","channels":8,"channel_layout":"7.1","sample_rate":"48000","tags":{"language":"eng","title":"TrueHD Atmos 7.1"},"disposition":{"default":1}},
	 {"index":2,"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"heb"}}],
	"chapters":[{"start_time":"0.000","end_time":"300.5","tags":{"title":"Opening"}},{"start_time":"300.5","end_time":"7200.5","tags":{"title":"00:05:00.500"}}]}`)
	info, err := parseMediaInfo(raw)
	if err != nil {
		t.Fatal(err)
	}
	v := info.Video
	if v == nil || v.HDR != "Dolby Vision" || v.Resolution != "4K" || v.FPS < 23.97 || v.FPS > 23.98 || v.BitDepth != 10 {
		t.Fatalf("video %+v", v)
	}
	if len(info.Chapters) != 2 || info.Chapters[1].Title != "Chapter 2" || info.Chapters[0].EndMS != 300500 {
		t.Fatalf("chapters %+v", info.Chapters)
	}
	want := []string{"4K", "Dolby Vision", "HEVC", "Atmos", "TrueHD", "7.1", "CC"}
	if len(info.Tags) != len(want) {
		t.Fatalf("tags %v", info.Tags)
	}
	for i := range want {
		if info.Tags[i] != want[i] {
			t.Fatalf("tags %v", info.Tags)
		}
	}
}

func TestResolutionLabel(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want string
	}{{3840, 1600, "4K"}, {1920, 800, "1080p"}, {1280, 534, "720p"}, {720, 480, "SD"}, {0, 0, ""}} {
		if got := resolutionLabel(c.w, c.h); got != c.want {
			t.Errorf("%dx%d: %q", c.w, c.h, got)
		}
	}
}

func TestSplitUpcoming(t *testing.T) {
	released, upcoming := splitUpcoming([]careerCredit{{Title: "C", Date: "2027-05-01"}, {Title: "B", Date: "2026-12-20"}, {Title: "A", Date: "2020-01-01"}, {Title: "U"}}, "2026-12-13")
	if len(released) != 2 || len(upcoming) != 2 || upcoming[0].Title != "B" {
		t.Fatalf("released %+v upcoming %+v", released, upcoming)
	}
}

func TestPreferredTrailer(t *testing.T) {
	videos := []trailerVideo{
		{Site: "Vimeo", Type: "Trailer", Key: "wrongSite01"},
		{Site: "YouTube", Type: "Trailer", Key: "invalid&v=x"},
		{Site: "YouTube", Type: "Clip", Key: "wrongType01"},
		{Site: "YouTube", Type: "Teaser", Key: "teaser_0001", Official: true},
		{Site: "YouTube", Type: "Trailer", Key: "trailer0001"},
		{Site: "YouTube", Type: "Trailer", Key: "trailer0002", Official: true},
		{Site: "YouTube", Type: "Trailer", Key: "trailer0003", Official: true, Name: "Official Trailer"},
	}
	for n, want := range []string{"", "", "", "", "teaser_0001", "trailer0001", "trailer0002", "trailer0003"} {
		if got := preferredTrailer(videos[:n]); got != want {
			t.Errorf("first %d videos: got %q, want %q", n, got, want)
		}
	}
}

func TestDiscoverIndexUsesStoredShowIDs(t *testing.T) {
	root := t.TempDir()
	db, err := database.Open(filepath.Join(root, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &App{store: media.NewStore(db)}
	// No NFO exists on disk: the index must come from the stored column.
	if _, err := db.Exec(`INSERT INTO media_shows(library_id,show_title,sort_title,nfo_path,tmdb_id) VALUES
 ('tv','Show','Show','/missing/tvshow.nfo','1396'),
 ('tv','Bare','Bare','/missing/other.nfo',NULL)`); err != nil {
		t.Fatal(err)
	}
	if got := app.libraryIndex(t.Context()).match("tv", 1396, nil); got == nil || got.LibraryID != "tv" || got.ShowTitle != "Show" {
		t.Fatalf("stored show id not matched: %+v", got)
	}
	idx, err := app.readLibraryIndex(t.Context())
	if err != nil || len(idx.shows) != 1 {
		t.Fatalf("index: %v %+v", err, idx.shows)
	}
}
