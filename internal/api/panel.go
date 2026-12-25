package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"tcpanel/internal/supervisor"
	"time"

	"tcpanel/internal/detect"
	"tcpanel/internal/ffcmd"
	"tcpanel/internal/model"
	"tcpanel/internal/network"
	"tcpanel/internal/scan"
	"tcpanel/internal/sysinfo"
)

// Panel holds what the panel pages need besides the supervisor.
type Panel struct {
	NetPath  string // /var/lib/tcpanel/network.json
	LogoDir  string // /var/lib/tcpanel/logos
	Net      *network.Monitor
	Sys      *sysinfo.Sampler
	FFmpegCL string
}

func (s *Server) panelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/dashboard", s.auth(s.dashboard))
	mux.HandleFunc("GET /api/config", s.auth(s.getConfig))
	mux.HandleFunc("POST /api/streams", s.auth(s.saveStream))
	mux.HandleFunc("PUT /api/streams/{id}", s.auth(s.saveStream))
	mux.HandleFunc("DELETE /api/streams/{id}", s.auth(s.deleteStream))
	mux.HandleFunc("POST /api/profiles", s.auth(s.saveProfile))
	mux.HandleFunc("PUT /api/profiles/{id}", s.auth(s.saveProfile))
	mux.HandleFunc("DELETE /api/profiles/{id}", s.auth(s.deleteProfile))
	mux.HandleFunc("POST /api/categories", s.auth(s.saveCategory))
	mux.HandleFunc("DELETE /api/categories/{id}", s.auth(s.deleteCategory))
	mux.HandleFunc("POST /api/bouquets", s.auth(s.saveBouquet))
	mux.HandleFunc("DELETE /api/bouquets/{id}", s.auth(s.deleteBouquet))
	mux.HandleFunc("POST /api/audio-presets", s.auth(s.saveAudioPreset))
	mux.HandleFunc("DELETE /api/audio-presets/{id}", s.auth(s.deleteAudioPreset))
	mux.HandleFunc("POST /api/preview", s.auth(s.preview))
	mux.HandleFunc("GET /api/logos", s.auth(s.listLogos))
	mux.HandleFunc("POST /api/logos", s.auth(s.uploadLogo))
	mux.HandleFunc("DELETE /api/logos/{name}", s.auth(s.deleteLogo))
	mux.HandleFunc("GET /api/logos/{name}/image", s.auth(s.logoImage))
	mux.HandleFunc("POST /api/split", s.auth(s.split))
	s.dvbRoutes(mux)
	mux.HandleFunc("GET /api/network", s.auth(s.getNetwork))
	mux.HandleFunc("POST /api/network", s.auth(s.saveNetwork))
	mux.HandleFunc("GET /api/events", s.auth(s.events))
	mux.HandleFunc("POST /api/restart-all", s.auth(s.restartAll))
	mux.HandleFunc("GET /api/diagnostics", s.auth(s.diagnostics))
	mux.HandleFunc("POST /api/diagnostics/send", s.auth(s.sendDiagnostics))
	mux.HandleFunc("GET /api/remote", s.auth(s.remoteStatus))
	mux.HandleFunc("POST /api/remote", s.auth(s.remoteAction))
}

func readJSON(w http.ResponseWriter, r *http.Request, v any, max int64) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, max)).Decode(v); err != nil {
		http.Error(w, "bad json: "+err.Error(), 400)
		return false
	}
	return true
}

// ---------------------------------------------------------------- dashboard

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	st := network.LoadSettings(s.Panel.NetPath)
	cards := s.Panel.Net.Cards(st)
	var in, out float64
	hasIn, hasOut := false, false
	for _, c := range cards {
		if c.Role == network.RoleInput {
			in += c.RxMbps
			hasIn = true
		}
		if c.Role == network.RoleOutput {
			out += c.TxMbps
			hasOut = true
		}
	}
	if !hasIn || !hasOut { // roles not set yet: whole server
		for _, c := range cards {
			if !hasIn {
				in += c.RxMbps
			}
			if !hasOut {
				out += c.TxMbps
			}
		}
	}
	statuses := s.Mgr.Statuses()
	cfg := s.Mgr.Config()
	for i := range statuses {
		st := &statuses[i]
		sc := cfg.Stream(st.ID)
		if sc == nil || st.State != "running" {
			continue
		}
		nv := 1
		if p, err := cfg.Effective(*sc); err == nil && (p.Mode == model.ModeTranscode || p.Mode == model.ModeLogo) && len(p.Video) > 0 {
			nv = len(p.Video)
		}
		var out float64
		measured := false
		for _, o := range sc.Outputs {
			if o.Type != model.OutHTTPTS {
				continue
			}
			for v := 0; v < nv; v++ {
				if o.Variant < 0 || o.Variant == v {
					out += s.Hub.Kbps(ffcmd.HTTPTSPort(s.Mgr.Env, st.ID, v))
					measured = true
				}
			}
		}
		if measured {
			st.OutKbps, st.OutMeasured = out, "http_ts"
		} else if st.OutKbps > 0 {
			st.OutMeasured = "files"
		}
	}
	assigned := map[int]int{}
	live, alerts := 0, 0
	for _, x := range statuses {
		if x.State == "running" {
			live++
		}
		if x.State == "error" || x.State == "restarting" {
			alerts++
		}
		if x.GPU >= 0 && x.State != "stopped" {
			assigned[x.GPU]++
		}
	}
	writeJSON(w, map[string]any{
		"live": live, "configured": len(statuses), "alerts": alerts,
		"input_mbps": in, "output_mbps": out, "roles_set": hasIn && hasOut,
		"gpus": ffcmd.QueryGPUs(), "assigned": assigned, "streams": statuses,
		"cards": cards, "events": first(s.Mgr.Events(), 8),
		"ffmpeg": ffcmd.Probe(s.Mgr.FFmpeg), "stream_listen": streamListen(s), "version": s.Version,
		"cpu": s.Panel.Sys.Get(),
	})
}

