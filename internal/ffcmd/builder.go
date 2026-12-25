// Package ffcmd turns a Stream + Profile into an FFmpeg argument list.
//
// Rules:
//   - The result is always []string passed straight to exec, never a shell
//     string, so no value can inject a command.
//   - The video is decoded and encoded once. One "tee" output then sends the
//     same encoded packets to every target (UDP, HLS, DASH, SRT, RTMP ...).
//   - Free text (overlay text) is written to a file and read by drawtext,
//     so it never has to be escaped inside the filter graph.
package ffcmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tcpanel/internal/model"
)

// Env describes the machine the agent runs on.
type Env struct {
	WorkDir    string // e.g. /var/lib/tcpanel (HLS, DASH, MSS, JPEG land here)
	FontFile   string // used by overlay text
	HTTPTSBase int    // first local UDP port for HTTP-TS fan-out (default 30000)
	// UDPIn, when set, turns a resolved UDP input (udp://@host:port?...) and
	// card IP into a local relay URL, so many channels can share one input.
	// program > 0 asks the relay to hand back a clean single-program TS (SPTS)
	// for that program only (Astra #pnr style); 0 forwards the whole input.
	UDPIn func(resolved, nicIP string, program int) (string, error)
	// DVBIn turns dvb://<adapter id> into a local relay URL (tunes on first use).
	DVBIn func(src string) (string, error)
	// StatsPeriod is true when this ffmpeg supports -stats_period (>= 4.3).
	StatsPeriod bool
}

// Plan is what the supervisor needs to start one channel.
type Plan struct {
	Args  []string          // arguments after "ffmpeg"
	Files map[string]string // files to write before start (path -> content)
	Dirs  []string          // folders to create before start
	GPU   int               // -1 = CPU
}

// HTTPTSPort is the loopback port FFmpeg sends variant v of stream id to; the
// agent reads it and serves /stream/<id>/index.ts (or /<v>/index.ts).
func HTTPTSPort(env Env, id, variant int) int {
	base := env.HTTPTSBase
	if base == 0 {
		base = 30000
	}
	return base + id*16 + variant
}

var (
	safeExpr = regexp.MustCompile(`^[A-Za-z0-9_+\-*/(). ]*$`)
	safeWord = regexp.MustCompile(`^[A-Za-z0-9_.:\-]*$`)
	mapSpec  = regexp.MustCompile(`^(v|a|s)(:best|:[0-9]+)?\??$`)
)

var serviceTypes = map[string]bool{"": true, "digital_tv": true, "digital_radio": true,
	"teletext": true, "advanced_codec_digital_radio": true, "mpeg2_digital_hdtv": true,
	"advanced_codec_digital_sdtv": true, "advanced_codec_digital_hdtv": true, "hevc_digital_hdtv": true}

// x264 preset names -> NVENC p1 (fastest) .. p7 (best).
var nvPreset = map[string]string{"ultrafast": "p1", "superfast": "p2", "veryfast": "p2",
	"faster": "p3", "fast": "p4", "medium": "p5", "slow": "p6", "slower": "p7", "veryslow": "p7"}

// NVENC p1..p7 -> x264 names, for channels that run on the CPU.
var x264Preset = map[string]string{"p1": "ultrafast", "p2": "superfast", "p3": "veryfast",
	"p4": "faster", "p5": "fast", "p6": "medium", "p7": "slow"}

func isNVENC(c string) bool { return strings.HasSuffix(c, "_nvenc") }

// hlsFlags returns the hls_flags for this ffmpeg. Older ffmpeg (no -stats_period,
// i.e. < 4.3) rejects independent_segments / temp_file, so use only
// delete_segments there.
func hlsFlags(modern bool, extra string) string {
	f := "delete_segments"
	if modern {
		f += "+independent_segments+temp_file"
	}
	if extra != "" {
		f += "+" + extra
	}
	return f
}

// chosenAudioPID returns the audio PID to carry: the AudioTrack-th (1-based)
// audio of the program, or the first.
func chosenAudioPID(s model.Stream) int {
	if len(s.AudioPIDs) == 0 {
		return 0
	}
	i := s.AudioTrack - 1
	if i < 0 || i >= len(s.AudioPIDs) {
		i = 0
	}
	return s.AudioPIDs[i]
}

// copyByPID reports whether this stream is copied by PID (one video + one
// audio already selected at -map), so the tee selects must not re-filter audio.
func copyByPID(s model.Stream) bool {
	return s.Mode == model.ModeCopy && s.VideoMap == "" && s.AudioMap == "" && s.SubtitleMap == "" && s.VideoPID > 0
}

