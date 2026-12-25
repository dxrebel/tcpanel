// Package supervisor runs one FFmpeg process per channel, restarts it when
// it dies or gets slow, and switches to the next source URL on repeated failure.
package supervisor

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"tcpanel/internal/dvb"
	"tcpanel/internal/udprelay"
	"time"

	"tcpanel/internal/ffcmd"
	"tcpanel/internal/model"
	"tcpanel/internal/scan"
)

type State string

const (
	Stopped  State = "stopped"
	Starting State = "starting"
	Running  State = "running"
	Backoff  State = "restarting"
	Failed   State = "error"
	Direct   State = "direct" // no FFmpeg: viewers are sent to the source
	Sleeping State = "sleeping"
)

type Status struct {
	ID        int       `json:"id"`
	Name      string    `json:"name"`
	State     State     `json:"state"`
	GPU       int       `json:"gpu"`
	Source    int       `json:"source_index"`
	FPS       float64   `json:"fps"`
	Speed     float64   `json:"speed"`
	BitrateK  float64   `json:"bitrate_kbps"`
	Restarts  int       `json:"restarts"`
	Errors    int       `json:"errors_last_min"`
	Since     time.Time `json:"since"`
	LastError string    `json:"last_error"`
	PID       int       `json:"pid"`
	// details (like XAccel's expanded row)
	CPU        float64  `json:"cpu_pct"`
	MemMB      float64  `json:"mem_mb"`
	InKbps     float64  `json:"in_kbps"`
	OutKbps    float64  `json:"out_kbps"`
	GPUDec     int      `json:"gpu_dec"`
	GPUSM      int      `json:"gpu_sm"`
	GPUEnc     int      `json:"gpu_enc"`
	GPUMemMB   int      `json:"gpu_mem_mb"`
	InputInfo  []string `json:"input_info"`
	OutputInfo []string `json:"output_info"`
	SourcesUp  []bool   `json:"-"`
	Decode     string   `json:"decode"` // gpu or cpu (where the video is decoded)
	// OutMeasured says how out_kbps was measured: "http_ts" (exact MPEG-TS
	// bytes of the HTTP-TS feeds), "files" (HLS/DASH writes) or "" (unknown)
	OutMeasured string `json:"out_measured"`
}

type Manager struct {
	FFmpeg  string
	Env     ffcmd.Env
	cfgPath string
	mu      sync.Mutex
	cfg     *model.Config
	chans   map[int]*channel
	evMu    sync.Mutex
	events  []Event
	warned  map[int]bool // streams already warned about skipped overlay text
	// on-demand and schedules
	ViewerCount func(id int) int // set by the API: current HTTP-TS viewers
	Relay       *udprelay.Relay  // one reader per UDP input, shared by channels
	dvbMu       sync.Mutex
	dvbStat     map[int]dvb.Status
	lastView    map[int]time.Time
	sleeping    map[int]bool
}

type Event struct {
	Time time.Time `json:"time"`
	Text string    `json:"text"`
	Bad  bool      `json:"bad"`
}

// Event adds a line to "Recent events" (last 300 kept).
func (m *Manager) Event(bad bool, format string, a ...any) {
	m.evMu.Lock()
	m.events = append(m.events, Event{time.Now(), fmt.Sprintf(format, a...), bad})
	if len(m.events) > 300 {
		m.events = m.events[len(m.events)-300:]
	}
	m.evMu.Unlock()
}

func (m *Manager) Events() []Event {
	m.evMu.Lock()
	defer m.evMu.Unlock()
	out := make([]Event, len(m.events))
	for i, e := range m.events { // newest first
		out[len(m.events)-1-i] = e
	}
	return out
}

type channel struct {
	stream  model.Stream
	cancel  context.CancelFunc
	restart chan struct{}
	mu      sync.Mutex
	st      Status
	logTail []string
	// cpuDecode is set when GPU decoding failed for this input (decoder "auto")
	cpuDecode bool
	// resolved program PIDs (one video + its audios), read from the live PMT at
	// start when the channel has none stored. pidProg is the program they belong
	// to; non-zero also means "already resolved" so we don't re-probe each restart.
	pidProg int
	pidV    int
	pidA    []int
	// autoScale is an -itsscale value the supervisor set on its own after seeing
	// this copy channel stuck above ~1.5x (a feed whose PTS run fast). 0 = none.
	autoScale float64
}

func (c *channel) timingScale() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.autoScale
}

func (c *channel) setAutoScale(v float64) {
	c.mu.Lock()
	c.autoScale = v
	c.mu.Unlock()
}