// streamListen is where viewers fetch HLS/HTTP-TS (stream port, or the panel port).
func streamListen(s *Server) string {
	c := s.Settings.Get()
	if c.StreamListen != "" {
		return c.StreamListen
	}
	return c.PanelListen
}

func first[T any](a []T, n int) []T {
	if len(a) > n {
		return a[:n]
	}
	return a
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.Mgr.Events()) }

func (s *Server) restartAll(w http.ResponseWriter, r *http.Request) {
	s.Mgr.RestartAll()
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- config

type logoInfo struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	UsedBy int    `json:"used_by"`
}

func (s *Server) logos(cfg *model.Config) []logoInfo {
	ents, _ := os.ReadDir(s.Panel.LogoDir)
	var out []logoInfo
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".png") {
			continue
		}
		p := filepath.Join(s.Panel.LogoDir, e.Name())
		n := 0
		for _, st := range cfg.Streams {
			if eff, err := cfg.Effective(st); err == nil && eff.Overlay != nil && eff.Overlay.Image == p {
				n++
			}
		}
		out = append(out, logoInfo{strings.TrimSuffix(e.Name(), ".png"), p, n})
	}
	return out
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.Mgr.Config()
	st := network.LoadSettings(s.Panel.NetPath)
	writeJSON(w, map[string]any{
		"profiles": cfg.Profiles, "streams": cfg.Streams, "audio_presets": cfg.AudioPresets,
		"categories": cfg.Categories, "bouquets": cfg.Bouquets,
		"logos": s.logos(cfg), "gpus": ffcmd.QueryGPUs(), "cards": s.Panel.Net.Cards(st),
		"tie_to_card": st.TieStreamToCard, "ffmpeg": ffcmd.Probe(s.Mgr.FFmpeg),
		"stream_listen": streamListen(s),
	})
}

func (s *Server) saveStream(w http.ResponseWriter, r *http.Request) {
	var st model.Stream
	if !readJSON(w, r, &st, 1<<20) {
		return
	}
	if idStr := r.PathValue("id"); idStr != "" {
		id, err := strconv.Atoi(idStr)
		if err != nil {
			http.Error(w, "bad id", 400)
			return
		}
		st.ID = id
	}
	st.Name = strings.TrimSpace(st.Name)
	if st.Name == "" {
		http.Error(w, "channel name is empty", 400)
		return
	}
	var clean []string
	for _, src := range st.Sources {
		if src = strings.TrimSpace(src); src != "" {
			// Astra-style program pick in the address: udp://...#pnr=5002
			// (also #program=). Move it to st.Program and drop it from the URL.
			if base, pnr, ok := splitPNR(src); ok {
				src = base
				if st.Program == 0 {
					st.Program = pnr
				}
			}
			clean = append(clean, normalizeSource(src))
		}
	}
	if len(clean) == 0 {
		http.Error(w, "source address is empty", 400)
		return
	}
	st.Sources = clean
	if st.Overlay != nil && st.Overlay.Image != "" && filepath.Dir(st.Overlay.Image) != s.Panel.LogoDir {
		http.Error(w, "logo must come from the logo library", 400)
		return
	}
	if ns := network.LoadSettings(s.Panel.NetPath); ns.TieStreamToCard {
		astraCard := regexp.MustCompile(`^(udp|rtp)://[A-Za-z][A-Za-z0-9_.\-]*@`).MatchString(clean[0]) // card named in the URL
		if k := detect.Detect(clean[0]); (k == detect.UDPMulticast) && st.InputNIC == "" && !astraCard {
			http.Error(w, "choose the card to read this multicast from ('tie each stream to its card' is on)", 400)
			return
		}
		for _, o := range st.Outputs {
			if o.Type == model.OutUDP && o.NIC == "" && isMulticastURL(o.URL) {
				http.Error(w, "choose the send-out card for "+o.URL, 400)
				return
			}
		}
	}
	// try the command before saving, so a broken channel is never stored
	if _, err := s.Mgr.PreviewPlan(st); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	isNew := st.ID == 0
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		if isNew {
			st.ID = c.NextStreamID()
			c.Streams = append(c.Streams, st)
			return nil
		}
		old := c.Stream(st.ID)
		if old == nil {
			return fmt.Errorf("stream %d not found", st.ID)
		}
		*old = st
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.ensureHTTPTS(st)
	if r.URL.Query().Get("start") == "1" && st.Enabled {
		_ = s.Mgr.Start(st.ID)
	}
	s.Mgr.Event(false, "%s: saved", st.Name)
	writeJSON(w, st)
}