// Build makes the FFmpeg arguments. sourceIdx picks URL #1, #2 ... (failover).
func Build(s model.Stream, p model.Profile, gpu int, sourceIdx int, env Env) (*Plan, error) {
	if err := validate(s, p); err != nil {
		return nil, err
	}
	if sourceIdx < 0 || sourceIdx >= len(s.Sources) {
		return nil, errors.New("no source URL")
	}
	mode := p.Mode
	if mode == "" {
		mode = model.ModeCopy
	}
	transcode := mode == model.ModeTranscode || mode == model.ModeLogo
	if !transcode {
		gpu = -1
	}
	nv := 1
	if transcode {
		nv = len(p.Video)
		if nv == 0 {
			return nil, errors.New("transcode mode needs at least one video encoder")
		}
		// no GPU for this channel: use the CPU encoder of the same codec
		p.Video = append([]model.VideoEncoder(nil), p.Video...)
		for i, v := range p.Video {
			if gpu < 0 && v.Codec == "h264_nvenc" {
				p.Video[i].Codec = "libx264"
			} else if gpu < 0 && v.Codec == "hevc_nvenc" {
				p.Video[i].Codec = "libx265"
			} else if gpu >= 0 && v.Codec == "libx264" {
				p.Video[i].Codec = "h264_nvenc"
			} else if gpu >= 0 && v.Codec == "libx265" {
				p.Video[i].Codec = "hevc_nvenc"
			}
		}
		switch p.Speed {
		case "low_latency":
			p.Preset, p.LowLatency = "p2", true
		case "balanced":
			p.Preset, p.LowLatency = "p4", true
		case "quality":
			p.Preset, p.LowLatency = "p6", false
		}
	}
	base := filepath.Join(env.WorkDir, "stream", strconv.Itoa(s.ID))
	plan := &Plan{Files: map[string]string{}, GPU: gpu, Dirs: []string{base,
		filepath.Join(base, "dash"), filepath.Join(base, "fmp4"), filepath.Join(base, "mss"), filepath.Join(base, "timeshift"),
		filepath.Join(env.WorkDir, "rec", strconv.Itoa(s.ID))}}
	a := []string{"-hide_banner", "-nostdin", "-y", "-loglevel", "info",
		"-nostats", "-progress", "pipe:1"}
	if env.StatsPeriod {
		a = append(a, "-stats_period", "5") // older ffmpeg (<4.3) does not know this option
	}

	// ---------- input ----------
	if len(s.FormatFlags) > 0 {
		a = append(a, "-fflags", "+"+strings.Join(s.FormatFlags, "+"))
	}
	if s.RateEmulation {
		a = append(a, "-re")
	}
	if gpu >= 0 {
		a = append(a, "-init_hw_device", fmt.Sprintf("cuda=gpu:%d", gpu), "-filter_hw_device", "gpu")
		if s.Decoder != "cpu" { // decode on the GPU (NVDEC); "cpu" decodes on the CPU and uploads once
			// one decoder thread: NVDEC needs no frame threads, and 16 threads
			// ask for more than its 32 decode surfaces (cuvidCreateDecoder fails)
			a = append(a, "-threads", "1", "-hwaccel", "cuda", "-hwaccel_device", "gpu",
				"-hwaccel_output_format", "cuda", "-extra_hw_frames", "4")
		}
	}
	src, inOpts, progFiltered, err := inputURL(s.Sources[sourceIdx], s.InputNIC, s.Program, s.InputOpts, env.UDPIn, env.DVBIn)
	if err != nil {
		return nil, err
	}
	if s.ITSScale > 0 && s.ITSScale != 1 { // re-time a feed whose PTS run fast
		a = append(a, "-itsscale", strconv.FormatFloat(s.ITSScale, 'g', 6, 64))
	}
	a = append(a, inOpts...)
	a = append(a, "-i", src)
	logoIn := -1
	if transcode && p.Overlay != nil && p.Overlay.Image != "" {
		if _, err := os.Stat(p.Overlay.Image); err != nil {
			return nil, fmt.Errorf("logo file %s not found: upload the logo on the Profiles page and pick it again", p.Overlay.Image)
		}
		a = append(a, "-i", p.Overlay.Image)
		logoIn = 1
	}

	// ---------- stream selection ----------
	// When the relay already handed us a clean single-program TS (progFiltered),
	// the input has one program, so plain global specifiers (0:v:0, 0:a:N) pick
	// the right streams. We ignore s.Program for mapping to avoid 0:p:N quirks.
	selProg := s.Program
	if progFiltered {
		selProg = 0
	}
	audMap := orDefault(s.AudioMap, "a:0")
	if progFiltered && s.AudioMap == "" && s.AudioTrack > 0 {
		audMap = fmt.Sprintf("a:%d", s.AudioTrack-1) // pick the chosen audio of the SPTS
	}
	vSel := specFor(selProg, orDefault(s.VideoMap, "v:0"))
	aSel := specFor(selProg, audMap)
	sSel := ""
	if p.SubtitleCopy && s.SubtitleMap != "" {
		sSel = specFor(s.Program, s.SubtitleMap)
	}

	// JPEG thumbnail needs decoded frames; find it first.
	var jpeg *model.Output
	for i := range s.Outputs {
		if s.Outputs[i].Type == model.OutJPEG {
			jpeg = &s.Outputs[i]
		}
	}

	// ---------- filter graph ----------
	var graph []string
	vLabels := make([]string, nv)
	thumbLabel := ""
	if transcode {
		g, labels, thumb := videoGraph(s, p, gpu, vSel, logoIn, jpeg != nil, plan, env)
		graph = append(graph, g...)
		vLabels = labels
		thumbLabel = thumb
	} else if jpeg != nil {
		// copy / audio modes: decode on CPU only for the thumbnail
		graph = append(graph, fmt.Sprintf("[%s]fps=1/%d,scale=480:-2[thumb]", strings.TrimSuffix(vSel, "?"), secs(jpeg.Seconds, 10)))
		thumbLabel = "[thumb]"
	}
	if len(graph) > 0 {
		a = append(a, "-filter_complex", strings.Join(graph, ";"))
	}

	// ---------- maps + codecs for the tee output ----------
	// For a plain copy of one program of an MPTS, map the WHOLE program
	// (0:p:N) instead of 0:p:N:v:0 + 0:p:N:a:0. Older ffmpeg mis-handles the
	// per-type program specifier (it mapped every video of the program and
	// dropped the audio -> "2 videos, no audio"); 0:p:N works everywhere and
	// the per-output tee select trims it to one video + audio.
	// progFiltered already gave us a one-program SPTS, so no PID/program trimming
	// is needed here; map v:0 + the chosen audio directly (the default case).
	defaultMaps := s.VideoMap == "" && s.AudioMap == "" && s.SubtitleMap == ""
	byPID := !progFiltered && !transcode && mode == model.ModeCopy && defaultMaps && s.VideoPID > 0
	wholeCopy := !progFiltered && !transcode && mode == model.ModeCopy && s.Program > 0 && defaultMaps && !byPID
	switch {
	case transcode:
		for _, l := range vLabels {
			a = append(a, "-map", l)
		}
		a = append(a, "-map", aSel+optional(aSel))
	case byPID:
		// map exactly one video + the chosen audio by their PID (works on every
		// ffmpeg; avoids extra video PIDs that caused 2x speed and A/V drift)
		a = append(a, "-map", fmt.Sprintf("0:#0x%x", s.VideoPID))
		if ap := chosenAudioPID(s); ap > 0 {
			a = append(a, "-map", fmt.Sprintf("0:#0x%x?", ap))
		}
	case wholeCopy:
		a = append(a, "-map", fmt.Sprintf("0:p:%d", s.Program))
	default:
		a = append(a, "-map", vSel)
		a = append(a, "-map", aSel+optional(aSel))
		if sSel != "" {
			a = append(a, "-map", sSel+optional(sSel))
		}
	}

	if transcode {
		for i, v := range p.Video {
			a = append(a, videoCodecArgs(i, v, p)...)
		}
		if p.FrameRate > 0 {
			a = append(a, "-r", strconv.Itoa(p.FrameRate))
		}
		if p.VideoSync != "" && p.VideoSync != "auto" {
			a = append(a, "-fps_mode", p.VideoSync)
		}
		if p.AspectRatio != "" && p.AspectRatio != "auto" {
			a = append(a, "-aspect", p.AspectRatio)
		}
		for _, kv := range [][2]string{{"-color_range", s.ColorRange}, {"-colorspace", s.ColorSpace},
			{"-color_primaries", s.ColorPrim}, {"-color_trc", s.ColorTRC}} {
			if kv[1] != "" {
				a = append(a, kv[0], kv[1])
			}
		}
	} else {
		a = append(a, "-c:v", "copy")
	}

	if mode == model.ModeCopy || len(p.Audio) == 0 {
		a = append(a, "-c:a", "copy")
	} else {
		// with one source track and several encoders, map the track again per encoder
		for j := 1; j < len(p.Audio); j++ {
			a = append(a, "-map", aSel+optional(aSel))
		}
		for j, ae := range p.Audio {
			a = append(a, fmt.Sprintf("-c:a:%d", j), ae.Codec)
			if ae.Codec != "copy" && ae.BitrateKbps > 0 {
				a = append(a, fmt.Sprintf("-b:a:%d", j), fmt.Sprintf("%dk", ae.BitrateKbps))
			}
		}
		if p.AudioChannels > 0 {
			a = append(a, "-ac", strconv.Itoa(p.AudioChannels))
		}
		if p.AudioSampleRate > 0 {
			a = append(a, "-ar", strconv.Itoa(p.AudioSampleRate))
		}
		if p.AudioVolume > 0 && p.AudioVolume != 1 {
			a = append(a, "-af", "volume="+strconv.FormatFloat(p.AudioVolume, 'f', 2, 64))
		}
	}
	if sSel != "" {
		a = append(a, "-c:s", "copy")
	}

	// service info (goes into every MPEG-TS target)
	if s.ServiceName != "" {
		a = append(a, "-metadata", "service_name="+s.ServiceName)
	}
	if s.Provider != "" {
		a = append(a, "-metadata", "service_provider="+s.Provider)
	}
	a = append(a, "-max_muxing_queue_size", "2048")

	slaves, err := teeSlaves(s, nv, sSel != "", firstAudio(p, mode), progFiltered, env)
	if err != nil {
		return nil, err
	}
	if len(slaves) == 0 && jpeg == nil {
		return nil, errors.New("stream has no outputs")
	}
	if len(slaves) > 0 {
		a = append(a, "-f", "tee", strings.Join(slaves, "|"))
	}

	// ---------- JPEG thumbnail (own small output) ----------
	if jpeg != nil && thumbLabel != "" {
		path := filepath.Join(env.WorkDir, "stream", strconv.Itoa(s.ID), "preview.jpg")
		a = append(a, "-map", thumbLabel, "-c:v", "mjpeg", "-q:v", "5",
			"-f", "image2", "-update", "1", path)
	}
	plan.Args = a
	return plan, nil
}