func New(ffmpeg string, env ffcmd.Env, cfg *model.Config, cfgPath string) *Manager {
	env.StatsPeriod = ffcmd.Probe(ffmpeg).StatsPeriod
	m := &Manager{FFmpeg: ffmpeg, Env: env, cfg: cfg, cfgPath: cfgPath, chans: map[int]*channel{}, Relay: udprelay.New()}
	go m.sampleLoop()
	go m.scheduleLoop()
	return m
}

// sampleLoop measures CPU, memory, traffic and GPU use of every FFmpeg.
func (m *Manager) sampleLoop() {
	last := map[int]procSample{}
	for {
		time.Sleep(5 * time.Second)
		m.mu.Lock()
		chans := make([]*channel, 0, len(m.chans))
		for _, c := range m.chans {
			chans = append(chans, c)
		}
		m.mu.Unlock()
		gp := gpuByPID()
		tcp := tcpRxByPID()
		seen := map[int]bool{}
		for _, c := range chans {
			c.mu.Lock()
			pid := c.st.PID
			c.mu.Unlock()
			if pid <= 0 {
				continue
			}
			seen[pid] = true
			ticks, rss, rc, wc, ok := readProc(pid)
			if !ok {
				continue
			}
			now := time.Now()
			if t := tcp[pid]; t > 0 {
				rc = t // network input: bytes received on its TCP sockets
			}
			cur := procSample{now, ticks, rc, wc}
			g := gp[pid]
			relayKbps := m.Relay.Kbps(c.getStream().ID)
			c.mu.Lock()
			if p, ok := last[pid]; ok {
				dt := now.Sub(p.t).Seconds()
				if dt > 0 {
					c.st.CPU = float64(ticks-p.cpuTicks) / clkTck / dt * 100
					if rc >= p.rchar {
						c.st.InKbps = float64(rc-p.rchar) * 8 / dt / 1000
					}
					c.st.OutKbps = float64(wc-p.wchar) * 8 / dt / 1000
				}
			}
			if k := relayKbps; k > 0 {
				c.st.InKbps = k // UDP input: measured by the shared reader
			}
			c.st.MemMB = float64(rss) / 1048576
			c.st.GPUDec, c.st.GPUSM, c.st.GPUEnc, c.st.GPUMemMB = g.Dec, g.SM, g.Enc, g.FB
			c.mu.Unlock()
			last[pid] = cur
		}
		for pid := range last {
			if !seen[pid] {
				delete(last, pid)
			}
		}
	}
}

// Config returns the current config. Treat it as read-only; change it with UpdateConfig.
func (m *Manager) Config() *model.Config { m.mu.Lock(); defer m.mu.Unlock(); return m.cfg }

// UpdateConfig changes a copy, checks and saves it, then restarts running
// channels whose settings changed and stops removed or disabled ones.
func (m *Manager) UpdateConfig(f func(*model.Config) error) error {
	m.mu.Lock()
	old := m.cfg
	next := old.Clone()
	if err := f(next); err != nil {
		m.mu.Unlock()
		return err
	}
	if err := next.Save(m.cfgPath); err != nil {
		m.mu.Unlock()
		return err
	}
	m.cfg = next
	var restart, stop, startAgain []int
	var live []string
	for id, c := range m.chans {
		ns := next.Stream(id)
		if ns == nil || !ns.Enabled {
			stop = append(stop, id)
			continue
		}
		if c.getStream().DirectSource != ns.DirectSource { // switch between direct and FFmpeg
			stop = append(stop, id)
			startAgain = append(startAgain, id)
			continue
		}
		oldEff, _ := old.Effective(c.getStream())
		newEff, _ := next.Effective(*ns)
		if procKey(c.getStream()).Name == "" && c.getStream().Name != ns.Name {
			c.setStream(*ns) // new name shows at once; restart below only if needed
		}
		if onlyTextChanged(c.getStream(), *ns, oldEff, newEff) {
			// drawtext re-reads the file: change the text live, no restart
			path := filepath.Join(m.Env.WorkDir, "stream", strconv.Itoa(id), "overlay.txt")
			tmp := path + ".tmp"
			if os.WriteFile(tmp, []byte(newEff.OverlayText.Text), 0o644) == nil && os.Rename(tmp, path) == nil {
				c.setStream(*ns)
				live = append(live, ns.Name)
				continue
			}
		}
		if !sameJSON(procKey(c.getStream()), procKey(*ns)) || !sameJSON(oldEff, newEff) {
			old := c.getStream()
			inputChanged := !sameJSON(old.Sources, ns.Sources) || old.Program != ns.Program || old.Mode != ns.Mode
			c.setStream(*ns)
			c.mu.Lock()
			c.cpuDecode = false // try the GPU decoder again after an edit
			if inputChanged || ns.ITSScale != 0 {
				c.autoScale = 0 // re-learn the timing for a new input (or honor a manual value)
			}
			c.mu.Unlock()
			restart = append(restart, id)
		}
	}
	m.mu.Unlock()
	for _, id := range stop {
		m.Stop(id)
	}
	for _, id := range startAgain {
		_ = m.Start(id)
	}
	for _, n := range live {
		m.Event(false, "%s: text on video changed live", n)
	}
	for _, id := range restart {
		_ = m.Restart(id)
		m.Event(false, "%s: settings changed, restarted", next.Stream(id).Name)
	}
	return nil
}

