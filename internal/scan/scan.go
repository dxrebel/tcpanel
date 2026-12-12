// Package scan lists every program (channel) inside an input such as an FTA
// MPTS multicast, with video, audio, bitrate and lost packets.
package scan

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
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
	Live     bool     `json:"live"` // packets arrived during the measurement
	Number   int      `json:"program"`
	Name     string   `json:"name"`
	Provider string   `json:"provider"`
	Video    string   `json:"video"`
	Audio    string   `json:"audio"`
	Kbps     int      `json:"kbps"`
	Lost     int      `json:"lost"`
	Streams  []Stream `json:"streams"`
	// Scrambled: the video/audio packets are encrypted (needs a CAM; the
	// panel cannot play it). Encrypted: the PMT announces conditional access.
	Scrambled bool `json:"scrambled"`
	Encrypted bool `json:"encrypted"`
	// Astra-style detail from the PMT (filled for UDP/DVB scans)
	CAS []string  `json:"cas,omitempty"` // CA system ids as hex, e.g. "06f2"
	PMT *ProgInfo `json:"pmt,omitempty"`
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
	reCC = regexp.MustCompile(`Continuity check failed for pid (\d+)`)
	reIn = regexp.MustCompile(`Stream #0:(\d+)\[0x([0-9a-fA-F]+)\]`)
)

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

// Run probes the input, then reads it for `seconds` to count lost packets
// and measure bitrate per stream.
func Run(ctx context.Context, ffprobe, ffmpeg, url string, seconds int) (*Result, error) {
	pctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(pctx, ffprobe, "-v", "error", "-analyzeduration", "5000000",
		"-probesize", "20000000", "-print_format", "json", "-show_programs", "-show_streams", "-i", url)
	var eb strings.Builder
	cmd.Stderr = &eb
	out, err := cmd.Output()
	if err != nil {
		detail := strings.TrimSpace(eb.String())
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("ffprobe: %s", firstLine(detail))
	}
	var pr probe
	if err := json.Unmarshal(out, &pr); err != nil {
		return nil, err
	}

	// measure: bytes per stream and lost packets (continuity counter), by
	// listing packets with ffprobe. Unlike a muxing run this also works when
	// some programs are off air (their streams have no size and no packets).
	lostByPID := map[int]int{}
	bytesByIdx := map[int]int64{}
	bytesByPID := map[int]int64{}
	measured := float64(seconds) // seconds the byte counts cover
	if seconds > 0 {
		isFile := strings.HasPrefix(url, "/") || strings.HasPrefix(url, "file:")
		mctx, cancel2 := context.WithTimeout(ctx, time.Duration(seconds+20)*time.Second)
		defer cancel2()
		// short probing: off-air streams can never be identified, and a long
		// probe would use up the whole measuring time before a packet is listed
		args := []string{"-hide_banner", "-v", "debug", "-analyzeduration", "500000", "-probesize", "500000",
			"-show_entries", "packet=stream_index,size", "-of", "csv=p=0"}
		if isFile { // a file is read much faster than real time: limit by timestamps
			args = append(args, "-read_intervals", "%+"+strconv.Itoa(seconds))
		}
		cmd := exec.CommandContext(mctx, ffprobe, append(args, "-i", url)...)
		stdout, _ := cmd.StdoutPipe()
		stderr, _ := cmd.StderrPipe()
		started := time.Now()
		if err := cmd.Start(); err == nil {
			var mu sync.Mutex
			pidOf := map[int]int{}
			done := make(chan struct{})
			go func() { // stderr: stream -> PID map and continuity errors
				defer close(done)
				sc := bufio.NewScanner(stderr)
				sc.Buffer(make([]byte, 1<<16), 1<<20)
				for sc.Scan() {
					line := sc.Text()
					if m := reCC.FindStringSubmatch(line); m != nil {
						pid, _ := strconv.Atoi(m[1])
						mu.Lock()
						lostByPID[pid]++
						mu.Unlock()
					} else if m := reIn.FindStringSubmatch(line); m != nil {
						i, _ := strconv.Atoi(m[1])
						pid, _ := strconv.ParseInt(m[2], 16, 32)
						mu.Lock()
						if _, ok := pidOf[i]; !ok {
							pidOf[i] = int(pid)
						}
						mu.Unlock()
					}
				}
			}()
			if !isFile { // live: count for `seconds` of wall-clock time, then stop
				go func() {
					select {
					case <-time.After(time.Duration(seconds)*time.Second + 2*time.Second):
						_ = cmd.Process.Signal(os.Interrupt)
					case <-mctx.Done():
					}
				}()
			}
			sc := bufio.NewScanner(stdout)
			for sc.Scan() { // "stream_index,size[,side data...]"
				f := strings.Split(strings.TrimSpace(sc.Text()), ",")
				if len(f) < 2 {
					continue
				}
				i, err1 := strconv.Atoi(f[0])
				n, err2 := strconv.ParseInt(f[1], 10, 64)
				if err1 == nil && err2 == nil {
					bytesByIdx[i] += n
				}
			}
			<-done
			_ = cmd.Wait()
			if !isFile {
				measured = time.Since(started).Seconds()
			}
			mu.Lock()
			for i, b := range bytesByIdx {
				if pid, ok := pidOf[i]; ok {
					bytesByPID[pid] += b
				}
			}
			mu.Unlock()
		}
	}

	conv := func(ps probeStream) Stream {
		pid, _ := strconv.ParseInt(strings.TrimPrefix(ps.ID, "0x"), 16, 32)
		st := Stream{Index: ps.Index, PID: int(pid), Type: ps.CodecType, Codec: ps.CodecName,
			Width: ps.Width, Height: ps.Height, Field: ps.FieldOrder, Channels: ps.Channels, Layout: ps.Layout,
			Lang: ps.Tags["language"]}
		st.Lost = lostByPID[st.PID]
		if seconds > 0 {
			st.Kbps = int(float64(bytesByPID[st.PID]) * 8 / measured / 1000)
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
		prog.Live = seconds <= 0 || prog.Kbps > 0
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
		prog.Live = seconds <= 0 || prog.Kbps > 0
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