// ---------------------------------------------------------------- helpers

func orDefault(v, d string) string {
	if v == "" || v == "v:best" {
		return d
	}
	return v
}

func optional(spec string) string {
	if strings.HasSuffix(spec, "?") {
		return ""
	}
	return "?"
}

func secs(v, d int) int {
	if v <= 0 {
		return d
	}
	return v
}

// specFor turns "a:1" into "0:a:1", or "0:p:101:a:1" for one MPTS program.
func specFor(program int, m string) string {
	if program > 0 {
		return fmt.Sprintf("0:p:%d:%s", program, m)
	}
	return "0:" + m
}

func inputURL(src, nic string, program int, io *model.InputOptions, udpIn func(string, string, int) (string, error), dvbIn func(string) (string, error)) (string, []string, bool, error) {
	var opts []string
	filtered := false
	low := strings.ToLower(src)
	switch {
	case strings.HasPrefix(low, "udp://"), strings.HasPrefix(low, "rtp://"):
		u, nicIP, err := ResolveUDP(src, nic, 15) // no packets for 15 s = FFmpeg stops with a clear error
		if err != nil {
			return "", nil, false, err
		}
		if udpIn != nil {
			if u, err = udpIn(u, nicIP, program); err != nil {
				return "", nil, false, err
			}
			filtered = program > 0 // the relay hands back a clean single-program TS
		}
		src = u
		opts = append(opts, "-analyzeduration", "3000000", "-probesize", "5000000")
	case strings.HasPrefix(low, "http://"), strings.HasPrefix(low, "https://"):
		timeout := 10
		if io != nil && io.TimeoutSec > 0 {
			timeout = io.TimeoutSec
		}
		opts = append(opts, "-reconnect", "1", "-reconnect_streamed", "1",
			"-reconnect_on_network_error", "1", "-reconnect_delay_max", "5", "-rw_timeout", strconv.Itoa(timeout*1000000))
		if io != nil {
			if io.UserAgent != "" {
				opts = append(opts, "-user_agent", io.UserAgent)
			}
			if h := strings.TrimSpace(io.Headers); h != "" {
				var lines []string
				for _, l := range strings.Split(h, "\n") {
					if l = strings.TrimSpace(l); l != "" {
						lines = append(lines, l)
					}
				}
				opts = append(opts, "-headers", strings.Join(lines, "\r\n")+"\r\n")
			}
			if io.Proxy != "" {
				opts = append(opts, "-http_proxy", io.Proxy)
			}
		}
	case strings.HasPrefix(low, "dvb://"):
		if _, err := strconv.Atoi(strings.TrimPrefix(low, "dvb://")); err != nil {
			return "", nil, false, fmt.Errorf("DVB input must look like dvb://<adapter id>, got %q", src)
		}
		if dvbIn != nil {
			u, err := dvbIn(src)
			if err != nil {
				return "", nil, false, err
			}
			src = u
		} else {
			src = "udp://@127.0.0.1:<tuner>?fifo_size=1000000&overrun_nonfatal=1&timeout=15000000" // preview
		}
		opts = append(opts, "-analyzeduration", "3000000", "-probesize", "5000000")
	case strings.HasPrefix(low, "rtsp://"), strings.HasPrefix(low, "rtsps://"):
		opts = append(opts, "-rtsp_transport", "tcp", "-timeout", "10000000")
	case strings.HasPrefix(low, "decklink:"):
		opts = append(opts, "-f", "decklink")
		src = strings.TrimPrefix(src, "decklink:")
	case strings.HasPrefix(low, "/dev/video"):
		opts = append(opts, "-f", "v4l2")
	}
	return src, opts, filtered, nil
}

