package server

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseScorePrefersMatchingRelease(t *testing.T) {
	video := "Banshee.S01E01.1080p.BluRay.x265-RARBG"
	good := releaseScore(video, "Banshee.S01E01.1080p.BluRay.x265-RARBG")
	bad := releaseScore(video, "Banshee.S01E01.720p.HDTV.x264-EVOLVE")
	if good <= bad {
		t.Fatalf("good=%d bad=%d", good, bad)
	}
}

func TestNormalizeSubtitleLanguage(t *testing.T) {
	for in, want := range map[string]string{"heb": "he", "pt-BR": "pt", "EN": "en", "iw": "he", "x!": "", "": ""} {
		if got := normalizeSubtitleLanguage(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestToUTF8DecodesHebrewCP1255(t *testing.T) {
	// "שלום" in cp1255 followed by a period.
	got := string(toUTF8([]byte{0xF9, 0xEC, 0xE5, 0xED, '.'}, "he"))
	if got != "שלום." {
		t.Fatalf("got %q", got)
	}
	if string(toUTF8([]byte("\xEF\xBB\xBFhi"), "en")) != "hi" {
		t.Fatal("BOM not stripped")
	}
}

func TestSaveSubtitleNeverOverwrites(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Show.S01E01.mkv")
	first, err := saveSubtitle(video, "he", "x.srt", []byte("one"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := saveSubtitle(video, "he", "x.srt", []byte("two"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(first) != "Show.S01E01.he.srt" || filepath.Base(second) != "Show.S01E01.he.1.srt" {
		t.Fatalf("names %s %s", first, second)
	}
	if b, _ := os.ReadFile(first); string(b) != "one" {
		t.Fatal("first file changed")
	}
}

func TestUnpackSubtitleFromZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, _ := zw.Create("readme.txt")
	f.Write([]byte("ignore"))
	f, _ = zw.Create("dir/Movie.ass")
	f.Write([]byte("[Script Info]"))
	zw.Close()
	name, data, err := unpackSubtitle("1.srt", buf.Bytes())
	if err != nil || name != "Movie.ass" || !strings.HasPrefix(string(data), "[Script") {
		t.Fatalf("name=%q err=%v", name, err)
	}
}

func TestOpenSubtitlesHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v.bin")
	if err := os.WriteFile(path, make([]byte, 200000), 0o644); err != nil {
		t.Fatal(err)
	}
	// All-zero content: the hash is just the size.
	if h, err := openSubtitlesHash(path); err != nil || h != "0000000000030d40" {
		t.Fatalf("hash=%s err=%v", h, err)
	}
}

func TestSidecarSubtitlesListsMatchingFiles(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Show.S01E01.mkv")
	for _, name := range []string{"Show.S01E01.mkv", "Show.S01E01.he.srt", "Show.S01E01.en.hi.srt", "Show.S01E01.he.1.srt", "Show.S01E02.he.srt", "Show.S01E01.nfo"} {
		os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o644)
	}
	subs := sidecarSubtitles(video)
	if len(subs) != 3 {
		t.Fatalf("got %+v", subs)
	}
	got := map[string]sidecarSubtitle{}
	for _, s := range subs {
		got[s.File] = s
	}
	if got["Show.S01E01.en.hi.srt"].Title != "SDH" || got["Show.S01E01.he.1.srt"].Language != "he" {
		t.Fatalf("got %+v", subs)
	}
}

func TestRetimeSubtitleReplacesOnlyOnSuccess(t *testing.T) {
	app := newAuthGateTestApp(t)
	dir := t.TempDir()
	sub := filepath.Join(dir, "ep.he.srt")
	write := func() {
		if err := os.WriteFile(sub, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A stand-in for alass: `alass <video> <in> <out>`.
	tool := func(name, script string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	read := func() string {
		data, _ := os.ReadFile(sub)
		return string(data)
	}

	write()
	if err := app.retimeSubtitle(context.Background(), tool("ok", `echo retimed > "$3"`), "video.mkv", sub); err != nil || read() != "retimed\n" {
		t.Fatalf("success: err=%v file=%q", err, read())
	}
	for name, script := range map[string]string{"fail": "exit 1", "empty": `: > "$3"`} {
		write()
		if err := app.retimeSubtitle(context.Background(), tool(name, script), "video.mkv", sub); err == nil || read() != "original" {
			t.Fatalf("%s: err=%v file=%q, want an error and the original kept", name, err, read())
		}
		if matches, _ := filepath.Glob(filepath.Join(dir, "*.retimed.*")); len(matches) > 0 {
			t.Fatalf("%s left %v behind", name, matches)
		}
	}
}
