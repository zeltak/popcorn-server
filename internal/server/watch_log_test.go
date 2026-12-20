package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"popcorn/internal/auth"
	"popcorn/internal/config"
	"popcorn/internal/media"
)

func TestShouldWatchLogFollowsAcceptedCompletion(t *testing.T) {
	cfg := config.WatchLog{Path: "/tmp/x.md"}
	user := auth.User{Username: "zeltak"}
	if !shouldWatchLog(cfg, user, true, false) {
		t.Fatal("a completion popcornd accepted should be logged")
	}
	if shouldWatchLog(cfg, user, false, false) {
		t.Fatal("an unfinished (or refused) report should not be logged")
	}
	if shouldWatchLog(cfg, user, true, true) {
		t.Fatal("manual mark-watched should not be logged")
	}
	if shouldWatchLog(config.WatchLog{}, user, true, false) {
		t.Fatal("disabled watch log should not log")
	}
	if shouldWatchLog(config.WatchLog{Path: "/tmp/x.md", Users: []string{"michal"}}, user, true, false) {
		t.Fatal("users filter should exclude zeltak")
	}
	if !shouldWatchLog(config.WatchLog{Path: "/tmp/x.md", Users: []string{" Zeltak "}}, user, true, false) {
		t.Fatal("users filter should match case-insensitively")
	}
}

func TestWatchLogEntryMatchesJellyfinListenerFormat(t *testing.T) {
	at := time.Date(2026, 12, 13, 10, 17, 0, 0, time.Local)
	ep := media.Item{Kind: "episode", Title: "Duty to Hope", ShowTitle: "Law & Order: Special Victims Unit",
		EpisodeTitle: "Duty to Hope", Year: 1999, SeasonNumber: 25, EpisodeNumber: 13}
	if got, want := watchLogEntry(ep, at), "- **2026-12-13 10:17** — *TV* — Law & Order: Special Victims Unit (1999) — S25E13 — Duty to Hope\n"; got != want {
		t.Fatalf("episode entry\n got %q\nwant %q", got, want)
	}
	movie := media.Item{Kind: "movie", Title: "Heat", Year: 1995}
	if got, want := watchLogEntry(movie, at), "- **2026-12-13 10:17** — *Movie* — Heat (1995)\n"; got != want {
		t.Fatalf("movie entry\n got %q\nwant %q", got, want)
	}
}

func TestWatchLogAppendPrependsUnderHeaderAndDedups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "media_watch_log.md")
	old := "# Watched\n\n- **2026-12-11 23:17** — *TV* — Justified (2010) — S04E11 — Decoy\n"
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 13, 21, 5, 0, 0, time.Local)
	w := &watchLogger{recent: map[[2]int64]time.Time{}, now: func() time.Time { return clock }}
	heat := media.Item{ID: 7, Kind: "movie", Title: "Heat", Year: 1995}

	if err := w.append(path, 1, heat); err != nil {
		t.Fatal(err)
	}
	if err := w.append(path, 1, heat); err != nil { // the next 15 s tick
		t.Fatal(err)
	}
	// A server restart forgets memory; the file itself still dedups.
	w2 := &watchLogger{recent: map[[2]int64]time.Time{}, now: func() time.Time { return clock.Add(10 * time.Minute) }}
	if err := w2.append(path, 1, heat); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	want := "# Watched\n\n- **2026-12-13 21:05** — *Movie* — Heat (1995)\n\n- **2026-12-11 23:17** — *TV* — Justified (2010) — S04E11 — Decoy\n"
	if string(got) != want {
		t.Fatalf("file\n got %q\nwant %q", got, want)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode changed to %v", info.Mode().Perm())
	}

	// A rewatch the next day is a new entry.
	w3 := &watchLogger{recent: map[[2]int64]time.Time{}, now: func() time.Time { return clock.Add(24 * time.Hour) }}
	if err := w3.append(path, 1, heat); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(path)
	if n := strings.Count(string(got), "Heat (1995)"); n != 2 {
		t.Fatalf("want 2 Heat entries after rewatch, got %d:\n%s", n, got)
	}
}

func TestWatchLogCreatesMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new.md")
	w := &watchLogger{recent: map[[2]int64]time.Time{}, now: time.Now}
	if err := w.append(path, 1, media.Item{ID: 1, Kind: "movie", Title: "Alien", Year: 1979}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(got), "# Watched\n\n- **") || !strings.HasSuffix(string(got), "*Movie* — Alien (1979)\n") {
		t.Fatalf("unexpected new file: %q", got)
	}
}