// xaccelPos converts XAccel/overlay style W-w into overlay_cuda names.
func xaccelPos(e string, gpu bool) string {
	if e == "" {
		return "0"
	}
	if !gpu {
		return e // CPU overlay understands W,w,H,h directly
	}
	r := strings.NewReplacer("W", "main_w", "H", "main_h", "w", "overlay_w", "h", "overlay_h")
	return r.Replace(e)
}

func videoGraph(s model.Stream, p model.Profile, gpu int, vSel string, logoIn int,
	thumb bool, plan *Plan, env Env) ([]string, []string, string) {

	onGPU := gpu >= 0
	cpuDecode := onGPU && s.Decoder == "cpu"
	var g []string
	chain := []string{}
	if p.Deinterlace && !cpuDecode {
		if onGPU {
			chain = append(chain, "yadif_cuda=mode=0:deint=interlaced")
		} else {
			chain = append(chain, "yadif=mode=0:deint=interlaced")
		}
	}
	// delogo and drawtext only exist on CPU: step down and back up if needed
	cpuSteps := []string{}
	if d := p.Delogo; d != nil && d.W > 0 && d.H > 0 {
		cpuSteps = append(cpuSteps, fmt.Sprintf("delogo=x=%d:y=%d:w=%d:h=%d", d.X, d.Y, d.W, d.H))
	}
	if t := p.OverlayText; t != nil && t.Text != "" {
		txt := filepath.Join(env.WorkDir, "stream", strconv.Itoa(s.ID), "overlay.txt")
		plan.Files[txt] = t.Text
		fs := t.FontSize
		if fs == 0 {
			fs = 28
		}
		col := t.Color
		if col == "" {
			col = "white"
		}
		x, y := strconv.Itoa(t.X), strconv.Itoa(t.Y)
		switch t.Pos { // tw/th = text size, w/h = video size
		case "tl":
			x, y = "24", "24"
		case "tr":
			x, y = "w-tw-24", "24"
		case "bl":
			x, y = "24", "h-th-24"
		case "br":
			x, y = "w-tw-24", "h-th-24"
		case "tc":
			x, y = "(w-tw)/2", "24"
		case "bc":
			x, y = "(w-tw)/2", "h-th-24"
		}
		box := ""
		if t.Box {
			box = ":box=1:boxcolor=black@0.5:boxborderw=10"
		}
		// reload=25: the text file is read again every 25 frames, so the panel
		// can change the text without restarting the channel
		cpuSteps = append(cpuSteps, fmt.Sprintf("drawtext=fontfile=%s:textfile=%s:reload=25:x=%s:y=%s:fontsize=%d:fontcolor=%s:borderw=2%s",
			env.FontFile, txt, x, y, fs, col, box))
	}
	if cpuDecode {
		// frames come from the CPU decoder: CPU-only filters first, then one upload
		chain = append(chain, cpuSteps...)
		chain = append(chain, "format=nv12", "hwupload_cuda")
		if p.Deinterlace {
			chain = append(chain, "yadif_cuda=mode=0:deint=interlaced")
		}
	} else if len(cpuSteps) > 0 {
		if onGPU {
			chain = append(chain, "hwdownload", "format=nv12")
			chain = append(chain, cpuSteps...)
			chain = append(chain, "hwupload_cuda")
		} else {
			chain = append(chain, cpuSteps...)
		}
	}
	in := "[" + strings.TrimSuffix(vSel, "?") + "]"
	cur := in
	if len(chain) > 0 {
		g = append(g, in+strings.Join(chain, ",")+"[pre]")
		cur = "[pre]"
	}
	n := len(p.Video)
	perVariant := false // logo scaled to each variant (needs known widths)
	if logoIn > 0 && p.Overlay.SizePct > 0 {
		perVariant = true
		for _, v := range p.Video {
			if v.Width <= 0 {
				perVariant = false
			}
		}
	}
	if logoIn > 0 && !perVariant {
		o := p.Overlay
		op := o.Opacity
		if op <= 0 || op > 1 {
			op = 1
		}
		x, y := xaccelPos(o.X, onGPU), xaccelPos(o.Y, onGPU)
		if onGPU {
			g = append(g, fmt.Sprintf("[%d:v]format=rgba,colorchannelmixer=aa=%.2f,format=yuva420p,hwupload_cuda[lg]", logoIn, op))
			g = append(g, fmt.Sprintf("%s[lg]overlay_cuda=x=%s:y=%s[ov]", cur, x, y))
		} else {
			g = append(g, fmt.Sprintf("[%d:v]format=rgba,colorchannelmixer=aa=%.2f[lg]", logoIn, op))
			g = append(g, fmt.Sprintf("%s[lg]overlay=x=%s:y=%s[ov]", cur, x, y))
		}
		cur = "[ov]"
	}
	branches := n
	if thumb {
		branches++
	}
	outs := make([]string, branches)
	for i := range outs {
		outs[i] = fmt.Sprintf("[s%d]", i)
	}
	g = append(g, fmt.Sprintf("%ssplit=%d%s", cur, branches, strings.Join(outs, "")))

	labels := make([]string, n)
	for i, v := range p.Video {
		lab := fmt.Sprintf("[v%d]", i)
		var f []string
		if onGPU {
			sc := ""
			if v.Width > 0 && v.Height > 0 {
				sc = fmt.Sprintf("scale_cuda=%d:%d", v.Width, v.Height)
			}
			if p.PixelFormat != "" && p.PixelFormat != "auto" {
				if sc == "" {
					sc = "scale_cuda=format=" + p.PixelFormat
				} else {
					sc += ":format=" + p.PixelFormat
				}
			}
			if sc != "" {
				f = append(f, sc)
			}
		} else {
			if v.Width > 0 && v.Height > 0 {
				f = append(f, fmt.Sprintf("scale=%d:%d", v.Width, v.Height))
			}
			if p.PixelFormat != "" && p.PixelFormat != "auto" {
				f = append(f, "format="+p.PixelFormat)
			}
		}
		if len(f) == 0 {
			f = []string{"null"}
		}
		if perVariant {
			g = append(g, fmt.Sprintf("[s%d]%s[b%d]", i, strings.Join(f, ","), i))
			lw := v.Width * p.Overlay.SizePct / 100
			if lw < 2 {
				lw = 2
			}
			x, y := xaccelPos(p.Overlay.X, onGPU), xaccelPos(p.Overlay.Y, onGPU)
			if onGPU {
				g = append(g, fmt.Sprintf("[l%d]scale=%d:-2,format=yuva420p,hwupload_cuda[lg%d]", i, lw, i))
				g = append(g, fmt.Sprintf("[b%d][lg%d]overlay_cuda=x=%s:y=%s%s", i, i, x, y, lab))
			} else {
				g = append(g, fmt.Sprintf("[l%d]scale=%d:-2[lg%d]", i, lw, i))
				g = append(g, fmt.Sprintf("[b%d][lg%d]overlay=x=%s:y=%s%s", i, i, x, y, lab))
			}
		} else {
			g = append(g, fmt.Sprintf("[s%d]%s%s", i, strings.Join(f, ","), lab))
		}
		labels[i] = lab
	}
	if perVariant {
		op := p.Overlay.Opacity
		if op <= 0 || op > 1 {
			op = 1
		}
		ls := make([]string, n)
		for i := range ls {
			ls[i] = fmt.Sprintf("[l%d]", i)
		}
		g = append(g, fmt.Sprintf("[%d:v]format=rgba,colorchannelmixer=aa=%.2f,split=%d%s", logoIn, op, n, strings.Join(ls, "")))
	}
	thumbLabel := ""
	if thumb {
		var jo *model.Output
		for i := range s.Outputs {
			if s.Outputs[i].Type == model.OutJPEG {
				jo = &s.Outputs[i]
			}
		}
		every := secs(jo.Seconds, 10)
		if onGPU {
			g = append(g, fmt.Sprintf("[s%d]fps=1/%d,scale_cuda=480:270,hwdownload,format=nv12[thumb]", n, every))
		} else {
			g = append(g, fmt.Sprintf("[s%d]fps=1/%d,scale=480:-2[thumb]", n, every))
		}
		thumbLabel = "[thumb]"
	}
	return g, labels, thumbLabel
}

