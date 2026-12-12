// Package model holds the stream, profile and output settings.
// Field names follow the XAccel stream/profile screens so settings can be
// carried over one to one.
package model

// Mode decides how much work a channel needs.
type Mode string

const (
	ModeCopy      Mode = "copy"      // copy to copy, no GPU
	ModeAudioOnly Mode = "audio"     // video copy, audio re-encoded, no GPU
	ModeTranscode Mode = "transcode" // full transcode (GPU or CPU)
	ModeLogo      Mode = "transcode_logo"
)

// GPU choice per channel: "auto", "0" (GTX 1080 Ti), "1" (RTX 3060), "cpu".
type GPUChoice string

type VideoEncoder struct {
	Codec       string `json:"codec"` // h264_nvenc, hevc_nvenc, libx264, copy
	Width       int    `json:"width"` // 0 = keep source size
	Height      int    `json:"height"`
	RC          string `json:"rc"` // cbr, vbr, cq
	BitrateKbps int    `json:"bitrate_kbps"`
	CQ          int    `json:"cq,omitempty"` // only for rc=cq
}

type AudioEncoder struct {
	Codec       string `json:"codec"` // aac, libfdk_aac, ac3, libmp3lame, copy
	BitrateKbps int    `json:"bitrate_kbps"`
}

type Overlay struct {
	Image   string  `json:"image"` // path to PNG on the agent
	X       string  `json:"x"`     // XAccel style: "W-w", "0", "W-w-24"
	Y       string  `json:"y"`
	Opacity float64 `json:"opacity"`            // 0..1
	SizePct int     `json:"size_pct,omitempty"` // logo width as % of video width (0 = as is)
	Name    string  `json:"name,omitempty"`     // logo library name
}

