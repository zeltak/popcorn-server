package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"popcorn/internal/auth"
	"popcorn/internal/config"
	"popcorn/internal/media"
)

// The watch log replaces a Jellyfin webhook listener: whenever popcornd
// accepts a "completed" report for a movie or episode, one line is prepended
// under the "# Watched" header of a Markdown file. Clients decide when a title
// is finished (web: last 90 s or 85%; Android TV: start of the end credits),
// and progressSave has already refused a completion that a seek produced, so
// the log simply follows popcornd's own watched state.

// Clients keep reporting completed=true for every tick until playback stops,
// so only the first is written: a title already logged within this window is
// skipped, whether that is known from memory or, after a restart, from the
// file itself. A rewatch on another day is logged again.
const watchLogDedupWindow = 12 * time.Hour

// watchLogScanLines bounds how much of the (newest-first) file is checked.
const watchLogScanLines = 300

type watchLogger struct {
	mu     sync.Mutex
	recent map[[2]int64]time.Time
	now    func() time.Time
}

var watchLog = &watchLogger{recent: map[[2]int64]time.Time{}, now: time.Now}

// shouldWatchLog reports whether a report that popcornd accepted as completed
// should be logged for this user. Manual "mark watched" is not a viewing.
func shouldWatchLog(cfg config.WatchLog, user auth.User, completed, manual bool) bool {
	if !cfg.Enabled() || !completed || manual {
		return false
	}
	if len(cfg.Users) == 0 {
		return true
	}
	for _, name := range cfg.Users {
		if strings.EqualFold(strings.TrimSpace(name), user.Username) {
			return true
		}
	}
	return false
}

// watchLogEntry formats a line exactly like the Jellyfin listener did.
func watchLogEntry(item media.Item, at time.Time) string {
	stamp := at.Format("2006-01-02 15:04")
	year := ""
	if item.Year > 0 {
		year = fmt.Sprintf(" (%d)", item.Year)
	}
	if item.Kind == "episode" {
		series := firstNonEmpty(item.ShowTitle, item.Title)
		name := firstNonEmpty(item.EpisodeTitle, item.Title)
		return fmt.Sprintf("- **%s** — *TV* — %s%s — S%02dE%02d — %s\n",
			stamp, series, year, item.SeasonNumber, item.EpisodeNumber, name)
	}
	return fmt.Sprintf("- **%s** — *Movie* — %s%s\n", stamp, item.Title, year)
}

// append prepends entry under the file's first line (the "# Watched" header),
// matching the listener's layout so both can share one file during migration.
func (w *watchLogger) append(path string, userID int64, item media.Item) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := w.now()
	key := [2]int64{userID, item.ID}
	if last, ok := w.recent[key]; ok && now.Sub(last) < watchLogDedupWindow {
		return nil
	}
	path = expandHome(path)
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	entry := watchLogEntry(item, now)
	if loggedRecently(string(existing), entry, now) {
		w.recent[key] = now
		return nil
	}
	var out string
	if len(existing) == 0 {
		out = "# Watched\n\n" + entry
	} else {
		text := string(existing)
		header, rest, _ := strings.Cut(text, "\n")
		out = header + "\n\n" + entry + rest
	}
	// Write beside the target and rename, so a crash never leaves half a file.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".watchlog-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(out); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	_ = os.Chmod(tmp.Name(), mode)
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	w.recent[key] = now
	return nil
}

// loggedRecently reports whether the file already has this entry (ignoring its
// timestamp) dated within watchLogDedupWindow of now.
func loggedRecently(text, entry string, now time.Time) bool {
	_, want, ok := strings.Cut(entry, "** ")
	if !ok {
		return false
	}
	want = strings.TrimSpace(want)
	for i, line := range strings.Split(text, "\n") {
		if i > watchLogScanLines {
			break
		}
		stamp, rest, ok := strings.Cut(strings.TrimPrefix(line, "- **"), "** ")
		if !ok || strings.TrimSpace(rest) != want {
			continue
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", stamp, now.Location())
		if err == nil && now.Sub(at) < watchLogDedupWindow && now.Sub(at) > -time.Minute {
			return true
		}
	}
	return false
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~"))
		}
	}
	return path
}