func videoCodecArgs(i int, v model.VideoEncoder, p model.Profile) []string {
	k := strconv.Itoa(i)
	a := []string{"-c:v:" + k, v.Codec}
	if v.Codec == "copy" {
		return a
	}
	br := v.BitrateKbps
	rc := strings.ToLower(v.RC)
	if isNVENC(v.Codec) {
		pr := p.Preset
		if mapped, ok := nvPreset[pr]; ok {
			pr = mapped
		}
		if pr == "" {
			pr = "p3"
		}
		a = append(a, "-preset:v:"+k, pr)
		if p.LowLatency {
			a = append(a, "-tune:v:"+k, "ll", "-bf:v:"+k, "0", "-zerolatency:v:"+k, "1")
		}
		switch rc {
		case "vbr":
			a = append(a, "-rc:v:"+k, "vbr")
		case "cq":
			a = append(a, "-rc:v:"+k, "vbr", "-cq:v:"+k, strconv.Itoa(v.CQ))
		default:
			a = append(a, "-rc:v:"+k, "cbr")
		}
	} else { // libx264 / libx265
		pr := p.Preset
		if x, ok := x264Preset[pr]; ok {
			pr = x
		}
		if pr != "" {
			a = append(a, "-preset:v:"+k, pr)
		}
		if p.LowLatency {
			a = append(a, "-tune:v:"+k, "zerolatency")
		}
		if rc == "cq" {
			a = append(a, "-crf:v:"+k, strconv.Itoa(v.CQ))
		}
	}
	if br > 0 && rc != "cq" {
		a = append(a, "-b:v:"+k, fmt.Sprintf("%dk", br), "-maxrate:v:"+k, fmt.Sprintf("%dk", br))
		buf := br * 2
		if p.LowLatency {
			buf = br
		}
		a = append(a, "-bufsize:v:"+k, fmt.Sprintf("%dk", buf))
	}
	if p.KeyframeFrames > 0 {
		a = append(a, "-g:v:"+k, strconv.Itoa(p.KeyframeFrames), "-keyint_min:v:"+k, strconv.Itoa(p.KeyframeFrames))
	}
	if p.VideoProfile != "" && p.VideoProfile != "auto" {
		a = append(a, "-profile:v:"+k, strings.ToLower(p.VideoProfile))
	}
	if p.VideoLevel != "" && p.VideoLevel != "auto" {
		a = append(a, "-level:v:"+k, p.VideoLevel)
	}
	return a
}