// pick chooses the GPU and adapts the profile to what this FFmpeg can do.
// Caller holds m.mu.
func (m *Manager) pick(s model.Stream, p model.Profile) (int, model.Profile) {
	caps := ffcmd.Probe(m.FFmpeg)
	gpu := -1
	if caps.GPUUsable() {
		gpu = ffcmd.PickGPU(s.GPU, ffcmd.QueryGPUs(), m.assigned())
	}
	if p.OverlayText != nil && p.OverlayText.Text != "" && !caps.Drawtext {
		p.OverlayText = nil
		if m.warned == nil {
			m.warned = map[int]bool{}
		}
		if !m.warned[s.ID] {
			m.warned[s.ID] = true
			m.Event(true, "%s: overlay text skipped, this FFmpeg has no drawtext filter", s.Name)
		}
	}
	if p.Delogo != nil && !caps.Delogo {
		p.Delogo = nil
	}
	if !caps.FDKAAC {
		p.Audio = append([]model.AudioEncoder(nil), p.Audio...)
		for i := range p.Audio {
			if p.Audio[i].Codec == "libfdk_aac" {
				p.Audio[i].Codec = "aac"
			}
		}
	}
	return gpu, p
}

// onlyTextChanged is true when the old and new settings differ only in the
// words of the overlay text (both have text, everything else equal).
func onlyTextChanged(os1, ns model.Stream, oe, ne model.Profile) bool {
	if oe.OverlayText == nil || ne.OverlayText == nil || oe.OverlayText.Text == ne.OverlayText.Text {
		return false
	}
	strip := func(s model.Stream, p model.Profile) (model.Stream, model.Profile) {
		if s.OverlayText != nil {
			t := *s.OverlayText
			t.Text = "x"
			s.OverlayText = &t
		}
		if s.Custom != nil {
			c := *s.Custom
			if c.OverlayText != nil {
				t := *c.OverlayText
				t.Text = "x"
				c.OverlayText = &t
			}
			s.Custom = &c
		}
		t := *p.OverlayText
		t.Text = "x"
		p.OverlayText = &t
		return s, p
	}
	a, ap := strip(os1, oe)
	b, bp := strip(ns, ne)
	return sameJSON(a, b) && sameJSON(ap, bp)
}

