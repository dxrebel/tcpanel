package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"tcpanel/internal/dvb"
	"tcpanel/internal/model"
	"tcpanel/internal/supervisor"
)

// dvbProbe polls tuner signal/busy in a CHILD process, so a driver hang can
// never stop the panel. After one hang it stops until the panel restarts.
type dvbProbe struct {
	mu      sync.Mutex
	self    string
	res     map[int]dvb.Probe
	at      time.Time
	stalled bool
	ran     bool
}

var probe = &dvbProbe{}

func (p *dvbProbe) snapshot() (map[int]dvb.Probe, bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.res, p.stalled, p.ran
}

func (p *dvbProbe) loop() {
	self, err := os.Executable()
	if err != nil {
		return
	}
	p.self = self
	for {
		res, ok := dvb.ProbeAll(p.self, 8*time.Second)
		p.mu.Lock()
		p.ran = true
		if ok {
			p.res, p.at, p.stalled = res, time.Now(), false
		} else {
			p.stalled = true // a tuner driver did not answer; stop touching tuners
		}
		stop := p.stalled
		p.mu.Unlock()
		if stop {
			return // never pile up stuck probe children
		}
		time.Sleep(10 * time.Second)
	}
}

func (s *Server) dvbRoutes(mux *http.ServeMux) {
	if _, err := os.Stat("/dev/dvb"); err == nil {
		go probe.loop()
	}
	mux.HandleFunc("GET /api/dvb", s.auth(s.dvbList))
	mux.HandleFunc("POST /api/dvb/adapters", s.auth(s.dvbSave))
	mux.HandleFunc("PUT /api/dvb/adapters/{id}", s.auth(s.dvbSave))
	mux.HandleFunc("DELETE /api/dvb/adapters/{id}", s.auth(s.dvbDelete))
	mux.HandleFunc("POST /api/dvb/test", s.auth(s.dvbTest))
}

type adapterView struct {
	model.Adapter
	Open     bool      `json:"open"`  // tuned by the panel right now
	Kbps     float64   `json:"kbps"`  // transponder bitrate
	Stats    dvb.Stats `json:"stats"` // signal (also when Astra owns the card)
	StatsOK  bool      `json:"stats_ok"`
	Error    string    `json:"error"`
	Channels []struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		Program int    `json:"program"`
	} `json:"channels"`
}

// panelAdapters: physical adapters the panel has open (so they are not "busy by another program").
func (s *Server) panelAdapters(cfg *model.Config) map[int]bool {
	owned := map[int]bool{}
	for _, a := range cfg.Adapters {
		if _, open := s.Mgr.Relay.KbpsKey(supervisor.DVBKey(a.ID)); open {
			owned[a.Adapter] = true
		}
	}
	return owned
}

func (s *Server) dvbList(w http.ResponseWriter, r *http.Request) {
	cfg := s.Mgr.Config()
	devs := dvb.List()
	var list []adapterView
	for _, a := range cfg.Adapters {
		v := adapterView{Adapter: a}
		v.Kbps, v.Open = s.Mgr.Relay.KbpsKey(supervisor.DVBKey(a.ID))
		v.Error = s.Mgr.Relay.Err(supervisor.DVBKey(a.ID))
		if st, ok := s.Mgr.DVBStatus(a.ID); ok && v.Open {
			v.Stats, v.StatsOK = st.Stats, true
			v.Stats.Lock = st.Lock
		}
		for _, st := range cfg.Streams {
			for _, u := range st.Sources {
				if strings.EqualFold(strings.TrimSpace(u), fmt.Sprintf("dvb://%d", a.ID)) {
					v.Channels = append(v.Channels, struct {
						ID      int    `json:"id"`
						Name    string `json:"name"`
						Program int    `json:"program"`
					}{st.ID, st.Name, st.Program})
					break
				}
			}
		}
		list = append(list, v)
	}
	pr, stalled, ran := probe.snapshot()
	panel := s.panelAdapters(cfg)
	type devView struct {
		dvb.Device
		State   string    `json:"state"` // free | busy | panel | unknown
		Stats   dvb.Stats `json:"stats"`
		StatsOK bool      `json:"stats_ok"`
	}
	var dv []devView
	for _, d := range devs {
		x := devView{Device: d, State: "unknown"}
		if p, ok := pr[d.Adapter]; ok {
			if p.Name != "" {
				x.Name = p.Name // real model from the tuner (TBS 6904 / 6909)
			}
			x.Stats, x.StatsOK = p.Stats, p.StatsOK
			if p.Busy {
				x.State = "busy"
			} else if p.Free {
				x.State = "free"
			}
		}
		if panel[d.Adapter] {
			x.State = "panel"
		}
		dv = append(dv, x)
	}
	writeJSON(w, map[string]any{"devices": dv, "adapters": list, "probe_stalled": stalled, "probe_ran": ran})
}