// teeSlaves builds the "[options]target" list for the tee muxer.
func teeSlaves(s model.Stream, nv int, subs bool, audioCodec string, progFiltered bool, env Env) ([]string, error) {
	var out []string
	id := strconv.Itoa(s.ID)
	base := filepath.Join(env.WorkDir, "stream", id)
	sub := ""
	if subs {
		sub = ",s"
	}
	// audSpec: which audio the selects carry. 0 = all (TS) or first (HLS/etc);
	// 1,2,3 = only that track (1-based), to skip a silent/broken first audio.
	audSpec := func(all bool) string {
		if s.AudioTrack > 0 && !copyByPID(s) && !progFiltered {
			return fmt.Sprintf("a:%d", s.AudioTrack-1)
		}
		if all {
			return "a"
		}
		return "a:0"
	}
	sel := func(v int, tsLike bool) string {
		x := fmt.Sprintf("v:%d,%s", v, audSpec(true))
		if tsLike {
			x += sub
		}
		return `select=\'` + x + `\'`
	}
	tsOpts := func() string {
		o := "f=mpegts:onfail=ignore:mpegts_flags=+resend_headers+initial_discontinuity"
		if s.ServiceID > 0 {
			o += ":mpegts_service_id=" + strconv.Itoa(s.ServiceID)
		}
		if s.PMTStartPID > 0 {
			o += ":mpegts_pmt_start_pid=" + strconv.Itoa(s.PMTStartPID)
		}
		if s.StartPID > 0 {
			o += ":mpegts_start_pid=" + strconv.Itoa(s.StartPID)
		}
		if s.ServiceType != "" {
			o += ":mpegts_service_type=" + s.ServiceType
		}
		return o
	}
	for _, o := range s.Outputs {
		v := o.Variant
		if v >= nv {
			return nil, fmt.Errorf("output %s uses variant %d but profile has %d", o.Type, v, nv)
		}
		single := v
		if single < 0 {
			single = 0
		}
		if o.URL != "" && strings.ContainsAny(o.URL, "|[]\\'\n\r") {
			return nil, fmt.Errorf("output URL has a character that is not allowed: %q", o.URL)
		}
		switch o.Type {
		case model.OutUDP:
			u := o.URL
			sep := "?"
			if strings.Contains(u, "?") {
				sep = "&"
			}
			q := "pkt_size=1316&ttl=1"
			if o.NIC != "" {
				q += "&localaddr=" + o.NIC
			}
			out = append(out, fmt.Sprintf("[%s:%s]%s%s%s", tsOpts(), sel(single, true), u, sep, q))
		case model.OutSRT:
			if strings.Contains(o.URL, "mode=listener") {
				return nil, errors.New("SRT listener would stop the whole channel until someone connects; use mode=caller, or push RTSP to MediaMTX and let it serve SRT")
			}
			out = append(out, fmt.Sprintf("[%s:%s]%s", tsOpts(), sel(single, true), o.URL))
		case model.OutHTTPTS:
			if v < 0 { // every variant gets its own HTTP-TS feed
				for k := 0; k < nv; k++ {
					out = append(out, fmt.Sprintf("[%s:%s]udp://127.0.0.1:%d?pkt_size=1316", tsOpts(), sel(k, true), HTTPTSPort(env, s.ID, k)))
				}
			} else {
				out = append(out, fmt.Sprintf("[%s:%s]udp://127.0.0.1:%d?pkt_size=1316", tsOpts(), sel(v, true), HTTPTSPort(env, s.ID, v)))
			}
		case model.OutFile:
			dir := filepath.Join(env.WorkDir, "rec", id)
			out = append(out, fmt.Sprintf("[f=segment:onfail=ignore:segment_time=3600:segment_format=mpegts:strftime=1:reset_timestamps=1:%s]%s/%%Y%%m%%d-%%H%%M%%S.ts", sel(single, true), dir))
		case model.OutHLS, model.OutHLSFMP4:
			dir := base
			typ := ""
			if o.Type == model.OutHLSFMP4 {
				dir = filepath.Join(base, "fmp4")
				typ = ":hls_segment_type=fmp4"
			}
			hopt := fmt.Sprintf("f=hls:onfail=ignore:hls_time=%d:hls_list_size=%d:hls_flags=%s%s",
				secs(o.Seconds, 2), secs(o.List, 5), hlsFlags(env.StatsPeriod, ""), typ)
			if v < 0 && nv > 1 {
				var parts []string
				for k := 0; k < nv; k++ {
					parts = append(parts, fmt.Sprintf("v:%d,agroup:aud", k))
				}
				parts = append(parts, "a:0,agroup:aud")
				out = append(out, fmt.Sprintf("[%s:select=\\'v,a:0\\':master_pl_name=index.m3u8:var_stream_map=\\'%s\\']%s/%%v/index.m3u8",
					hopt, strings.Join(parts, " "), dir))
			} else {
				out = append(out, fmt.Sprintf("[%s:select=\\'v:%d,%s\\']%s/index.m3u8", hopt, single, audSpec(false), dir))
			}
		case model.OutDASH:
			dsel := fmt.Sprintf("v:%d,%s", single, audSpec(false))
			if v < 0 {
				dsel = "v,a:0"
			}
			out = append(out, fmt.Sprintf("[f=dash:onfail=ignore:select=\\'%s\\':seg_duration=%d:window_size=%d:extra_window_size=3:remove_at_exit=1:adaptation_sets=\\'id=0,streams=v id=1,streams=a\\']%s/dash/manifest.mpd",
				dsel, secs(o.Seconds, 2), secs(o.List, 5), base))
		case model.OutMSS:
			msel := fmt.Sprintf("v:%d,%s", single, audSpec(false))
			if v < 0 {
				msel = "v,a:0"
			}
			out = append(out, fmt.Sprintf("[f=smoothstreaming:onfail=ignore:select=\\'%s\\':window_size=5:remove_at_exit=1]%s/mss", msel, base))
		case model.OutRTMP:
			out = append(out, fmt.Sprintf("[f=flv:onfail=ignore:select=\\'v:%d,%s\\']%s", single, audSpec(false), o.URL))
		case model.OutRTSP:
			out = append(out, fmt.Sprintf("[f=rtsp:onfail=ignore:rtsp_transport=tcp:select=\\'v:%d,%s\\']%s", single, audSpec(false), o.URL))
		case model.OutIcecast:
			f := "mp3"
			if strings.Contains(audioCodec, "aac") {
				f = "adts"
			} else if audioCodec != "libmp3lame" && audioCodec != "mp3" {
				return nil, errors.New("icecast/SHOUTcast needs AAC or MP3 audio in the profile")
			}
			out = append(out, fmt.Sprintf("[f=%s:onfail=ignore:select=\\'%s\\']%s", f, audSpec(false), o.URL))
		case model.OutJPEG:
			// handled outside the tee
		default:
			return nil, fmt.Errorf("unknown output type %q", o.Type)
		}
	}
	if s.Timeshift > 0 { // rolling HLS window viewers can seek back in
		list := (s.Timeshift+1)/2 + 1
		out = append(out, fmt.Sprintf("[f=hls:onfail=ignore:hls_time=2:hls_list_size=%d:hls_flags=%s:select=\\'v:0,a:0\\']%s/timeshift/index.m3u8",
			list, hlsFlags(env.StatsPeriod, "program_date_time"), base))
	}
	return out, nil
}

