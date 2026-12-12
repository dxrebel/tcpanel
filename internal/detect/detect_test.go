package detect

import "testing"

func TestDetect(t *testing.T) {
	cases := map[string]Kind{
		"udp://@239.1.1.1:1234":                   UDPMulticast,
		"239.10.0.5:5000":                         UDPMulticast,
		"udp://10.0.0.2:5000":                     UDP,
		"http://127.0.0.1/stream/2/index.m3u8":    HLS,
		"https://x.com/live/manifest.mpd":         DASH,
		"http://1.2.3.4:8080/live/user/pass/1.ts": HTTPTS,
		"http://1.2.3.4:8080/live/user/pass/1":    NeedsScan,
		"rtmp://a/live/key":                       RTMP,
		"srt://1.2.3.4:9000?mode=caller":          SRT,
		"rtsp://cam/1":                            RTSP,
		"rist://1.2.3.4:5000":                     RIST,
		"rtp://239.0.0.1:5004":                    RTP,
		"/media/movie.mkv":                        File,
		"decklink:DeckLink Mini Recorder":         Capture,
	}
	for in, want := range cases {
		if got := Detect(in); got != want {
			t.Errorf("%s: got %s want %s", in, got, want)
		}
	}
}