type OverlayText struct {
	Text     string `json:"text"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	FontSize int    `json:"font_size"`
	Color    string `json:"color"`         // white, yellow, #ffffff
	Pos      string `json:"pos,omitempty"` // tl, tr, bl, br, tc, bc; empty = use X/Y
	Box      bool   `json:"box,omitempty"` // dark box behind the text
}

type Rect struct{ X, Y, W, H int }

type Profile struct {
	ID              int            `json:"id"`
	Name            string         `json:"name"`
	Speed           string         `json:"speed,omitempty"` // low_latency, balanced, quality (panel shortcut)
	Mode            Mode           `json:"mode"`
	VideoSync       string         `json:"video_sync"` // auto, cfr, vfr, passthrough
	Video           []VideoEncoder `json:"video"`      // one entry per variant (+ button)
	Preset          string         `json:"preset"`     // x264 names or p1..p7; mapped for NVENC
	VideoProfile    string         `json:"video_profile"`
	VideoLevel      string         `json:"video_level"`
	FrameRate       int            `json:"frame_rate"`
	KeyframeFrames  int            `json:"keyframe_frames"`
	LowLatency      bool           `json:"low_latency"` // NVENC tune ll, no B-frames
	Deinterlace     bool           `json:"deinterlace"`
	PixelFormat     string         `json:"pixel_format"` // "" = auto
	AspectRatio     string         `json:"aspect_ratio"` // "" = auto, "16:9"
	Overlay         *Overlay       `json:"overlay,omitempty"`
	OverlayText     *OverlayText   `json:"overlay_text,omitempty"`
	Delogo          *Rect          `json:"delogo,omitempty"`
	Audio           []AudioEncoder `json:"audio"`
	AudioChannels   int            `json:"audio_channels"`
	AudioSampleRate int            `json:"audio_sample_rate"`
	AudioVolume     float64        `json:"audio_volume"` // 1.0 = unchanged
	SubtitleCopy    bool           `json:"subtitle_copy"`
}

// OutputType covers the Flussonic output list.
type OutputType string

const (
	OutUDP     OutputType = "udp"      // MPEG-TS over UDP / multicast
	OutHTTPTS  OutputType = "http_ts"  // MPEG-TS over HTTP (index.ts)
	OutHLS     OutputType = "hls"      // HLS with .ts segments
	OutHLSFMP4 OutputType = "hls_fmp4" // HLS with .m4s segments (M4S)
	OutDASH    OutputType = "dash"     // MPEG-DASH (.m4s)
	OutMSS     OutputType = "mss"      // Microsoft Smooth Streaming
	OutRTMP    OutputType = "rtmp"     // push to an RTMP server
	OutRTSP    OutputType = "rtsp"     // push to an RTSP server (MediaMTX)
	OutSRT     OutputType = "srt"      // SRT caller or listener
	OutIcecast OutputType = "icecast"  // SHOUTcast/Icecast audio
	OutJPEG    OutputType = "jpeg"     // thumbnail, refreshed every N seconds
	OutFile    OutputType = "file"     // recording (catchup later)
)

type Output struct {
	Type    OutputType `json:"type"`
	URL     string     `json:"url,omitempty"`     // udp://239.1.1.1:1234, srt://..., rtmp://...
	Variant int        `json:"variant"`           // which video variant; -1 = all (HLS/DASH ABR)
	NIC     string     `json:"nic,omitempty"`     // send-out card IP (localaddr) for UDP
	Seconds int        `json:"seconds,omitempty"` // HLS/DASH segment length or JPEG interval
	List    int        `json:"list,omitempty"`    // HLS list size
}

type Schedule struct {
	Weekdays []int `json:"weekdays"` // 0 = Sunday
	Hour     int   `json:"hour"`
	Minute   int   `json:"minute"`
}

type Limits struct {
	MinSpeed float64 `json:"min_speed"` // restart if speed stays below (e.g. 0.9)
	MinFPS   float64 `json:"min_fps"`
	ErrorMax int     `json:"error_max"` // restart after this many decode errors per minute
	MemoryMB int     `json:"memory_mb"`
}

type Stream struct {
	ID            int          `json:"id"`
	Name          string       `json:"name"`
	Category      string       `json:"category"`
	Bouquets      []string     `json:"bouquets"`
	Sources       []string     `json:"sources"`      // URL #1, #2 ... (failover order)
	InputNIC      string       `json:"input_nic"`    // read-from card IP for UDP multicast
	Program       int          `json:"program"`      // MPTS program number, 0 = whole input
	FormatFlags   []string     `json:"format_flags"` // genpts, igndts, discardcorrupt, nobuffer
	RateEmulation bool         `json:"rate_emulation"`
	OnDemand      bool         `json:"on_demand"`
	DirectSource  bool         `json:"direct_source"`
	Timeshift     int          `json:"timeshift"` // seconds
	Restart       *Schedule    `json:"restart_schedule,omitempty"`
	Stop          *Schedule    `json:"stop_schedule,omitempty"`
	ProfileID     int          `json:"profile_id"`
	Custom        *Profile     `json:"custom,omitempty"`       // own settings instead of a saved profile
	Mode          Mode         `json:"mode,omitempty"`         // overrides the profile's mode
	Overlay       *Overlay     `json:"overlay,omitempty"`      // channel logo, overrides the profile's
	OverlayText   *OverlayText `json:"overlay_text,omitempty"` // channel text, overrides the profile's (text "" = none)`
	GPU           GPUChoice    `json:"gpu"`
	Decoder       string       `json:"decoder,omitempty"` // auto (GPU, falls back to CPU), gpu, cpu
	VideoMap      string       `json:"video_map"`         // v:best, v:0, v:1
	AudioMap      string       `json:"audio_map"`         // a, a:0, a:1
	SubtitleMap   string       `json:"subtitle_map"`      // s:0?
	ServiceID     int          `json:"service_id"`
	ServiceType   string       `json:"service_type"` // digital_tv, digital_radio, hevc_digital_hdtv ...
	ServiceName   string       `json:"service_name"`
	Provider      string       `json:"service_provider"`
	PMTStartPID   int          `json:"pmt_start_pid"`
	StartPID      int          `json:"start_pid"`
	ColorRange    string       `json:"color_range"`
	ColorSpace    string       `json:"color_space"`
	ColorPrim     string       `json:"color_primaries"`
	ColorTRC      string       `json:"color_trc"`
	Limits        Limits       `json:"limits"`
	EPGChannelID  string       `json:"epg_channel_id"`
	Logo          string       `json:"logo"`
	OfflineVideo  string       `json:"offline_video"`
	Outputs       []Output     `json:"outputs"`
	Enabled       bool         `json:"enabled"`
}