// ensureHTTPTS opens the loopback ports of a (new) HTTP-TS output.
func (s *Server) ensureHTTPTS(st model.Stream) {
	nv := 1
	if p, err := s.Mgr.Config().Effective(st); err == nil && len(p.Video) > 0 &&
		(p.Mode == model.ModeTranscode || p.Mode == model.ModeLogo) {
		nv = len(p.Video)
	}
	for _, o := range st.Outputs {
		if o.Type != model.OutHTTPTS {
			continue
		}
		for v := 0; v < nv; v++ {
			if o.Variant < 0 || o.Variant == v {
				_ = s.Hub.Listen(ffcmd.HTTPTSPort(s.Mgr.Env, st.ID, v))
			}
		}
	}
}

func isMulticastURL(u string) bool {
	k := detect.Detect(u)
	return k == detect.UDPMulticast
}

// normalizeSource turns "239.1.1.1:1234" into "udp://@239.1.1.1:1234".
// splitPNR pulls an Astra-style program selector (#pnr=N or #program=N) off an
// input URL. It returns the URL without the fragment, the program number, and
// whether one was found.
func splitPNR(src string) (string, int, bool) {
	i := strings.Index(src, "#")
	if i < 0 {
		return src, 0, false
	}
	frag := src[i+1:]
	for _, key := range []string{"pnr=", "program=", "sid="} {
		if strings.HasPrefix(strings.ToLower(frag), key) {
			if n, err := strconv.Atoi(strings.TrimSpace(frag[len(key):])); err == nil && n > 0 {
				return src[:i], n, true
			}
		}
	}
	return src, 0, false
}

func normalizeSource(src string) string {
	if !strings.Contains(src, "://") && !strings.HasPrefix(src, "/") && !strings.HasPrefix(src, "decklink:") {
		if host, _, err := net.SplitHostPort(src); err == nil && net.ParseIP(host) != nil {
			if net.ParseIP(host).IsMulticast() {
				return "udp://@" + src
			}
			return "udp://" + src
		}
	}
	return src
}

func (s *Server) deleteStream(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		http.Error(w, "bad id", 400)
		return
	}
	s.Mgr.Stop(id)
	err = s.Mgr.UpdateConfig(func(c *model.Config) error {
		for i, st := range c.Streams {
			if st.ID == id {
				c.Streams = append(c.Streams[:i], c.Streams[i+1:]...)
				return nil
			}
		}
		return fmt.Errorf("stream %d not found", id)
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) saveProfile(w http.ResponseWriter, r *http.Request) {
	var p model.Profile
	if !readJSON(w, r, &p, 1<<20) {
		return
	}
	if idStr := r.PathValue("id"); idStr != "" {
		p.ID, _ = strconv.Atoi(idStr)
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		http.Error(w, "profile name is empty", 400)
		return
	}
	// check the profile builds a valid command
	test := model.Stream{ID: 1, Name: "test", Sources: []string{"udp://@239.0.0.1:1234"}, Custom: &p,
		Outputs: []model.Output{{Type: model.OutHLS}}}
	if p.Mode == model.ModeLogo {
		test.Custom.Mode = model.ModeTranscode
	}
	if _, err := s.Mgr.PreviewPlan(test); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	isNew := p.ID == 0
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		if isNew {
			p.ID = c.NextProfileID()
			c.Profiles = append(c.Profiles, p)
			return nil
		}
		old := c.Profile(p.ID)
		if old == nil {
			return fmt.Errorf("profile %d not found", p.ID)
		}
		*old = p
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, p)
}

