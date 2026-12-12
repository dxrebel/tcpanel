// Package scan lists every program (channel) inside an input such as an FTA
// MPTS multicast, with video, audio, bitrate and lost packets.
package scan

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Stream struct {
	Index    int    `json:"index"`
	PID      int    `json:"pid"`
	Type     string `json:"type"` // video, audio, subtitle, data
	Codec    string `json:"codec"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Field    string `json:"field_order,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Layout   string `json:"layout,omitempty"`
	Lang     string `json:"lang,omitempty"`
	Lost     int    `json:"lost"`
	Kbps     int    `json:"kbps"`
}

type Program struct {
	Number   int      `json:"program"`
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	Video    string   `json:"video"`
	Audio    string   `json:"audio"`
	Kbps     int      `json:"kbps"`
	Lost     int      `json:"lost"`
	Streams  []Stream `json:"streams"`
}

type Result struct {
	URL      string    `json:"url"`
	Programs []Program `json:"programs"`
	Seconds  int       `json:"seconds_measured"`
}

type probe struct {
	Programs []struct {
		ProgramNum int               `json:"program_num"`
		Tags       map[string]string `json:"tags"`
		Streams    []probeStream     `json:"streams"`
	} `json:"programs"`
	Streams []probeStream `json:"streams"`
}

type probeStream struct {
	Index      int               `json:"index"`
	ID         string            `json:"id"`
	CodecType  string            `json:"codec_type"`
	CodecName  string            `json:"codec_name"`
	Width      int               `json:"width"`
	Height     int               `json:"height"`
	FieldOrder string            `json:"field_order"`
	Channels   int               `json:"channels"`
	Layout     string            `json:"channel_layout"`
	Tags       map[string]string `json:"tags"`
}

var (
	reCC  = regexp.MustCompile(`Continuity check failed for pid (\d+)`)
	reIn  = regexp.MustCompile(`Stream #0:(\d+)\[0x([0-9a-fA-F]+)\]`)
	reOut = regexp.MustCompile(`Output stream #0:(\d+) .*?(\d+) packets muxed \((\d+) bytes\)`)
)