func firstAudio(p model.Profile, mode model.Mode) string {
	if mode == model.ModeCopy || len(p.Audio) == 0 {
		return "copy"
	}
	return p.Audio[0].Codec
}

func validate(s model.Stream, p model.Profile) error {
	check := func(name, v string, re *regexp.Regexp) error {
		if !re.MatchString(v) {
			return fmt.Errorf("%s has characters that are not allowed: %q", name, v)
		}
		return nil
	}
	for _, src := range s.Sources {
		if strings.ContainsAny(src, "\n\r\x00") {
			return errors.New("source URL has a line break")
		}
	}
	for name, v := range map[string]string{"video_map": s.VideoMap, "audio_map": s.AudioMap, "subtitle_map": s.SubtitleMap} {
		if v != "" && !mapSpec.MatchString(v) {
			return fmt.Errorf("%s %q: use forms like v:0, a, a:1, s:0?", name, v)
		}
	}
	if io := s.InputOpts; io != nil {
		if strings.ContainsAny(io.UserAgent+io.Proxy, "\r\n\x00") || strings.ContainsAny(io.Headers, "\r\x00") {
			return errors.New("input options must not contain control characters")
		}
		if io.Proxy != "" && !strings.HasPrefix(io.Proxy, "http://") && !strings.HasPrefix(io.Proxy, "https://") {
			return errors.New("proxy must start with http:// or https://")
		}
		for _, l := range strings.Split(io.Headers, "\n") {
			if l = strings.TrimSpace(l); l != "" && !strings.Contains(l, ":") {
				return fmt.Errorf("header %q: use Key: value", l)
			}
		}
		if io.TimeoutSec < 0 || io.TimeoutSec > 300 {
			return errors.New("timeout must be 0-300 seconds")
		}
	}
	if s.Timeshift < 0 || s.Timeshift > 6*3600 {
		return errors.New("timeshift must be 0 to 21600 seconds (6 hours)")
	}
	if err := model.CheckSleep(s.Sleep); err != nil {
		return err
	}
	if !serviceTypes[s.ServiceType] {
		return fmt.Errorf("unknown service type %q", s.ServiceType)
	}
	for _, f := range s.FormatFlags {
		switch f {
		case "genpts", "igndts", "ignidx", "discardcorrupt", "nobuffer", "nofillin":
		default:
			return fmt.Errorf("format flag %q not supported", f)
		}
	}
	for name, v := range map[string]string{"input_nic": s.InputNIC, "color_range": s.ColorRange,
		"color_space": s.ColorSpace, "color_primaries": s.ColorPrim, "color_trc": s.ColorTRC,
		"preset": p.Preset, "video_profile": p.VideoProfile, "video_level": p.VideoLevel,
		"pixel_format": p.PixelFormat, "aspect_ratio": p.AspectRatio, "video_sync": p.VideoSync} {
		if err := check(name, v, safeWord); err != nil {
			return err
		}
	}
	for _, o := range s.Outputs {
		if err := check("output nic", o.NIC, safeWord); err != nil {
			return err
		}
	}
	for _, v := range p.Video {
		if err := check("video codec", v.Codec, safeWord); err != nil {
			return err
		}
	}
	for _, ae := range p.Audio {
		if err := check("audio codec", ae.Codec, safeWord); err != nil {
			return err
		}
	}
	if o := p.Overlay; o != nil {
		if err := check("overlay x", o.X, safeExpr); err != nil {
			return err
		}
		if err := check("overlay y", o.Y, safeExpr); err != nil {
			return err
		}
		if strings.ContainsAny(o.Image, ":,;[]'\\\n") {
			return errors.New("overlay image path has a character that is not allowed")
		}
	}
	if t := p.OverlayText; t != nil {
		if !regexp.MustCompile(`^(#[0-9a-fA-F]{6}|[a-z]*)$`).MatchString(t.Color) {
			return errors.New("overlay text color must be a name or #rrggbb")
		}
		switch t.Pos {
		case "", "tl", "tr", "bl", "br", "tc", "bc":
		default:
			return errors.New("overlay text position must be tl, tr, bl, br, tc or bc")
		}
		if len(t.Text) > 500 {
			return errors.New("overlay text is too long (500 characters max)")
		}
	}
	return nil
}