func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		http.Error(w, "bad id", 400)
		return
	}
	err = s.Mgr.UpdateConfig(func(c *model.Config) error {
		for _, st := range c.Streams {
			if st.Custom == nil && st.ProfileID == id {
				return fmt.Errorf("profile is used by %q; change that channel first", st.Name)
			}
		}
		for i, p := range c.Profiles {
			if p.ID == id {
				c.Profiles = append(c.Profiles[:i], c.Profiles[i+1:]...)
				return nil
			}
		}
		return errors.New("profile not found")
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) saveAudioPreset(w http.ResponseWriter, r *http.Request) {
	var a model.AudioPreset
	if !readJSON(w, r, &a, 8192) {
		return
	}
	a.Name = strings.TrimSpace(a.Name)
	switch a.Codec {
	case "aac", "ac3", "libmp3lame", "libfdk_aac", "copy":
	default:
		http.Error(w, "codec must be aac, ac3, libmp3lame or copy", 400)
		return
	}
	if a.Name == "" {
		http.Error(w, "name is empty", 400)
		return
	}
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		if a.ID == 0 {
			for _, x := range c.AudioPresets {
				if x.ID >= a.ID {
					a.ID = x.ID + 1
				}
			}
			if a.ID == 0 {
				a.ID = 1
			}
			c.AudioPresets = append(c.AudioPresets, a)
			return nil
		}
		for i := range c.AudioPresets {
			if c.AudioPresets[i].ID == a.ID {
				c.AudioPresets[i] = a
				return nil
			}
		}
		return errors.New("preset not found")
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, a)
}

