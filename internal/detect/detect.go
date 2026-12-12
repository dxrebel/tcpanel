// Package detect guesses the input type from a pasted address.
package detect

import (
	"net"
	"net/url"
	"path"
	"strings"
)

type Kind string

const (
	UDP          Kind = "udp"
	UDPMulticast Kind = "udp_multicast"
	RTP          Kind = "rtp"
	TCP          Kind = "tcp"
	HTTPTS       Kind = "http_ts"
	HLS          Kind = "hls"
	DASH         Kind = "dash"
	RTMP         Kind = "rtmp"
	SRT          Kind = "srt"
	RTSP         Kind = "rtsp"
	RIST         Kind = "rist"
	File         Kind = "file"
	Capture      Kind = "capture" // decklink / v4l2
	NeedsScan    Kind = "http_unknown"
	Unknown      Kind = "unknown"
)

// Kind returns the detected type. NeedsScan means: an http link whose type
// can only be known by opening it (the agent then runs ffprobe).
func Detect(raw string) Kind {
	s := strings.TrimSpace(raw)
	if s == "" {
		return Unknown
	}
	if strings.HasPrefix(s, "/") {
		return File
	}
	if strings.HasPrefix(s, "decklink:") || strings.HasPrefix(s, "/dev/video") {
		return Capture
	}
	// "239.1.1.1:1234" without scheme -> UDP
	if !strings.Contains(s, "://") {
		if host, _, err := net.SplitHostPort(s); err == nil {
			if ip := net.ParseIP(host); ip != nil {
				if ip.IsMulticast() {
					return UDPMulticast
				}
				return UDP
			}
		}
		return Unknown
	}
	u, err := url.Parse(s)
	if err != nil {
		return Unknown
	}
	switch strings.ToLower(u.Scheme) {
	case "udp":
		if ip := net.ParseIP(strings.TrimPrefix(u.Hostname(), "@")); ip != nil && ip.IsMulticast() {
			return UDPMulticast
		}
		return UDP
	case "rtp":
		return RTP
	case "tcp":
		return TCP
	case "rtmp", "rtmps":
		return RTMP
	case "srt":
		return SRT
	case "rtsp", "rtsps":
		return RTSP
	case "rist":
		return RIST
	case "file":
		return File
	case "http", "https":
		ext := strings.ToLower(path.Ext(u.Path))
		switch ext {
		case ".m3u8":
			return HLS
		case ".mpd":
			return DASH
		case ".ts":
			return HTTPTS
		}
		return NeedsScan
	}
	return Unknown
}
