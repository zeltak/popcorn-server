package organizer

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AudioTrack and SubtitleTrack describe what is inside a download.
type AudioTrack struct {
	Language string `json:"language,omitempty"`
	Codec    string `json:"codec"`
	Channels string `json:"channels,omitempty"`
	Title    string `json:"title,omitempty"`
}

type SubtitleTrack struct {
	Language string `json:"language,omitempty"`
	Forced   bool   `json:"forced,omitempty"`
	Image    bool   `json:"image,omitempty"`
}

// FileDetails is what ffprobe found in one video.
type FileDetails struct {
	Resolution string          `json:"resolution,omitempty"`
	Width      int             `json:"width,omitempty"`
	Height     int             `json:"height,omitempty"`
	Codec      string          `json:"codec,omitempty"`
	HDR        string          `json:"hdr,omitempty"`
	Seconds    int             `json:"seconds,omitempty"`
	Bitrate    int64           `json:"bitrate,omitempty"`
	Audio      []AudioTrack    `json:"audio,omitempty"`
	Subtitles  []SubtitleTrack `json:"subtitles,omitempty"`
}

// MediaInfo is the "This download" block of the review dialog.
type MediaInfo struct {
	Size     int64        `json:"size"`
	Files    int          `json:"files"`
	Archived bool         `json:"archived,omitempty"`
	Sample   string       `json:"sample,omitempty"`
	Details  *FileDetails `json:"details,omitempty"`
	Note     string       `json:"note,omitempty"`
}

type infoCache struct {
	mu    sync.Mutex
	items map[string]FileDetails
}

func (c *infoCache) get(key string) (FileDetails, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	d, ok := c.items[key]
	return d, ok
}

func (c *infoCache) put(key string, d FileDetails) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.items == nil || len(c.items) >= 500 {
		c.items = map[string]FileDetails{}
	}
	c.items[key] = d
}

// Info describes a release. Only the largest included file is probed: the
// episodes of a season are nearly always encoded alike.
func (s *Service) Info(ctx context.Context, id string) (MediaInfo, error) {
	s.mu.RLock()
	e := s.entries[id]
	if e == nil {
		s.mu.RUnlock()
		return MediaInfo{}, ErrNotFound
	}
	folder := e.Folder
	info := MediaInfo{Archived: e.Archived}
	var sample *File
	archivedOnly := false
	for i := range e.Files {
		f := &e.Files[i]
		if e.excluded(f.Path) {
			continue
		}
		info.Size += f.Size
		info.Files++
		if f.Archive != "" {
			archivedOnly = true
			continue
		}
		if sample == nil || f.Size > sample.Size {
			sample = f
		}
	}
	if info.Size == 0 {
		info.Size = e.Size // sizes inside an archive aren't listed
	}
	var path string
	if sample != nil {
		path = filepath.Join(folder, sample.Path)
		info.Sample = filepath.Base(sample.Path)
	}
	s.mu.RUnlock()
	if path == "" {
		if archivedOnly {
			info.Note = "Packed in an archive. Tracks can only be read after extracting."
		}
		return info, nil
	}
	st, err := os.Stat(path)
	if err != nil {
		info.Note = "The file could not be read."
		return info, nil
	}
	key := fmt.Sprintf("%s|%d|%d", path, st.Size(), st.ModTime().UnixNano())
	details, ok := s.info.get(key)
	if !ok {
		details, err = probeDetails(ctx, s.ffprobe, path)
		if err != nil {
			if ctx.Err() != nil {
				return info, ctx.Err()
			}
			info.Note = "ffprobe could not read this file."
			return info, nil
		}
		s.info.put(key, details)
	}
	info.Details = &details
	return info, nil
}

// probeDetails hands ffprobe an open descriptor rather than the path: opened
// with O_NOATIME where supported to preserve access time.
func probeDetails(ctx context.Context, ffprobe, path string) (FileDetails, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	f, err := openSource(path)
	if err != nil {
		return FileDetails{}, err
	}
	defer f.Close()
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-fd", "3", "-show_streams", "-show_format", "-of", "json", "fd:")
	cmd.ExtraFiles = []*os.File{f}
	out, err := cmd.Output()
	if err != nil {
		return FileDetails{}, err
	}
	return parseDetails(out)
}