// Run probes the input, then reads it for `seconds` to count lost packets
// and measure bitrate per stream.
func Run(ctx context.Context, ffprobe, ffmpeg, url string, seconds int) (*Result, error) {
	pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pctx, ffprobe, "-v", "error", "-analyzeduration", "5000000",
		"-probesize", "20000000", "-print_format", "json", "-show_programs", "-show_streams", "-i", url).Output()
	if err != nil {
		return nil, fmt.Errorf("could not read the input (ffprobe): %v", err)
	}
	var pr probe
	if err := json.Unmarshal(out, &pr); err != nil {
		return nil, err
	}

	// measure: lost packets (continuity counter) and bytes per stream
	lostByPID := map[int]int{}
	bytesByIdx := map[int]int64{}
	pidByIdx := map[int]int{}
	if seconds > 0 {
		mctx, cancel2 := context.WithTimeout(ctx, time.Duration(seconds+20)*time.Second)
		defer cancel2()
		cmd := exec.CommandContext(mctx, ffmpeg, "-hide_banner", "-nostdin", "-loglevel", "debug",
			"-t", strconv.Itoa(seconds), "-i", url, "-map", "0", "-ignore_unknown", "-c", "copy", "-f", "null", "-")
		stderr, _ := cmd.StderrPipe()
		if err := cmd.Start(); err == nil {
			sc := bufio.NewScanner(stderr)
			sc.Buffer(make([]byte, 1<<16), 1<<20)
			for sc.Scan() {
				line := sc.Text()
				if m := reCC.FindStringSubmatch(line); m != nil {
					pid, _ := strconv.Atoi(m[1])
					lostByPID[pid]++
				} else if m := reIn.FindStringSubmatch(line); m != nil && !strings.Contains(line, "Output") {
					i, _ := strconv.Atoi(m[1])
					pid, _ := strconv.ParseInt(m[2], 16, 32)
					if _, ok := pidByIdx[i]; !ok {
						pidByIdx[i] = int(pid)
					}
				} else if m := reOut.FindStringSubmatch(line); m != nil {
					i, _ := strconv.Atoi(m[1])
					b, _ := strconv.ParseInt(m[3], 10, 64)
					bytesByIdx[i] = b
				}
			}
			_ = cmd.Wait()
		}
	}

	conv := func(ps probeStream) Stream {
		pid, _ := strconv.ParseInt(strings.TrimPrefix(ps.ID, "0x"), 16, 32)
		st := Stream{Index: ps.Index, PID: int(pid), Type: ps.CodecType, Codec: ps.CodecName,
			Width: ps.Width, Height: ps.Height, Field: ps.FieldOrder, Channels: ps.Channels, Layout: ps.Layout,
			Lang: ps.Tags["language"]}
		st.Lost = lostByPID[st.PID]
		if seconds > 0 {
			st.Kbps = int(bytesByIdx[ps.Index] * 8 / int64(seconds) / 1000)
		}
		return st
	}
	res := &Result{URL: url, Seconds: seconds}
	for _, p := range pr.Programs {
		prog := Program{Number: p.ProgramNum, Name: p.Tags["service_name"], Provider: p.Tags["service_provider"]}
		var auds []string
		for _, ps := range p.Streams {
			st := conv(ps)
			prog.Streams = append(prog.Streams, st)
			prog.Kbps += st.Kbps
			prog.Lost += st.Lost
			switch st.Type {
			case "video":
				if prog.Video == "" {
					prog.Video = videoLabel(st)
				}
			case "audio":
				auds = append(auds, audioLabel(st))
			}
		}
		if prog.Video == "" {
			prog.Video = "No video"
		}
		prog.Audio = joinAudio(auds)
		res.Programs = append(res.Programs, prog)
	}
	if len(res.Programs) == 0 { // single program input without PAT programs (HLS, RTMP ...)
		prog := Program{Number: 0, Name: "(whole input)"}
		var auds []string
		for _, ps := range pr.Streams {
			st := conv(ps)
			prog.Streams = append(prog.Streams, st)
			prog.Kbps += st.Kbps
			prog.Lost += st.Lost
			if st.Type == "video" && prog.Video == "" {
				prog.Video = videoLabel(st)
			}
			if st.Type == "audio" {
				auds = append(auds, audioLabel(st))
			}
		}
		prog.Audio = joinAudio(auds)
		res.Programs = append(res.Programs, prog)
	}
	sort.Slice(res.Programs, func(a, b int) bool { return res.Programs[a].Number < res.Programs[b].Number })
	return res, nil
}

func videoLabel(s Stream) string {
	codec := map[string]string{"h264": "H.264", "hevc": "HEVC", "mpeg2video": "MPEG-2"}[s.Codec]
	if codec == "" {
		codec = strings.ToUpper(s.Codec)
	}
	if s.Height == 0 {
		return codec
	}
	scan := "p"
	if s.Field != "" && s.Field != "progressive" && s.Field != "unknown" {
		scan = "i"
	}
	return fmt.Sprintf("%s %d%s", codec, s.Height, scan)
}

func audioLabel(s Stream) string {
	codec := map[string]string{"aac": "AAC", "aac_latm": "AAC", "ac3": "AC3", "eac3": "E-AC3", "mp2": "MP2", "mp3": "MP3"}[s.Codec]
	if codec == "" {
		codec = strings.ToUpper(s.Codec)
	}
	ch := map[int]string{1: "mono", 2: "stereo", 6: "5.1"}[s.Channels]
	if ch == "" && s.Channels > 0 {
		ch = strconv.Itoa(s.Channels) + "ch"
	}
	return strings.TrimSpace(codec + " " + ch)
}

func joinAudio(a []string) string {
	switch len(a) {
	case 0:
		return "No audio"
	case 1:
		return a[0]
	}
	first := strings.SplitN(a[0], " ", 2)[0]
	return fmt.Sprintf("%s, %d tracks", first, len(a))
}