// procKey keeps only the settings that change the FFmpeg process; names,
// categories, bouquets, EPG and schedules can change without a restart.
func procKey(s model.Stream) model.Stream {
	s.Name, s.Category, s.Bouquets, s.EPGChannelID, s.Logo = "", "", nil, "", ""
	s.Restart, s.Stop, s.Sleep, s.OnDemand, s.Enabled = nil, nil, nil, false, false
	return s
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func (m *Manager) RestartAll() {
	m.mu.Lock()
	ids := make([]int, 0, len(m.chans))
	for id := range m.chans {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		_ = m.Restart(id)
	}
	m.Event(false, "restart all (%d channels)", len(ids))
}

// PreviewPlan builds the command for a stream that may not be saved yet.
func (m *Manager) PreviewPlan(s model.Stream) (*ffcmd.Plan, error) {
	cfg := m.Config()
	p, err := cfg.Effective(s)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	gpu, p := m.pick(s, p)
	m.mu.Unlock()
	if len(s.Sources) == 0 || s.Sources[0] == "" {
		s.Sources = []string{"<input>"}
	}
	return ffcmd.Build(s, p, gpu, 0, m.Env)
}

// StartAll starts every enabled, not on-demand stream.
func (m *Manager) StartAll() {
	now := time.Now()
	for _, s := range m.Config().Streams {
		if s.Enabled && !s.OnDemand && !model.InSleep(s.Sleep, now) {
			if err := m.Start(s.ID); err != nil {
				log.Printf("stream %d: %v", s.ID, err)
			}
		}
	}
}

func (m *Manager) find(id int) (model.Stream, bool) {
	for _, s := range m.Config().Streams {
		if s.ID == id {
			return s, true
		}
	}
	return model.Stream{}, false
}

func (m *Manager) assigned() map[int]int {
	res := map[int]int{}
	for _, c := range m.chans {
		c.mu.Lock()
		if c.st.State != Stopped && c.st.GPU >= 0 {
			res[c.st.GPU]++
		}
		c.mu.Unlock()
	}
	return res
}

// Plan builds the command without starting anything (used for the preview).
func (m *Manager) Plan(id int) (*ffcmd.Plan, error) {
	s, ok := m.find(id)
	if !ok {
		return nil, fmt.Errorf("stream %d not found", id)
	}
	return m.PreviewPlan(s)
}

func (m *Manager) Start(id int) error {
	s, ok := m.find(id)
	if !ok {
		return fmt.Errorf("stream %d not found", id)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.chans[id]; ok && c.cancel != nil {
		return nil // already running
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &channel{stream: s, cancel: cancel, restart: make(chan struct{}, 1)}
	c.st = Status{ID: s.ID, Name: s.Name, State: Starting, GPU: -1}
	m.chans[id] = c
	if s.DirectSource { // nothing to run: the API redirects viewers to the source
		c.st.State, c.st.Since = Direct, time.Now()
		m.Event(false, "%s: direct source (viewers go straight to the source)", s.Name)
		return nil
	}
	go m.loop(ctx, c)
	m.Event(false, "%s: started", s.Name)
	return nil
}

func (m *Manager) Stop(id int) {
	m.mu.Lock()
	c, ok := m.chans[id]
	if ok {
		delete(m.chans, id)
	}
	m.mu.Unlock()
	if ok && c.cancel != nil {
		c.cancel()
		m.Event(false, "%s: stopped", c.getStream().Name)
	}
}

func (m *Manager) Restart(id int) error {
	m.mu.Lock()
	c, ok := m.chans[id]
	m.mu.Unlock()
	if !ok {
		return m.Start(id)
	}
	select {
	case c.restart <- struct{}{}:
	default:
	}
	return nil
}

func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	var res []Status
	for _, s := range m.cfg.Streams {
		if c, ok := m.chans[s.ID]; ok {
			c.mu.Lock()
			res = append(res, c.st)
			c.mu.Unlock()
		} else {
			st := Status{ID: s.ID, Name: s.Name, State: Stopped, GPU: -1}
			if m.sleeping[s.ID] {
				st.State = Sleeping
			}
			res = append(res, st)
		}
	}
	return res
}

func (m *Manager) Log(id int) []string {
	m.mu.Lock()
	c, ok := m.chans[id]
	m.mu.Unlock()
	if !ok {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.logTail...)
}

func (c *channel) set(f func(*Status)) { c.mu.Lock(); f(&c.st); c.mu.Unlock() }

func (c *channel) getStream() model.Stream { c.mu.Lock(); defer c.mu.Unlock(); return c.stream }

func (c *channel) setStream(s model.Stream) {
	c.mu.Lock()
	c.stream = s
	c.st.Name = s.Name
	c.mu.Unlock()
}

// reGPUDecodeFail matches FFmpeg errors that mean NVDEC frames could not be used.
var reGPUDecodeFail = regexp.MustCompile(`(?i)Impossible to convert between the formats|Error reinitializing filters|hwaccel initialisation returned error|Failed setup for format cuda|No decoder surfaces left|cuvid\w*\(.*(error|fail)|CUDA_ERROR`)

// reKey are lines that usually name the real cause; preferred over generic ones.
var reKey = regexp.MustCompile(`(?i)cuvidcreatedecoder|cuda_error|failed setup for format|impossible to convert|no such filter|no such file|openencodesession|initializeencoder|not supported|unsupported|connection refused|timed out|404|403|401|server returned|invalid data found|out of memory|driver|could not find codec|decoder.*not found|unable to|failed to`)

var reProblem = regexp.MustCompile(`(?i)error|invalid|failed|cannot|could not|unable|no such|not found|unsupported|refused|denied|timed out|404|403|out of memory|driver`)

// lastProblem gives the most telling FFmpeg line from the end of the log.
func (c *channel) lastProblem() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var hits, keys []string
	for i := len(c.logTail) - 1; i >= 0 && i >= len(c.logTail)-60; i-- {
		l := c.logTail[i]
		if len(l) > 9 {
			l = l[9:] // drop "15:04:05 "
		}
		if strings.HasPrefix(l, "started pid") || strings.HasPrefix(l, "stopped:") || strings.Contains(l, "Conversion failed") || strings.HasPrefix(l, "Exiting normally") {
			continue
		}
		if reKey.MatchString(l) && len(keys) < 2 {
			keys = append([]string{l}, keys...)
		}
		if reProblem.MatchString(l) && len(hits) < 3 {
			hits = append([]string{l}, hits...)
		}
	}
	// the telling line(s) first, then the last generic ones
	out := keys
	for _, h := range hits {
		if len(out) >= 3 {
			break
		}
		dup := false
		for _, k := range out {
			if k == h {
				dup = true
			}
		}
		if !dup {
			out = append(out, h)
		}
	}
	return strings.Join(out, " | ")
}

func (c *channel) addLog(line string) {
	c.mu.Lock()
	c.logTail = append(c.logTail, time.Now().Format("15:04:05 ")+line)
	if len(c.logTail) > 200 {
		c.logTail = c.logTail[len(c.logTail)-200:]
	}
	c.mu.Unlock()
}

// resolvePIDs fills stream.VideoPID / stream.AudioPIDs for a plain copy of one
// MPTS program that has no PIDs stored (older channels, or scans where the PMT
// didn't reach the UI). It reads the live PMT once and caches the result on the
// channel. With PIDs set, the builder maps exactly one video + the chosen audio
// by PID, so ffmpeg never touches the program's second video (the 2x cause).
func (m *Manager) resolvePIDs(c *channel, stream *model.Stream, srcIdx int) {
	if stream.Program <= 0 || stream.VideoPID > 0 {
		return // whole input, or PIDs already known
	}
	if stream.VideoMap != "" || stream.AudioMap != "" { // user picked maps by hand
		return
	}
	// use the cached resolution if it is for this same program
	c.mu.Lock()
	if c.pidProg == stream.Program && c.pidV > 0 {
		stream.VideoPID, stream.AudioPIDs = c.pidV, c.pidA
		c.mu.Unlock()
		return
	}
	c.mu.Unlock()

	if srcIdx >= len(stream.Sources) {
		srcIdx = 0
	}
	src := ""
	if srcIdx < len(stream.Sources) {
		src = stream.Sources[srcIdx]
	}
	// UDP/RTP inputs are trimmed to one program by the relay (clean SPTS), so
	// no PID resolve is needed here. Only http/file MPTS, which do not go
	// through the relay, still need their program's PIDs read from the PMT.
	switch {
	case strings.HasPrefix(src, "http://"), strings.HasPrefix(src, "https://"),
		strings.HasPrefix(src, "/"):
	default:
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	info, err := scan.ReadInfo(ctx, src, stream.InputNIC, 7*time.Second)
	if err != nil {
		c.addLog("PID resolve: " + err.Error())
		return
	}
	pi := info.PMT[stream.Program]
	if pi == nil || len(pi.Video) == 0 {
		return // keep the whole-program fallback
	}
	vpid := pi.Video[0].PID
	apids := make([]int, 0, len(pi.Audio))
	for _, a := range pi.Audio {
		apids = append(apids, a.PID)
	}
	c.mu.Lock()
	c.pidProg, c.pidV, c.pidA = stream.Program, vpid, apids
	c.mu.Unlock()
	stream.VideoPID, stream.AudioPIDs = vpid, apids
	c.addLog(fmt.Sprintf("program %d: video 0x%x, %d audio track(s) from PMT", stream.Program, vpid, len(apids)))
}

// isMulticastURL reports whether a udp:// / rtp:// URL targets a multicast group.
func isMulticastURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.TrimPrefix(u.Host, "@")
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsMulticast()
}

func (m *Manager) loop(ctx context.Context, c *channel) {
	id := c.getStream().ID
	defer m.Relay.Detach(id)
	env := m.Env
	env.UDPIn = func(u, nic string, prog int) (string, error) { return m.Relay.AttachProg(id, u, nic, prog, 15) }
	env.DVBIn = func(src string) (string, error) { return m.DVBAttach(id, src, 15) }
	backoff := time.Second
	src := 0
	fails := 0
	for {
		if ctx.Err() != nil {
			c.set(func(s *Status) { s.State = Stopped; s.PID = 0 })
			return
		}
		stream := c.getStream()
		c.mu.Lock()
		if c.cpuDecode && (stream.Decoder == "" || stream.Decoder == "auto") {
			stream.Decoder = "cpu"
		}
		c.mu.Unlock()
		// For a copy of one MPTS program with no stored video PID, read the
		// program's real PMT from the live stream and map exactly one video +
		// its audios by PID. This is what Astra does with #pnr=: it avoids
		// mapping the program's second video, which made ffmpeg process both
		// and run at 2x with A/V drift.
		m.resolvePIDs(c, &stream, src)
		if stream.ITSScale == 0 { // apply an auto timing fix if one was learned
			if sc := c.timingScale(); sc > 0 {
				stream.ITSScale = sc
			}
		}
		p, err := m.Config().Effective(stream)
		var plan *ffcmd.Plan
		if err == nil {
			m.mu.Lock()
			var gpu int
			gpu, p = m.pick(stream, p)
			m.mu.Unlock()
			if src >= len(stream.Sources) {
				src = 0
			}
			plan, err = ffcmd.Build(stream, p, gpu, src, env)
		}
		if err != nil {
			m.Event(true, "%s: config error: %v", stream.Name, err)
			c.set(func(s *Status) { s.State = Failed; s.LastError = err.Error() })
			c.addLog("config error: " + err.Error())
			select {
			case <-ctx.Done():
			case <-c.restart:
			case <-time.After(30 * time.Second):
			}
			continue
		}
		started := time.Now()
		reason := m.runOnce(ctx, c, plan, src)
		if ctx.Err() != nil {
			continue
		}
		c.addLog("stopped: " + reason)
		if d := c.getStream().Decoder; (d == "" || d == "auto") && reGPUDecodeFail.MatchString(reason) {
			c.mu.Lock()
			first := !c.cpuDecode
			c.cpuDecode = true
			c.mu.Unlock()
			if first {
				m.Event(true, "%s: GPU decoding does not work for this input, switching to CPU decode + GPU encode", c.getStream().Name)
				fails = 0
			}
		}
		if reason != "manual restart" {
			m.Event(true, "%s: %s, restarting by itself", c.getStream().Name, reason)
		}
		if time.Since(started) > time.Minute {
			backoff, fails = time.Second, 0
		} else {
			fails++
		}
		// after 3 quick failures try the next source URL
		if n := len(c.getStream().Sources); fails >= 3 && n > 1 {
			src = (src + 1) % n
			m.Event(true, "%s: switched to backup source #%d", c.getStream().Name, src+1)
			fails = 0
			c.addLog(fmt.Sprintf("switching to source #%d", src+1))
		}
		c.set(func(s *Status) {
			s.State = Backoff
			s.Restarts++
			s.LastError = reason
			s.PID, s.CPU, s.MemMB, s.InKbps, s.OutKbps, s.GPUDec, s.GPUSM, s.GPUEnc, s.GPUMemMB = 0, 0, 0, 0, 0, 0, 0, 0, 0
		})
		select {
		case <-ctx.Done():
		case <-c.restart:
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// runOnce starts FFmpeg and returns the reason it ended.
func (m *Manager) runOnce(ctx context.Context, c *channel, plan *ffcmd.Plan, src int) string {
	for _, d := range plan.Dirs {
		_ = os.MkdirAll(d, 0o755)
	}
	for path, content := range plan.Files {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.WriteFile(path, []byte(content), 0o644)
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(runCtx, m.FFmpeg, plan.Args...)
	// nvidia-smi numbers cards by PCI bus; make CUDA use the same numbers
	cmd.Env = append(os.Environ(), "CUDA_DEVICE_ORDER=PCI_BUS_ID")
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	if err := cmd.Start(); err != nil {
		return "start failed: " + err.Error()
	}
	decode := "cpu"
	for _, a := range plan.Args {
		if a == "-hwaccel" {
			decode = "gpu"
		}
	}
	c.set(func(s *Status) {
		s.State, s.GPU, s.Source, s.PID, s.Since = Running, plan.GPU, src, cmd.Process.Pid, time.Now()
		s.Decode = decode
		s.InputInfo, s.OutputInfo, s.CPU, s.InKbps, s.OutKbps, s.Errors = nil, nil, 0, 0, 0, 0
	})
	c.addLog("started pid " + strconv.Itoa(cmd.Process.Pid))

	reason := make(chan string, 2)
	lim := c.getStream().Limits
	info := &infoParser{}
	var errMu sync.Mutex
	var errTimes []time.Time

	stderrDone := make(chan struct{})
	go func() { // stderr: warnings and errors
		defer close(stderrDone)
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			line := sc.Text()
			if info.feed(line) {
				continue
			}
			c.set(func(s *Status) { s.InputInfo, s.OutputInfo = info.in, info.out })
			c.addLog(line)
			if strings.HasPrefix(strings.TrimSpace(line), "Stream #") || strings.HasPrefix(line, "Input #") || strings.HasPrefix(line, "Output #") {
				continue
			}
			low := strings.ToLower(line)
			if strings.Contains(low, "error") || strings.Contains(low, "corrupt") || strings.Contains(low, "invalid") {
				errMu.Lock()
				now := time.Now()
				errTimes = append(errTimes, now)
				for len(errTimes) > 0 && now.Sub(errTimes[0]) > time.Minute {
					errTimes = errTimes[1:]
				}
				n := len(errTimes)
				errMu.Unlock()
				c.set(func(s *Status) { s.Errors = n; s.LastError = line })
				if lim.ErrorMax > 0 && n > lim.ErrorMax {
					select {
					case reason <- fmt.Sprintf("more than %d errors in a minute", lim.ErrorMax):
					default:
					}
				}
			}
		}
	}()
	go func() { // stdout: -progress key=value blocks
		parseProgress(stdout, c, lim, reason)
	}()

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		select { // let the last stderr lines reach the log first
		case <-stderrDone:
		case <-time.After(2 * time.Second):
		}
		why := c.lastProblem()
		if err != nil {
			if why != "" {
				return fmt.Sprintf("ffmpeg stopped (%s): %s", err.Error(), why)
			}
			return "ffmpeg exited: " + err.Error()
		}
		if why != "" {
			return "ffmpeg ended: " + why
		}
		return "ffmpeg ended (input finished?)"
	case r := <-reason:
		cancel()
		<-done
		return r
	case <-c.restart:
		cancel()
		<-done
		return "manual restart"
	case <-ctx.Done():
		<-done
		return "stopped"
	}
}

// autoTimingDelay is how long a channel must sit near a whole-number speed
// before the auto -itsscale fix kicks in (a var so tests can shorten it).
var autoTimingDelay = 20 * time.Second

func parseProgress(r io.Reader, c *channel, lim model.Limits, reason chan<- string) {
	sc := bufio.NewScanner(r)
	slowSince := time.Time{}
	fastSince := time.Time{}
	var fps, speed, br float64
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "fps":
			fps, _ = strconv.ParseFloat(v, 64)
		case "speed":
			speed, _ = strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "x"), 64)
		case "bitrate":
			br, _ = strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(v), "kbits/s"), 64)
		case "progress":
			f, s, b := fps, speed, br
			c.set(func(st *Status) { st.FPS, st.Speed, st.BitrateK = f, s, b })
			// A plain copy stuck well above 1x means the feed's PTS run fast
			// (common on HD H.264 channels). After it stays fast a while, set
			// -itsscale = 1/round(speed) and restart so it plays at 1x.
			if s >= 1.5 && c.timingScale() == 0 {
				st := c.getStream()
				if st.ITSScale == 0 { // copy mode comes from the profile, not st.Mode
					if fastSince.IsZero() {
						fastSince = time.Now()
					} else if time.Since(fastSince) > autoTimingDelay {
						// only when the speed sits close to a whole multiple
						// (2x, 3x, 4x), so a genuinely borderline 1.5x is left alone
						if factor := math.Round(s); factor >= 2 && factor <= 4 && math.Abs(s-factor) < 0.3 {
							c.setAutoScale(1 / factor)
							select {
							case reason <- fmt.Sprintf("auto timing fix: feed runs %.2fx, re-timing to 1x (itsscale %.3f)", s, 1/factor):
							default:
							}
							return
						}
					}
				}
			} else if s < 1.4 {
				fastSince = time.Time{}
			}
			slow := (lim.MinSpeed > 0 && s > 0 && s < lim.MinSpeed) || (lim.MinFPS > 0 && f > 0 && f < lim.MinFPS)
			if slow {
				if slowSince.IsZero() {
					slowSince = time.Now()
				} else if time.Since(slowSince) > 30*time.Second {
					select {
					case reason <- fmt.Sprintf("too slow for 30s (speed %.2f, fps %.1f)", s, f):
					default:
					}
				}
			} else {
				slowSince = time.Time{}
			}
		}
	}
}

