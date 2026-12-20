package organizer

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestParseDetails(t *testing.T) {
	d, err := parseDetails([]byte(`{"streams":[
		{"codec_type":"video","codec_name":"mjpeg","width":600,"height":900,"disposition":{"attached_pic":1}},
		{"codec_type":"video","codec_name":"hevc","width":3840,"height":1608,"color_transfer":"smpte2084","side_data_list":[{"side_data_type":"DOVI configuration record"}]},
		{"codec_type":"audio","codec_name":"dts","profile":"DTS-HD MA","channels":8,"tags":{"language":"ger"}},
		{"codec_type":"audio","codec_name":"eac3","channels":6,"tags":{"language":"und"}},
		{"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","tags":{"language":"eng"},"disposition":{"forced":1}}
	],"format":{"duration":"6900.4","bit_rate":"25000000"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if d.Resolution != "4K" || d.Codec != "HEVC" || d.HDR != "Dolby Vision" || d.Seconds != 6900 || d.Bitrate != 25000000 {
		t.Errorf("video: %+v", d)
	}
	if len(d.Audio) != 2 || d.Audio[0] != (AudioTrack{Language: "deu", Codec: "DTS-HD MA", Channels: "7.1"}) || d.Audio[1].Language != "" || d.Audio[1].Channels != "5.1" {
		t.Errorf("audio: %+v", d.Audio)
	}
	if len(d.Subtitles) != 1 || !d.Subtitles[0].Forced || !d.Subtitles[0].Image || d.Subtitles[0].Language != "eng" {
		t.Errorf("subtitles: %+v", d.Subtitles)
	}
}

func TestCroppedFilmsKeepTheirResolution(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want string
	}{{1920, 800, "1080p"}, {1280, 536, "720p"}, {3840, 1600, "4K"}, {720, 576, "576p"}} {
		if got := resolutionLabel(c.w, c.h); got != c.want {
			t.Errorf("%dx%d: %s", c.w, c.h, got)
		}
	}
}

func TestProbingLeavesTheOriginalUntouched(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	p := filepath.Join(t.TempDir(), "a.mkv")
	out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=1280x720:duration=1:rate=5", "-c:v", "libx264", "-metadata:s:v:0", "language=ger", p).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg: %s", out)
	}
	old := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	d, err := probeDetails(context.Background(), "ffprobe", p)
	if err != nil {
		t.Fatal(err)
	}
	if d.Resolution != "720p" || d.Codec != "H.264" {
		t.Errorf("%+v", d)
	}
	st, _ := os.Stat(p)
	if !st.ModTime().Equal(old) {
		t.Error("mtime changed")
	}
	if runtime.GOOS != "linux" {
		t.Skip("atime is only kept with Linux's O_NOATIME")
	}
	if got := accessTime(t, p); !got.Equal(old) {
		t.Errorf("atime changed: %v", got)
	}
}