type probeOutput struct {
	Streams []struct {
		Type     string `json:"codec_type"`
		Codec    string `json:"codec_name"`
		Profile  string `json:"profile"`
		Width    int    `json:"width"`
		Height   int    `json:"height"`
		Transfer string `json:"color_transfer"`
		Channels int    `json:"channels"`
		Tags     struct {
			Language string `json:"language"`
			Title    string `json:"title"`
		} `json:"tags"`
		Disposition struct {
			Forced      int `json:"forced"`
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
		SideData []struct {
			Type string `json:"side_data_type"`
		} `json:"side_data_list"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
		Bitrate  string `json:"bit_rate"`
	} `json:"format"`
}

func parseDetails(data []byte) (FileDetails, error) {
	var p probeOutput
	if err := json.Unmarshal(data, &p); err != nil {
		return FileDetails{}, err
	}
	var d FileDetails
	seconds, _ := strconv.ParseFloat(p.Format.Duration, 64)
	d.Seconds = int(seconds + 0.5)
	d.Bitrate, _ = strconv.ParseInt(p.Format.Bitrate, 10, 64)
	haveVideo := false
	for _, st := range p.Streams {
		switch st.Type {
		case "video":
			if haveVideo || st.Disposition.AttachedPic != 0 {
				continue
			}
			haveVideo = true
			d.Width, d.Height = st.Width, st.Height
			d.Resolution = resolutionLabel(st.Width, st.Height)
			d.Codec = videoCodecLabel(st.Codec)
			switch st.Transfer {
			case "smpte2084":
				d.HDR = "HDR10"
			case "arib-std-b67":
				d.HDR = "HLG"
			}
			for _, sd := range st.SideData {
				if strings.Contains(strings.ToLower(sd.Type), "dovi") {
					d.HDR = "Dolby Vision"
				}
			}
		case "audio":
			d.Audio = append(d.Audio, AudioTrack{Language: languageCode(st.Tags.Language), Codec: audioCodecLabel(st.Codec, st.Profile), Channels: channelLabel(st.Channels), Title: st.Tags.Title})
		case "subtitle":
			image := st.Codec == "hdmv_pgs_subtitle" || st.Codec == "dvd_subtitle" || st.Codec == "dvb_subtitle"
			d.Subtitles = append(d.Subtitles, SubtitleTrack{Language: languageCode(st.Tags.Language), Forced: st.Disposition.Forced != 0, Image: image})
		}
	}
	if !haveVideo {
		return d, fmt.Errorf("no video stream")
	}
	return d, nil
}

// resolutionLabel goes by width first, since films are often cropped in height.
func resolutionLabel(w, h int) string {
	switch {
	case w >= 3200 || h >= 1800:
		return "4K"
	case w >= 1800 || h >= 1000:
		return "1080p"
	case w >= 1200 || h >= 700:
		return "720p"
	case h > 0:
		return strconv.Itoa(h) + "p"
	}
	return ""
}

func videoCodecLabel(c string) string {
	if v, ok := map[string]string{"h264": "H.264", "hevc": "HEVC", "av1": "AV1", "vp9": "VP9", "mpeg2video": "MPEG-2", "mpeg4": "MPEG-4", "vc1": "VC-1"}[c]; ok {
		return v
	}
	return strings.ToUpper(c)
}

func audioCodecLabel(c, profile string) string {
	if c == "dts" && strings.HasPrefix(profile, "DTS") {
		return profile
	}
	if v, ok := map[string]string{"aac": "AAC", "ac3": "AC3", "eac3": "E-AC3", "dts": "DTS", "truehd": "TrueHD", "flac": "FLAC", "opus": "Opus", "mp3": "MP3", "vorbis": "Vorbis"}[c]; ok {
		return v
	}
	if strings.HasPrefix(c, "pcm_") {
		return "PCM"
	}
	return strings.ToUpper(c)
}

func channelLabel(n int) string {
	switch {
	case n <= 0:
		return ""
	case n <= 2:
		return strconv.Itoa(n) + ".0"
	case n >= 6:
		return strconv.Itoa(n-1) + ".1"
	}
	return strconv.Itoa(n) + ".0"
}

// languageCode turns the older ISO 639-2 spellings into ones browsers name.
func languageCode(l string) string {
	l = strings.ToLower(strings.TrimSpace(l))
	if l == "" || l == "und" {
		return ""
	}
	if v, ok := map[string]string{"ger": "deu", "fre": "fra", "dut": "nld", "chi": "zho", "cze": "ces", "gre": "ell", "rum": "ron", "per": "fas", "slo": "slk", "ice": "isl", "mac": "mkd", "alb": "sqi", "arm": "hye", "baq": "eus", "bur": "mya", "geo": "kat", "mao": "mri", "may": "msa", "tib": "bod", "wel": "cym"}[l]; ok {
		return v
	}
	return l
}