// Touch is called when a viewer asks for a channel: it starts an on-demand
// channel and remembers the time for the idle stop.
func (m *Manager) Touch(id int) {
	m.mu.Lock()
	if m.lastView == nil {
		m.lastView = map[int]time.Time{}
	}
	m.lastView[id] = time.Now()
	_, running := m.chans[id]
	sleeping := m.sleeping[id]
	m.mu.Unlock()
	s, ok := m.find(id)
	if !ok || running || sleeping || !s.Enabled || !s.OnDemand {
		return
	}
	if err := m.Start(id); err == nil {
		m.Event(false, "%s: started on demand (a viewer connected)", s.Name)
	}
}

// IsDirect says whether viewers of this channel should be redirected to its source.
func (m *Manager) IsDirect(id int) (string, bool) {
	s, ok := m.find(id)
	if !ok || !s.DirectSource || len(s.Sources) == 0 {
		return "", false
	}
	return s.Sources[0], true
}

// scheduleLoop runs restart/stop schedules, sleep windows and the on-demand idle stop.
func (m *Manager) scheduleLoop() {
	lastMinute := -1
	for {
		time.Sleep(15 * time.Second)
		now := time.Now()
		newMinute := now.Hour()*60+now.Minute() != lastMinute
		lastMinute = now.Hour()*60 + now.Minute()
		for _, s := range m.Config().Streams {
			m.mu.Lock()
			_, running := m.chans[s.ID]
			if m.sleeping == nil {
				m.sleeping = map[int]bool{}
			}
			wasSleeping := m.sleeping[s.ID]
			last := m.lastView[s.ID]
			m.mu.Unlock()

			// sleep windows
			if model.InSleep(s.Sleep, now) {
				if !wasSleeping {
					m.mu.Lock()
					m.sleeping[s.ID] = true
					m.mu.Unlock()
					if running {
						m.Stop(s.ID)
						m.Event(false, "%s: sleep schedule, stopped", s.Name)
					}
				}
				continue
			}
			if wasSleeping {
				m.mu.Lock()
				delete(m.sleeping, s.ID)
				m.mu.Unlock()
				if s.Enabled && !s.OnDemand {
					_ = m.Start(s.ID)
					m.Event(false, "%s: sleep schedule over, started", s.Name)
				}
				continue
			}
			// restart / stop schedules (once per minute)
			if newMinute && s.Stop.Matches(now) && running {
				m.Stop(s.ID)
				m.Event(false, "%s: stop schedule", s.Name)
				continue
			}
			if newMinute && s.Restart.Matches(now) && s.Enabled {
				if running {
					_ = m.Restart(s.ID)
				} else if !s.OnDemand {
					_ = m.Start(s.ID)
				}
				m.Event(false, "%s: restart schedule", s.Name)
			}
			// on-demand: stop after 60 s without viewers
			if s.OnDemand && running && m.ViewerCount != nil && m.ViewerCount(s.ID) == 0 && time.Since(last) > 60*time.Second {
				m.Stop(s.ID)
				m.Event(false, "%s: no viewers for 60 s, stopped (on demand)", s.Name)
			}
		}
	}
}

