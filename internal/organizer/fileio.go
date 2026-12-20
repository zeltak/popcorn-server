package organizer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// copyRate limits copying, in bytes per second. 0 means full
// speed, which is the default; tests slow it down to cancel a running copy.
var copyRate int64

const copyBuffer = 4 << 20

// openSource opens an original without updating its access time when
// supported by the OS and permissions.
func openSource(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|noAtimeFlag, 0)
	if err != nil && errors.Is(err, syscall.EPERM) {
		return os.Open(path)
	}
	return f, err
}

type pacer struct {
	start time.Time
	bytes int64
}

func (p *pacer) wait(ctx context.Context, n int) error {
	if copyRate <= 0 {
		return ctx.Err()
	}
	p.bytes += int64(n)
	due := time.Duration(float64(p.bytes) / float64(copyRate) * float64(time.Second))
	if sleep := due - time.Since(p.start); sleep > 0 {
		select {
		case <-time.After(sleep):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

// copyFile copies src to a new file, flushes it to the server and checks that
// the size is right and that the original didn't change meanwhile.
func copyFile(ctx context.Context, src, dst string, onCopy func(int64)) error {
	in, err := openSource(src)
	if err != nil {
		return err
	}
	defer in.Close()
	before, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = out.Close()
		}
	}()
	buf := make([]byte, copyBuffer)
	p := &pacer{start: time.Now()}
	var written int64
	for {
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			written += int64(n)
			onCopy(int64(n))
			if err := p.wait(ctx, n); err != nil {
				return err
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := out.Sync(); err != nil {
		return err
	}
	closed = true
	if err := out.Close(); err != nil {
		return err
	}
	after, err := os.Stat(src)
	if err != nil {
		return err
	}
	if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
		return fmt.Errorf("the original changed while it was being copied")
	}
	copied, err := os.Stat(dst)
	if err != nil {
		return err
	}
	if written != before.Size() || copied.Size() != before.Size() {
		return fmt.Errorf("the copy is incomplete")
	}
	return nil
}

// safeInner refuses archive member names that would escape the staging folder.
func safeInner(name string) error {
	clean := filepath.ToSlash(filepath.Clean(name))
	if filepath.IsAbs(name) || clean == ".." || strings.HasPrefix(clean, "../") || strings.ContainsRune(name, 0) {
		return fmt.Errorf("unsafe path in archive: %s", name)
	}
	return nil
}

// extractMember unpacks one file from an archive into dir, with the archive
// tool's own integrity check, and returns where it landed.
func extractMember(ctx context.Context, archive, member, dir string) (string, error) {
	if err := safeInner(member); err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	var args []string
	switch strings.ToLower(filepath.Ext(archive)) {
	case ".rar":
		args = []string{"unrar", "x", "-p-", "-o-", "-idq", "--", archive, member, dir + "/"}
	case ".zip":
		args = []string{"unzip", "-n", "-qq", "--", archive, member, "-d", dir}
	default:
		args = []string{"7z", "x", "-p-", "-aos", "-bd", "-o" + dir, "--", archive, member}
	}
	cmd := exec.CommandContext(ctx, "nice", append([]string{"-n", "10"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		msg := strings.TrimSpace(string(out))
		if len(msg) > 200 {
			msg = msg[len(msg)-200:]
		}
		return "", fmt.Errorf("could not extract %s: %v %s", filepath.Base(member), err, msg)
	}
	path := filepath.Join(dir, member)
	if info, err := os.Stat(path); err != nil || info.Size() == 0 {
		return "", fmt.Errorf("extraction produced no file for %s", filepath.Base(member))
	}
	return path, nil
}

// probeVideo proves the file is a playable video with a duration.
func probeVideo(ctx context.Context, path string) (time.Duration, error) {
	return probeVideoWith(ctx, "ffprobe", path)
}

func probeVideoWith(ctx context.Context, ffprobePath, path string) (time.Duration, error) {
	if strings.TrimSpace(ffprobePath) == "" {
		ffprobePath = "ffprobe"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, ffprobePath, "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_type:format=duration", "-of", "default=nw=1", path).Output()
	if err != nil {
		return 0, fmt.Errorf("not a readable video: %w", err)
	}
	var seconds float64
	video := false
	for _, line := range strings.Split(string(out), "\n") {
		if line == "codec_type=video" {
			video = true
		}
		if v, ok := strings.CutPrefix(line, "duration="); ok {
			seconds, _ = strconv.ParseFloat(v, 64)
		}
	}
	if !video || seconds <= 0 {
		return 0, fmt.Errorf("not a readable video")
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func sameDevice(a, b string) (bool, error) {
	var sa, sb unix.Stat_t
	if err := unix.Stat(a, &sa); err != nil {
		return false, err
	}
	if err := unix.Stat(b, &sb); err != nil {
		return false, err
	}
	return sa.Dev == sb.Dev, nil
}

func freeBytes(path string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

// publishDir moves a finished folder into the library in one step. The empty
// placeholder claims the name (Mkdir fails if it exists); rename can then only
// replace that empty folder, and refuses if anything appeared inside it.
func publishDir(staged, target string) error {
	if err := os.Mkdir(target, 0o755); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%s already exists", filepath.Base(target))
		}
		return err
	}
	// The system call, not os.Rename: Go refuses any existing directory, while
	// rename(2) replaces an empty one and fails with ENOTEMPTY on anything else.
	if err := unix.Rename(staged, target); err != nil {
		_ = os.Remove(target) // only succeeds while it is still empty
		return fmt.Errorf("publish %s: %w", filepath.Base(target), err)
	}
	return nil
}

// linkFile is os.Link in production and overridden in tests to exercise
// filesystems (e.g. SMB/CIFS or restricted NFS) that reject hard links.
var linkFile = os.Link

// publishFileExclusive puts src at dst without ever overwriting an existing
// file. It tries a zero-copy hard link first and falls back to an exclusive
// (O_CREATE|O_EXCL) copy when the filesystem refuses hard links.
func publishFileExclusive(src, dst string) error {
	err := linkFile(src, dst)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	return copyFileExclusive(src, dst)
}

func copyFileExclusive(src, dst string) error {
	in, err := openSource(src)
	if err != nil {
		return err
	}
	defer in.Close()

	mode := os.FileMode(0o644)
	if info, statErr := in.Stat(); statErr == nil && info.Mode().Perm() != 0 {
		mode = info.Mode().Perm() | 0o044
	}

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

// publishFiles adds files to an existing folder, in order, video last. Hard
// linking (with an O_EXCL copy fallback on filesystems without hard links)
// refuses to replace an existing file, so nothing can be overwritten, and a
// failure removes only the files this call created.
func publishFiles(stagedDir, targetDir string, names []string) error {
	var made []string
	for _, name := range names {
		target := filepath.Join(targetDir, name)
		if err := publishFileExclusive(filepath.Join(stagedDir, name), target); err != nil {
			for _, m := range made {
				_ = os.Remove(m)
			}
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("%s already exists", name)
			}
			return err
		}
		made = append(made, target)
	}
	return nil
}