func (s *Server) deleteAudioPreset(w http.ResponseWriter, r *http.Request) {
	id, _ := idOf(r)
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		for i, x := range c.AudioPresets {
			if x.ID == id {
				c.AudioPresets = append(c.AudioPresets[:i], c.AudioPresets[i+1:]...)
				return nil
			}
		}
		return errors.New("preset not found")
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- preview

func (s *Server) preview(w http.ResponseWriter, r *http.Request) {
	var st model.Stream
	if !readJSON(w, r, &st, 1<<20) {
		return
	}
	for i := range st.Sources {
		st.Sources[i] = normalizeSource(strings.TrimSpace(st.Sources[i]))
	}
	kind := ""
	if len(st.Sources) > 0 {
		kind = string(detect.Detect(st.Sources[0]))
	}
	eff, effErr := s.Mgr.Config().Effective(st)
	plan, err := s.Mgr.PreviewPlan(st)
	resp := map[string]any{"kind": kind, "steps": steps(eff, st, plan)}
	if err != nil {
		resp["error"] = err.Error()
	} else if effErr == nil {
		resp["preview"] = Preview(plan.Args)
		resp["gpu"] = plan.GPU
	}
	writeJSON(w, resp)
}

type step struct {
	Text string `json:"text"`
	Tag  string `json:"tag,omitempty"` // GPU / CPU
}

func steps(p model.Profile, s model.Stream, plan *ffcmd.Plan) []step {
	on := "CPU"
	if plan != nil && plan.GPU >= 0 {
		on = "GPU"
	}
	out := []step{{Text: "Read the input"}}
	switch p.Mode {
	case model.ModeTranscode, model.ModeLogo:
		if on == "GPU" && s.Decoder == "cpu" {
			out = append(out, step{"Decode video", "CPU"}, step{"Upload to the GPU", "GPU"})
		} else {
			out = append(out, step{"Decode video", on})
		}
		if p.Deinterlace {
			out = append(out, step{"Deinterlace", on})
		}
		if p.Delogo != nil && p.Delogo.W > 0 {
			out = append(out, step{"Remove old logo (delogo)", "CPU"})
		}
		if p.OverlayText != nil && p.OverlayText.Text != "" {
			out = append(out, step{"Draw text", "CPU"})
		}
		out = append(out, step{fmt.Sprintf("Scale to each variant (%d)", len(p.Video)), on})
		if p.Mode == model.ModeLogo {
			out = append(out, step{"Add the logo", on})
		}
		out = append(out, step{"Encode video", on})
		if len(p.Audio) > 0 {
			out = append(out, step{Text: "Re-encode the audio"})
		} else {
			out = append(out, step{Text: "Copy the audio"})
		}
	case model.ModeAudioOnly:
		out = append(out, step{Text: "Copy the video as it is"}, step{Text: "Re-encode the audio"})
	default:
		out = append(out, step{Text: "Copy video and audio as they are"})
	}
	out = append(out, step{Text: fmt.Sprintf("Send to %d output(s)", len(s.Outputs))})
	return out
}

// ---------------------------------------------------------------- logos

var logoName = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,40}$`)

func (s *Server) listLogos(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.logos(s.Mgr.Config()))
}

func (s *Server) uploadLogo(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 3<<20)
	if err := r.ParseMultipartForm(3 << 20); err != nil {
		http.Error(w, "file too big (max 2 MB)", 400)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if !logoName.MatchString(name) {
		http.Error(w, "logo name: letters, digits, - and _ only", 400)
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "no file", 400)
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2<<20+1))
	if err != nil || len(b) > 2<<20 {
		http.Error(w, "file too big (max 2 MB)", 400)
		return
	}
	if !bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
		http.Error(w, "only PNG files (transparent background works best)", 400)
		return
	}
	_ = os.MkdirAll(s.Panel.LogoDir, 0o750)
	if err := os.WriteFile(filepath.Join(s.Panel.LogoDir, name+".png"), b, 0o640); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.Mgr.Event(false, "logo %s uploaded", name)
	writeJSON(w, logoInfo{Name: name, Path: filepath.Join(s.Panel.LogoDir, name+".png")})
}

func (s *Server) deleteLogo(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !logoName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	for _, l := range s.logos(s.Mgr.Config()) {
		if l.Name == name && l.UsedBy > 0 {
			http.Error(w, fmt.Sprintf("logo is used by %d channel(s)", l.UsedBy), 400)
			return
		}
	}
	if err := os.Remove(filepath.Join(s.Panel.LogoDir, name+".png")); err != nil {
		http.Error(w, "not found", 404)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) logoImage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !logoName.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	http.ServeFile(w, r, filepath.Join(s.Panel.LogoDir, name+".png"))
}

// ---------------------------------------------------------------- scan + split

func (s *Server) scanInput(w http.ResponseWriter, r *http.Request) {
	var q struct {
		URL     string `json:"url"`
		NIC     string `json:"nic"`
		Seconds int    `json:"seconds"`
	}
	if !readJSON(w, r, &q, 8192) {
		return
	}
	u := normalizeSource(strings.TrimSpace(q.URL))
	if u == "" || strings.ContainsAny(u, "\n\r\x00") || strings.HasPrefix(u, "-") {
		http.Error(w, "bad address", 400)
		return
	}
	low := strings.ToLower(u)
	if strings.HasPrefix(low, "dvb://") {
		tmp := -int(time.Now().UnixNano()%1000000000) - 1
		lu, err := s.Mgr.DVBAttach(tmp, u, 10)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		defer s.Mgr.Relay.Detach(tmp)
		u, q.NIC = lu, ""
		// the tuner takes a few seconds to lock; wait for a lock AND real data
		// before scanning, or ffprobe reads an empty stream and finds nothing.
		aid, _ := strconv.Atoi(strings.TrimPrefix(low, "dvb://"))
		key := supervisor.DVBKey(aid)
		deadline := time.Now().Add(15 * time.Second)
		locked := false
		for time.Now().Before(deadline) {
			if st, ok := s.Mgr.DVBStatus(aid); ok {
				if st.Error != "" {
					http.Error(w, "tuner: "+st.Error, 502)
					return
				}
				kb, _ := s.Mgr.Relay.KbpsKey(key)
				if st.Lock && kb > 0 {
					locked = true
					break
				}
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
		if !locked {
			http.Error(w, "tuner locked but no data arrived. Try Scan again, or check the transponder values.", 502)
			return
		}
		if q.Seconds < 8 {
			q.Seconds = 8 // a transponder has many programs; give the scan time
		}
	} else if strings.HasPrefix(low, "udp://") || strings.HasPrefix(low, "rtp://") {
		if q.NIC != "" && !net4(q.NIC) {
			http.Error(w, "bad card address", 400)
			return
		}
		ru, nicIP, err := ffcmd.ResolveUDP(u, q.NIC, 10) // give up after 10 s without packets
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		// read through the shared reader, so a scan does not steal packets
		// from running channels on the same unicast port (and vice versa)
		tmp := -int(time.Now().UnixNano()%1000000000) - 1
		lu, err := s.Mgr.Relay.Attach(tmp, ru, nicIP, 10)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		defer s.Mgr.Relay.Detach(tmp)
		u, q.NIC = lu, ""
	}
	if q.Seconds <= 0 || q.Seconds > 15 {
		q.Seconds = 5
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	var res *scan.Result
	var err error
	if strings.HasPrefix(low, "dvb://") {
		res, err = scan.RunReader(ctx, u, q.NIC, q.Seconds) // our own TS reader (ffprobe hangs on live)
	} else {
		res, err = scan.Run(ctx, s.FFprobe, s.Mgr.FFmpeg, u, q.Seconds)
	}
	if err != nil {
		msg := err.Error()
		if strings.HasPrefix(low, "dvb://") {
			if aid, e := strconv.Atoi(strings.TrimPrefix(low, "dvb://")); e == nil {
				if st, ok := s.Mgr.DVBStatus(aid); ok && st.Error != "" {
					s.Mgr.Event(true, "DVB scan: tuner error: %s", st.Error)
					http.Error(w, "tuner: "+st.Error, 502)
					return
				}
				if kb, _ := s.Mgr.Relay.KbpsKey(supervisor.DVBKey(aid)); kb > 0 {
					s.Mgr.Event(true, "DVB scan: locked at %.0f kbps but reading programs failed: %s", kb, msg)
					http.Error(w, fmt.Sprintf("Locked and data is flowing (%.0f kbps) but no programs could be read. Detail: %s", kb, msg), 502)
					return
				}
			}
			s.Mgr.Event(true, "DVB scan failed: %s", msg)
			http.Error(w, "The tuner did not deliver a readable stream. Detail: "+msg, 502)
			return
		}
		if strings.HasPrefix(low, "udp://") || strings.HasPrefix(low, "rtp://") {
			_, port, _ := strings.Cut(strings.SplitN(strings.TrimPrefix(strings.TrimPrefix(low, "udp://"), "rtp://"), "?", 2)[0], ":")
			msg = "No UDP packets arrived in 10 seconds. Is something sending to this address and port? Check on the server: ss -ulpn | grep " + port +
				"  (if XUI or Astra already reads this unicast port, only one program gets the packets: send it to a multicast group instead)"
		}
		http.Error(w, msg, 502)
		return
	}
	// names (ffprobe often stops before the SDT arrives) and scrambled channels:
	// read the raw TS ourselves — not needed for dvb:// (RunReader already did it)
	missing := strings.HasPrefix(u, "udp://") && !strings.HasPrefix(low, "dvb://")
	for _, p := range res.Programs {
		if p.Name == "" && p.Number > 0 {
			missing = true
		}
	}
	if missing {
		if info, err := scan.ReadInfo(ctx, u, q.NIC, 4*time.Second); err == nil {
			for i := range res.Programs {
				p := &res.Programs[i]
				if sv, ok := info.Services[p.Number]; ok {
					if p.Name == "" {
						p.Name = sv.Name
					}
					if p.Provider == "" {
						p.Provider = sv.Provider
					}
				}
				p.Scrambled, p.Encrypted = info.Scrambled[p.Number], info.CA[p.Number]
				if pm := info.PMT[p.Number]; pm != nil {
					p.PMT = pm
					for _, id := range pm.CAIDs {
						p.CAS = append(p.CAS, fmt.Sprintf("%04x", id))
					}
				}
			}
		}
	}
	res.URL = normalizeSource(strings.TrimSpace(q.URL))
	writeJSON(w, res)
}

type splitReq struct {
	URL      string `json:"url"`
	InputNIC string `json:"input_nic"`
	Mode     string `json:"mode"` // copy, audio, transcode
	Prefix   string `json:"prefix"`
	First    string `json:"first_output"` // udp://239.20.1.1:5000
	Step     string `json:"step"`         // port or ip
	OutNIC   string `json:"output_nic"`
	Profile  int    `json:"profile_id"` // for transcode
	GPU      string `json:"gpu"`
	Programs []struct {
		Program   int    `json:"program"`
		Name      string `json:"name"`
		Output    string `json:"output"`     // udp, http_ts, hls, http_ts+hls (default: http_ts)
		Force     bool   `json:"force"`      // add even if this channel is already in the panel
		VideoPID  int    `json:"video_pid"`  // from the scan: this program's video PID
		AudioPIDs []int  `json:"audio_pids"` // from the scan: this program's audio PIDs
	} `json:"programs"`
	Start bool `json:"start"`
}

func (s *Server) split(w http.ResponseWriter, r *http.Request) {
	var q splitReq
	if !readJSON(w, r, &q, 1<<20) {
		return
	}
	if len(q.Programs) == 0 {
		http.Error(w, "no channels selected", 400)
		return
	}
	first := strings.TrimSpace(q.First)
	if !strings.Contains(first, "://") {
		first = "udp://" + first
	}
	host, portS, err := net.SplitHostPort(strings.TrimPrefix(strings.SplitN(first, "?", 2)[0], "udp://"))
	ip := net.ParseIP(host).To4()
	port, perr := strconv.Atoi(portS)
	anyUDP := false
	for _, p := range q.Programs {
		if p.Output == "udp" { // empty output now defaults to HTTP-TS, not UDP
			anyUDP = true
		}
	}
	if !anyUDP { // no UDP outputs: the address is not used
		ip, port, err, perr = net.IPv4(239, 0, 0, 1).To4(), 1, nil, nil
	}
	if err != nil || ip == nil || perr != nil || port < 1 || port > 65535 {
		http.Error(w, "first output address must look like udp://239.20.1.1:5000", 400)
		return
	}
	cfg := s.Mgr.Config()
	var news []model.Stream
	type skip struct {
		Program int    `json:"program"`
		Name    string `json:"name"`
		ID      int    `json:"id"`
		Reason  string `json:"reason"`
	}
	var skipped []skip
	udpN := 0 // UDP addresses are numbered only over the channels that go out as UDP
	for _, p := range q.Programs {
		if !p.Force {
			nm := strings.TrimSpace(p.Name)
			if nm == "" {
				nm = fmt.Sprintf("Program %d", p.Program)
			}
			if id, why := existingChannel(cfg, q.URL, p.Program, q.Prefix+nm); id > 0 {
				skipped = append(skipped, skip{p.Program, nm, id, why})
				continue
			}
		}
		outKind := p.Output
		if outKind == "" {
			outKind = "http_ts" // default output is HTTP-TS; UDP is opt-in
		}
		var outs []model.Output
		switch outKind {
		case "http_ts":
			outs = []model.Output{{Type: model.OutHTTPTS, NIC: q.OutNIC}}
		case "hls":
			outs = []model.Output{{Type: model.OutHLS, Variant: -1, NIC: q.OutNIC}}
		case "http_ts+hls":
			outs = []model.Output{{Type: model.OutHTTPTS, NIC: q.OutNIC}, {Type: model.OutHLS, Variant: -1, NIC: q.OutNIC}}
		case "udp":
		default:
			http.Error(w, "output must be udp, http_ts, hls or http_ts+hls", 400)
			return
		}
		i := udpN
		if outKind == "udp" {
			udpN++
		}
		oip, oport := make(net.IP, 4), port
		copy(oip, ip)
		if q.Step == "ip" {
			v := uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
			v += uint32(i)
			oip = net.IPv4(byte(v>>24), byte(v>>16), byte(v>>8), byte(v)).To4()
		} else {
			oport = port + i
			if oport > 65535 {
				http.Error(w, "too many channels for this port range", 400)
				return
			}
		}
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = fmt.Sprintf("Program %d", p.Program)
		}
		st := model.Stream{Name: q.Prefix + name, Enabled: true, Sources: []string{normalizeSource(q.URL)},
			InputNIC: q.InputNIC, Program: p.Program, VideoPID: p.VideoPID, AudioPIDs: p.AudioPIDs, GPU: model.GPUChoice(q.GPU),
			ServiceID: p.Program, ServiceName: name,
			Outputs: outs}
		if outKind == "udp" {
			st.Outputs = []model.Output{{Type: model.OutUDP, URL: fmt.Sprintf("udp://%s:%d", oip, oport), NIC: q.OutNIC}}
		}
		switch q.Mode {
		case "audio":
			st.Custom = &model.Profile{Name: "split-audio", Mode: model.ModeAudioOnly,
				Audio: []model.AudioEncoder{{Codec: "aac", BitrateKbps: 128}}, AudioChannels: 2, AudioSampleRate: 48000}
		case "transcode":
			if cfg.Profile(q.Profile) == nil {
				http.Error(w, "choose a video profile for GPU transcode", 400)
				return
			}
			st.ProfileID = q.Profile
		default:
			st.Custom = &model.Profile{Name: "split-copy", Mode: model.ModeCopy}
		}
		if _, err := s.Mgr.PreviewPlan(st); err != nil {
			http.Error(w, fmt.Sprintf("%s: %v", name, err), 400)
			return
		}
		news = append(news, st)
	}
	var ids []int
	err = s.Mgr.UpdateConfig(func(c *model.Config) error {
		for _, st := range news {
			st.ID = c.NextStreamID()
			ids = append(ids, st.ID)
			c.Streams = append(c.Streams, st)
		}
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if q.Start {
		for _, id := range ids {
			_ = s.Mgr.Start(id)
		}
	}
	s.Mgr.Event(false, "split %s into %d channels (%d already there, skipped)", q.URL, len(ids), len(skipped))
	writeJSON(w, map[string]any{"created": ids, "skipped": skipped})
}

// SourceKey makes inputs comparable: for UDP/RTP only the address and port
// count (udp://eno3@1.2.3.4:5, udp://@1.2.3.4:5?x=1 and 1.2.3.4:5 are the same).
func SourceKey(src string) string {
	src = strings.ToLower(strings.TrimSpace(normalizeSource(strings.TrimSpace(src))))
	scheme, rest, ok := strings.Cut(src, "://")
	if !ok || (scheme != "udp" && scheme != "rtp") {
		return src
	}
	rest, _, _ = strings.Cut(rest, "?")
	if _, after, found := strings.Cut(rest, "@"); found {
		rest = after
	}
	return "udp://" + rest
}

// existingChannel finds a channel that already carries this program of this
// input, or has this name. It returns its id and why it matched.
func existingChannel(cfg *model.Config, src string, program int, name string) (int, string) {
	key := SourceKey(src)
	for _, st := range cfg.Streams {
		for _, u := range st.Sources {
			if SourceKey(u) == key && st.Program == program {
				return st.ID, "same input and program"
			}
		}
	}
	for _, st := range cfg.Streams {
		if strings.EqualFold(strings.TrimSpace(st.Name), strings.TrimSpace(name)) {
			return st.ID, "same name"
		}
	}
	return 0, ""
}

// ---------------------------------------------------------------- network

func (s *Server) getNetwork(w http.ResponseWriter, r *http.Request) {
	st := network.LoadSettings(s.Panel.NetPath)
	writeJSON(w, map[string]any{"settings": st, "cards": s.Panel.Net.Cards(st), "rules": network.Rules(st)})
}

func (s *Server) saveNetwork(w http.ResponseWriter, r *http.Request) {
	var st network.Settings
	if !readJSON(w, r, &st, 65536) {
		return
	}
	if err := network.SaveSettings(s.Panel.NetPath, st); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.Mgr.Event(false, "network protection settings changed")
	writeJSON(w, map[string]any{"ok": true, "rules": network.Rules(st)})
}

// ---------------------------------------------------------------- categories, bouquets

// saveCategory adds or renames a category; renaming updates every channel in it.
func (s *Server) saveCategory(w http.ResponseWriter, r *http.Request) {
	var q model.Category
	if !readJSON(w, r, &q, 4096) {
		return
	}
	q.Name = strings.TrimSpace(q.Name)
	if q.Name == "" || len(q.Name) > 60 {
		http.Error(w, "name: 1-60 characters", 400)
		return
	}
	switch q.Type {
	case "", "live", "movie", "series", "radio":
	default:
		http.Error(w, "type must be live, movie, series or radio", 400)
		return
	}
	if q.Type == "" {
		q.Type = "live"
	}
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		for _, x := range c.Categories {
			if strings.EqualFold(x.Name, q.Name) && x.ID != q.ID {
				return errors.New("a category with this name exists")
			}
		}
		if q.ID == 0 {
			for _, x := range c.Categories {
				if x.ID >= q.ID {
					q.ID = x.ID + 1
				}
			}
			if q.ID == 0 {
				q.ID = 1
			}
			c.Categories = append(c.Categories, q)
			return nil
		}
		for i := range c.Categories {
			if c.Categories[i].ID == q.ID {
				old := c.Categories[i].Name
				c.Categories[i] = q
				for k := range c.Streams {
					if c.Streams[k].Category == old {
						c.Streams[k].Category = q.Name
					}
				}
				return nil
			}
		}
		return errors.New("category not found")
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, q)
}

func (s *Server) deleteCategory(w http.ResponseWriter, r *http.Request) {
	id, _ := idOf(r)
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		for i, x := range c.Categories {
			if x.ID == id {
				for k := range c.Streams {
					if c.Streams[k].Category == x.Name {
						c.Streams[k].Category = ""
					}
				}
				c.Categories = append(c.Categories[:i], c.Categories[i+1:]...)
				return nil
			}
		}
		return errors.New("category not found")
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

// saveBouquet adds or renames a bouquet; Streams (ids) sets which channels are in it.
func (s *Server) saveBouquet(w http.ResponseWriter, r *http.Request) {
	var q struct {
		model.Bouquet
		Streams []int `json:"streams"`
	}
	if !readJSON(w, r, &q, 1<<16) {
		return
	}
	q.Name = strings.TrimSpace(q.Name)
	if q.Name == "" || len(q.Name) > 60 {
		http.Error(w, "name: 1-60 characters", 400)
		return
	}
	in := map[int]bool{}
	for _, id := range q.Streams {
		in[id] = true
	}
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		oldName := ""
		if q.ID == 0 {
			for _, x := range c.Bouquets {
				if strings.EqualFold(x.Name, q.Name) {
					return errors.New("a bouquet with this name exists")
				}
				if x.ID >= q.ID {
					q.ID = x.ID + 1
				}
			}
			if q.ID == 0 {
				q.ID = 1
			}
			c.Bouquets = append(c.Bouquets, q.Bouquet)
		} else {
			found := false
			for i := range c.Bouquets {
				if c.Bouquets[i].ID == q.ID {
					oldName, c.Bouquets[i].Name, found = c.Bouquets[i].Name, q.Name, true
				}
			}
			if !found {
				return errors.New("bouquet not found")
			}
		}
		for k := range c.Streams {
			var keep []string
			for _, b := range c.Streams[k].Bouquets {
				if b != oldName && b != q.Name {
					keep = append(keep, b)
				}
			}
			if in[c.Streams[k].ID] {
				keep = append(keep, q.Name)
			}
			c.Streams[k].Bouquets = keep
		}
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, q.Bouquet)
}

func (s *Server) deleteBouquet(w http.ResponseWriter, r *http.Request) {
	id, _ := idOf(r)
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		for i, x := range c.Bouquets {
			if x.ID == id {
				for k := range c.Streams {
					var keep []string
					for _, b := range c.Streams[k].Bouquets {
						if b != x.Name {
							keep = append(keep, b)
						}
					}
					c.Streams[k].Bouquets = keep
				}
				c.Bouquets = append(c.Bouquets[:i], c.Bouquets[i+1:]...)
				return nil
			}
		}
		return errors.New("bouquet not found")
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}