// TuneOf converts a saved adapter to tuner settings.
func TuneOf(a model.Adapter) dvb.Tune {
	return dvb.Tune{Adapter: a.Adapter, System: a.System, FreqMHz: a.FreqMHz, Pol: a.Pol, SymbolRate: a.SymbolRate,
		Modulation: a.Modulation, LNB: a.LNB, LOF1: a.LOF1, LOF2: a.LOF2, SLOF: a.SLOF, Diseqc: a.Diseqc, StreamID: a.StreamID}
}

// DVBKey is the relay key of a tuner adapter.
func DVBKey(id int) string { return fmt.Sprintf("dvb:%d", id) }

// DVBAttach gives consumer id a local URL with the whole transponder of
// dvb://<adapter id>; the tuner is tuned on first use and shared.
func (m *Manager) DVBAttach(id int, src string, timeoutSec int) (string, error) {
	aid, err := strconv.Atoi(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(src)), "dvb://"))
	if err != nil {
		return "", fmt.Errorf("DVB input must look like dvb://<adapter id>")
	}
	a := m.Config().Adapter(aid)
	if a == nil {
		return "", fmt.Errorf("DVB adapter %d is not in the panel", aid)
	}
	if !a.Enabled {
		return "", fmt.Errorf("DVB adapter %q is disabled", a.Name)
	}
	ad := *a
	return m.Relay.AttachReader(id, DVBKey(aid), func() (io.ReadCloser, error) {
		// tuning runs in a child process: a hanging tuner driver cannot hang the panel
		first := true
		return dvb.Stream(TuneOf(ad), func(s dvb.Status) {
			m.dvbMu.Lock()
			if m.dvbStat == nil {
				m.dvbStat = map[int]dvb.Status{}
			}
			m.dvbStat[aid] = s
			m.dvbMu.Unlock()
			if s.Error != "" {
				m.Event(true, "adapter %s: %s", ad.Name, s.Error)
			} else if first && s.Lock {
				first = false
				m.Event(false, "adapter %s locked (signal %d%%, quality %d%%)", ad.Name, s.Stats.Signal, s.Stats.Quality)
			}
		})
	}, timeoutSec)
}

// DVBStatus is the last report of the tuner helper of an adapter.
func (m *Manager) DVBStatus(aid int) (dvb.Status, bool) {
	m.dvbMu.Lock()
	defer m.dvbMu.Unlock()
	s, ok := m.dvbStat[aid]
	return s, ok
}