func checkAdapter(a *model.Adapter) error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" || len(a.Name) > 60 || strings.ContainsAny(a.Name, "\n\r\x00") {
		return errors.New("name: 1-60 characters")
	}
	if a.System == "" {
		a.System = "dvbs2"
	}
	if a.LNB == "" {
		a.LNB = "universal"
	}
	if a.Modulation == "" {
		a.Modulation = "auto"
	}
	switch a.Modulation {
	case "auto", "qpsk", "8psk", "16apsk", "32apsk":
	default:
		return errors.New("modulation must be auto, qpsk, 8psk, 16apsk or 32apsk")
	}
	return supervisor.TuneOf(*a).Check()
}

func (s *Server) dvbSave(w http.ResponseWriter, r *http.Request) {
	var q model.Adapter
	if !readJSON(w, r, &q, 8192) {
		return
	}
	if idS := r.PathValue("id"); idS != "" {
		id, err := strconv.Atoi(idS)
		if err != nil {
			http.Error(w, "bad id", 400)
			return
		}
		q.ID = id
	} else {
		q.ID = 0
	}
	if err := checkAdapter(&q); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var users []int
	err := s.Mgr.UpdateConfig(func(c *model.Config) error {
		for _, x := range c.Adapters {
			if x.ID != q.ID && strings.EqualFold(x.Name, q.Name) {
				return errors.New("an adapter with this name exists")
			}
			if x.ID != q.ID && x.Adapter == q.Adapter && x.Enabled && q.Enabled {
				return fmt.Errorf("tuner %d is already used by adapter %q (one transponder per tuner)", q.Adapter, x.Name)
			}
		}
		if q.ID == 0 {
			q.ID = c.NextAdapterID()
			c.Adapters = append(c.Adapters, q)
			return nil
		}
		a := c.Adapter(q.ID)
		if a == nil {
			return errors.New("adapter not found")
		}
		*a = q
		for _, st := range c.Streams {
			for _, u := range st.Sources {
				if strings.EqualFold(strings.TrimSpace(u), fmt.Sprintf("dvb://%d", q.ID)) {
					users = append(users, st.ID)
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	// new settings: retune by closing the tuner and restarting its channels
	s.Mgr.Relay.Reset(supervisor.DVBKey(q.ID))
	for _, id := range users {
		_ = s.Mgr.Restart(id)
	}
	s.Mgr.Event(false, "DVB adapter %s saved (%d MHz %s %d)", q.Name, q.FreqMHz, q.Pol, q.SymbolRate)
	writeJSON(w, map[string]any{"id": q.ID, "restarted": len(users)})
}

func (s *Server) dvbDelete(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		http.Error(w, "bad id", 400)
		return
	}
	force := r.URL.Query().Get("force") == "1"
	// channels that use this adapter (source dvb://<id>)
	var users []struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	}
	for _, st := range s.Mgr.Config().Streams {
		for _, u := range st.Sources {
			if strings.EqualFold(strings.TrimSpace(u), fmt.Sprintf("dvb://%d", id)) {
				users = append(users, struct {
					ID   int    `json:"id"`
					Name string `json:"name"`
				}{st.ID, st.Name})
				break
			}
		}
	}
	if len(users) > 0 && !force {
		// let the UI confirm before deleting the channels too
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(409)
		writeJSON(w, map[string]any{"error": fmt.Sprintf("%d channel(s) use this adapter", len(users)), "channels": users, "needs_force": true})
		return
	}
	for _, u := range users { // stop the channels first, then remove everything together
		s.Mgr.Stop(u.ID)
	}
	err = s.Mgr.UpdateConfig(func(c *model.Config) error {
		kept := c.Streams[:0]
		for _, st := range c.Streams {
			drop := false
			for _, u := range st.Sources {
				if strings.EqualFold(strings.TrimSpace(u), fmt.Sprintf("dvb://%d", id)) {
					drop = true
					break
				}
			}
			if !drop {
				kept = append(kept, st)
			}
		}
		c.Streams = kept
		for i, a := range c.Adapters {
			if a.ID == id {
				c.Adapters = append(c.Adapters[:i], c.Adapters[i+1:]...)
				return nil
			}
		}
		return errors.New("adapter not found")
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	s.Mgr.Relay.Reset(supervisor.DVBKey(id))
	s.Mgr.Event(false, "DVB adapter %d deleted (%d channels removed)", id, len(users))
	writeJSON(w, map[string]any{"ok": true, "removed_channels": len(users)})
}

// dvbTest tunes for a few seconds and reports lock and signal.
func (s *Server) dvbTest(w http.ResponseWriter, r *http.Request) {
	var q model.Adapter
	if !readJSON(w, r, &q, 8192) {
		return
	}
	if q.Name == "" {
		q.Name = "test"
	}
	if err := checkAdapter(&q); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if s.panelAdapters(s.Mgr.Config())[q.Adapter] {
		http.Error(w, "the panel is using this tuner right now; the signal is shown on the adapter card", 409)
		return
	}
	r2 := dvb.Test(supervisor.TuneOf(q), 20*time.Second)
	writeJSON(w, map[string]any{"lock": r2.Lock && r2.Error == "", "error": r2.Error, "stats": r2.Stats, "kbps": r2.Kbps})
}
