package ffcmd

import (
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// Caps says what the FFmpeg binary can do (checked once at start).
type Caps struct {
	Path        string `json:"path"`
	Found       bool   `json:"found"`
	Version     string `json:"version"`
	NVENC       bool   `json:"nvenc"`        // h264_nvenc
	HEVCNVENC   bool   `json:"hevc_nvenc"`   // hevc_nvenc
	CUDAFilters bool   `json:"cuda_filters"` // scale_cuda + overlay_cuda + yadif_cuda
	FDKAAC      bool   `json:"libfdk_aac"`
	Drawtext    bool   `json:"drawtext"` // overlay text (needs libfreetype + libharfbuzz)
	Delogo      bool   `json:"delogo"`
	StatsPeriod bool   `json:"stats_period"` // -stats_period (FFmpeg >= 4.3)
	Problem     string `json:"problem,omitempty"`
}

var (
	capsMu sync.Mutex
	caps   = map[string]Caps{}
)

// Probe runs "ffmpeg -version / -encoders / -filters" once per path.
func Probe(path string) Caps {
	capsMu.Lock()
	defer capsMu.Unlock()
	if c, ok := caps[path]; ok {
		return c
	}
	c := Caps{Path: path}
	v, err := exec.Command(path, "-hide_banner", "-version").Output()
	if err != nil {
		c.Problem = "FFmpeg not found at " + path + ". Run deploy/build-ffmpeg-ubuntu20.sh on the server."
		caps[path] = c
		return c
	}
	c.Found = true
	c.Version = strings.TrimSpace(strings.SplitN(string(v), "\n", 2)[0])
	c.StatsPeriod = ffmpegHasStatsPeriod(c.Version)
	enc, _ := exec.Command(path, "-hide_banner", "-encoders").Output()
	fil, _ := exec.Command(path, "-hide_banner", "-filters").Output()
	e, f := string(enc), string(fil)
	c.NVENC = strings.Contains(e, " h264_nvenc ")
	c.HEVCNVENC = strings.Contains(e, " hevc_nvenc ")
	c.FDKAAC = strings.Contains(e, " libfdk_aac ")
	c.Drawtext = strings.Contains(f, " drawtext ")
	c.Delogo = strings.Contains(f, " delogo ")
	c.CUDAFilters = strings.Contains(f, " scale_cuda ") && strings.Contains(f, " overlay_cuda ") && strings.Contains(f, " yadif_cuda ")
	switch {
	case !c.NVENC:
		c.Problem = "This FFmpeg has no NVENC (h264_nvenc). GPU channels run on the CPU. Build ours with deploy/build-ffmpeg-ubuntu20.sh."
	case !c.CUDAFilters:
		c.Problem = "This FFmpeg has NVENC but no CUDA filters (scale_cuda, overlay_cuda, yadif_cuda). GPU channels run on the CPU. Build ours with deploy/build-ffmpeg-ubuntu20.sh."
	case !c.Drawtext:
		c.Problem = "This FFmpeg has no drawtext filter, so 'Overlay text' is skipped (channels still run). Rebuild FFmpeg with libharfbuzz (see deploy/build-ffmpeg-ubuntu20.sh)."
	}
	caps[path] = c
	return c
}

// GPUUsable is true when FFmpeg can do the full GPU path.
func (c Caps) GPUUsable() bool { return c.Found && c.NVENC && c.CUDAFilters }

// ffmpegHasStatsPeriod returns true if the version supports -stats_period
// (added in FFmpeg 4.3). Unparseable/git builds are treated as modern.
func ffmpegHasStatsPeriod(ver string) bool {
	m := regexp.MustCompile(`version\s+n?(\d+)\.(\d+)`).FindStringSubmatch(ver)
	if m == nil {
		return true // git/custom build: assume recent
	}
	maj, _ := strconv.Atoi(m[1])
	min, _ := strconv.Atoi(m[2])
	return maj > 4 || (maj == 4 && min >= 3)
}
