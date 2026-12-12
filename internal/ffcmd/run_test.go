package ffcmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"tcpanel/internal/model"
)

// TestRealFFmpeg runs the CPU version of a full channel against a generated
// two-program MPTS file and checks that every output was written.
func TestRealFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	mpts := filepath.Join(dir, "mpts.ts")
	logo := filepath.Join(dir, "logo.png")
	run(t, "-f", "lavfi", "-i", "testsrc2=size=1920x1080:rate=25", "-f", "lavfi", "-i", "sine=f=440:sample_rate=48000",
		"-f", "lavfi", "-i", "smptebars=size=720x576:rate=25", "-f", "lavfi", "-i", "sine=f=880:sample_rate=48000",
		"-t", "8", "-map", "0:v", "-map", "1:a", "-map", "2:v", "-map", "3:a",
		"-c:v", "libx264", "-preset", "ultrafast", "-c:a", "mp2",
		"-program", "program_num=101:title=SPORT:st=0:st=1", "-program", "program_num=102:title=NEWS:st=2:st=3",
		"-f", "mpegts", mpts)
	run(t, "-f", "lavfi", "-i", "color=c=red@0.8:size=120x60,format=rgba", "-frames:v", "1", logo)

	p := model.Profile{Mode: model.ModeLogo, Preset: "ultrafast", FrameRate: 25, KeyframeFrames: 50, LowLatency: true,
		Deinterlace: true, VideoProfile: "main",
		Video: []model.VideoEncoder{{Codec: "libx264", Width: 1280, Height: 720, RC: "cbr", BitrateKbps: 2200},
			{Codec: "libx264", Width: 640, Height: 360, RC: "cbr", BitrateKbps: 800}},
		Overlay:     &model.Overlay{Image: logo, X: "W-w-24", Y: "24", Opacity: 0.8},
		OverlayText: &model.OverlayText{Text: "CM", X: 100, Y: 100},
		Delogo:      &model.Rect{X: 10, Y: 10, W: 50, H: 30},
		Audio:       []model.AudioEncoder{{Codec: "aac", BitrateKbps: 128}}, AudioChannels: 2, AudioSampleRate: 44100}
	s := model.Stream{ID: 7, Sources: []string{mpts}, Program: 101, RateEmulation: true,
		ServiceID: 7, ServiceName: "TEST", Provider: "Me",
		Outputs: []model.Output{
			{Type: model.OutUDP, URL: "udp://127.0.0.1:45000", Variant: 0},
			{Type: model.OutHTTPTS, Variant: -1},
			{Type: model.OutHLS, Variant: -1},
			{Type: model.OutHLSFMP4, Variant: -1},
			{Type: model.OutDASH, Variant: -1},
			{Type: model.OutMSS, Variant: -1},
			{Type: model.OutFile, Variant: 0},
			{Type: model.OutRTMP, URL: "rtmp://127.0.0.1:1/live/x", Variant: 1}, // nobody listening: must not stop the rest
			{Type: model.OutJPEG, Seconds: 2},
		}}
	env := Env{WorkDir: dir, FontFile: "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf"}
	plan, err := Build(s, p, -1, 0, env)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range plan.Dirs {
		os.MkdirAll(d, 0o755)
	}
	for f, c := range plan.Files {
		os.MkdirAll(filepath.Dir(f), 0o755)
		os.WriteFile(f, []byte(c), 0o644)
	}
	// remove_at_exit would delete DASH/MSS at the end; keep them for the check
	args := make([]string, len(plan.Args))
	for i, a := range plan.Args {
		args[i] = strings.ReplaceAll(a, ":remove_at_exit=1", "")
	}
	out, _ := exec.Command("ffmpeg", args...).CombinedOutput()
	base := filepath.Join(dir, "stream", "7")
	for _, f := range []string{"index.m3u8", "0/index.m3u8", "1/index.m3u8", "2/index.m3u8",
		"fmp4/index.m3u8", "dash/manifest.mpd", "mss/Manifest", "preview.jpg"} {
		if _, err := os.Stat(filepath.Join(base, f)); err != nil {
			t.Errorf("missing %s\n%s", f, out)
		}
	}
	recs, _ := filepath.Glob(filepath.Join(dir, "rec", "7", "*.ts"))
	if len(recs) == 0 {
		t.Errorf("no recording\n%s", out)
	}
	m, _ := os.ReadFile(filepath.Join(base, "index.m3u8"))
	if !strings.Contains(string(m), "1280x720") || !strings.Contains(string(m), "640x360") {
		t.Errorf("master playlist lacks variants:\n%s", m)
	}
	t.Logf("ffmpeg log:\n%s", out)
}

func run(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("ffmpeg", append([]string{"-hide_banner", "-loglevel", "error", "-y"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
