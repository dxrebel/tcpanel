package ffcmd

import (
	"strings"
	"testing"

	"tcpanel/internal/model"
)

func TestCPUDecodeGPUFilters(t *testing.T) {
	p := model.Profile{Mode: model.ModeTranscode, Deinterlace: true,
		Video: []model.VideoEncoder{{Codec: "h264_nvenc", Width: 1280, Height: 720, RC: "cbr", BitrateKbps: 2200}},
		Audio: []model.AudioEncoder{{Codec: "aac", BitrateKbps: 128}}}
	s := model.Stream{ID: 4, Sources: []string{"http://x/a1hl?ts"}, Outputs: []model.Output{{Type: model.OutHTTPTS}}}

	gpuDec, err := Build(s, p, 0, 0, Env{WorkDir: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	g := strings.Join(gpuDec.Args, " ")
	if !strings.Contains(g, "-hwaccel cuda") || !strings.Contains(g, "[0:v:0]yadif_cuda") {
		t.Fatalf("auto should decode on GPU: %s", g)
	}

	s.Decoder = "cpu"
	cpuDec, err := Build(s, p, 0, 0, Env{WorkDir: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	c := strings.Join(cpuDec.Args, " ")
	if strings.Contains(c, "-hwaccel") {
		t.Fatalf("cpu decoder must not use -hwaccel: %s", c)
	}
	for _, want := range []string{"-init_hw_device cuda=gpu:0", "-filter_hw_device gpu", "[0:v:0]format=nv12,hwupload_cuda,yadif_cuda", "scale_cuda=1280:720", "h264_nvenc"} {
		if !strings.Contains(c, want) {
			t.Fatalf("missing %q in %s", want, c)
		}
	}
}
