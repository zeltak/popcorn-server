package server

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"popcorn/internal/media"
)

// External subtitle files beside a video (<stem>[.<lang>[.hi|.forced|.n]].srt).
// Served here rather than by a helper process because popcornd holds the
// network-volume permission for the media share.

type sidecarSubtitle struct {
	Index    int    `json:"index"`
	Type     string `json:"type"`
	Codec    string `json:"codec"`
	Language string `json:"language"`
	Forced   bool   `json:"forced"`
	Title    string `json:"title"`
	File     string `json:"file"`
	path     string
}

var sidecarLang = regexp.MustCompile(`^[a-z]{2,3}$`)

func sidecarSubtitles(video string) []sidecarSubtitle {
	dir, base := filepath.Dir(video), filepath.Base(video)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := []sidecarSubtitle{}
	for _, name := range names {
		ext := strings.ToLower(filepath.Ext(name))
		if ext != ".srt" && ext != ".vtt" && ext != ".ass" && ext != ".ssa" {
			continue
		}
		fstem := strings.TrimSuffix(name, filepath.Ext(name))
		if fstem != stem && !strings.HasPrefix(fstem, stem+".") {
			continue
		}
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 10<<20 {
			continue
		}
		parts := strings.Split(strings.ToLower(strings.Trim(fstem[len(stem):], ".")), ".")
		lang := "und"
		if sidecarLang.MatchString(parts[0]) {
			lang = parts[0]
		}
		sub := sidecarSubtitle{Index: len(out), Type: "external", Codec: ext[1:], Language: lang, File: name, path: path}
		for _, p := range parts[1:] {
			switch p {
			case "forced":
				sub.Forced = true
			case "hi", "sdh", "cc":
				sub.Title = "SDH"
			}
		}
		out = append(out, sub)
	}
	return out
}

func (a *App) itemSidecarSubtitles(w http.ResponseWriter, r *http.Request) {
	item, ok := a.lookupItem(w, r)
	if !ok {
		return
	}
	video := media.ResolveExistingPath(item.Path)
	if video == "" {
		writeJSON(w, http.StatusOK, []sidecarSubtitle{})
		return
	}
	writeJSON(w, http.StatusOK, sidecarSubtitles(video))
}

func (a *App) itemSidecarSubtitle(w http.ResponseWriter, r *http.Request) {
	item, ok := a.lookupItem(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	video := media.ResolveExistingPath(item.Path)
	if err != nil || video == "" {
		http.NotFound(w, r)
		return
	}
	subs := sidecarSubtitles(video)
	if n < 0 || n >= len(subs) {
		http.NotFound(w, r)
		return
	}
	sub := subs[n]
	raw, err := os.ReadFile(sub.path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	text := subtitleUTF8(raw, sub.Language)
	if r.URL.Query().Get("format") == "native" {
		// Keep SSA/ASS styles, fonts, positioning and timing intact.
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write(text)
		return
	}
	if sub.Codec == "vtt" {
		w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
		_, _ = w.Write(text)
		return
	}
	format := map[string]string{"srt": "srt", "ass": "ass", "ssa": "ass"}[sub.Codec]
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	ffmpeg := a.config().FFmpegPath
	if ffmpeg == "" {
		ffmpeg = "ffmpeg"
	}
	cmd := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-f", format, "-i", "pipe:0", "-f", "webvtt", "pipe:1")
	cmd.Stdin = bytes.NewReader(text)
	vtt, err := cmd.Output()
	if err != nil {
		http.Error(w, "subtitle conversion failed", http.StatusUnprocessableEntity)
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	_, _ = w.Write(vtt)
}

// subtitleUTF8 decodes UTF-16 (with BOM) or legacy code pages to UTF-8.
func subtitleUTF8(raw []byte, lang string) []byte {
	if len(raw) >= 2 && (raw[0] == 0xFF && raw[1] == 0xFE || raw[0] == 0xFE && raw[1] == 0xFF) {
		little := raw[0] == 0xFF
		units := make([]uint16, 0, len(raw)/2)
		for i := 2; i+1 < len(raw); i += 2 {
			if little {
				units = append(units, uint16(raw[i])|uint16(raw[i+1])<<8)
			} else {
				units = append(units, uint16(raw[i])<<8|uint16(raw[i+1]))
			}
		}
		return []byte(string(utf16.Decode(units)))
	}
	return toUTF8(raw, normalizeSubtitleLanguage(lang))
}
