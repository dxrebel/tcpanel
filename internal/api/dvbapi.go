package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tcpanel/internal/dvb"
	"tcpanel/internal/model"
	"tcpanel/internal/supervisor"
)

func (s *Server) dvbRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/dvb", s.auth(s.dvbList))
	mux.HandleFunc("POST /api/dvb/adapters", s.auth(s.dvbSave))
	mux.HandleFunc("PUT /api/dvb/adapters/{id}", s.auth(s.dvbSave))
	mux.HandleFunc("DELETE /api/dvb/adapters/{id}", s.auth(s.dvbDelete))
	mux.HandleFunc("POST /api/dvb/test", s.auth(s.dvbTest))
	if _, err := os.Stat("/dev/dvb"); err == nil {
		s.dvbMonitor() // start probing now, so the page opens with data
	}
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

var (
	dvbMonOnce sync.Once
	dvbMon     *dvb.Monitor
)

func (s *Server) dvbMonitor() *dvb.Monitor {
	dvbMonOnce.Do(func() {
		dvbMon = dvb.NewMonitor()
		dvbMon.Owned = func() map[int]bool { return s.panelAdapters(s.Mgr.Config()) }
	})
	return dvbMon
}

func (s *Server) dvbList(w http.ResponseWriter, r *http.Request) {
	cfg := s.Mgr.Config()
	devs, stats, ready := s.dvbMonitor().Snapshot()
	var list []adapterView
	for _, a := range cfg.Adapters {
		v := adapterView{Adapter: a}
		v.Kbps, v.Open = s.Mgr.Relay.KbpsKey(supervisor.DVBKey(a.ID))
		v.Error = s.Mgr.Relay.Err(supervisor.DVBKey(a.ID))
		if st, ok := stats[a.Adapter]; ok {
			v.Stats, v.StatsOK = st, true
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
	// signal of cards another program (Astra) uses, read-only
	type devView struct {
		dvb.Device
		Stats   dvb.Stats `json:"stats"`
		StatsOK bool      `json:"stats_ok"`
	}
	var dv []devView
	for _, d := range devs {
		x := devView{Device: d}
		if st, ok := stats[d.Adapter]; ok {
			x.Stats, x.StatsOK = st, true
		}
		dv = append(dv, x)
	}
	writeJSON(w, map[string]any{"devices": dv, "adapters": list, "ready": ready})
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
	err = s.Mgr.UpdateConfig(func(c *model.Config) error {
		for _, st := range c.Streams {
			for _, u := range st.Sources {
				if strings.EqualFold(strings.TrimSpace(u), fmt.Sprintf("dvb://%d", id)) {
					return fmt.Errorf("channel %q still uses this adapter", st.Name)
				}
			}
		}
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
	writeJSON(w, map[string]any{"ok": true})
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
	tu, st, err := dvb.Open(supervisor.TuneOf(q), 8*time.Second)
	if err != nil {
		writeJSON(w, map[string]any{"lock": false, "error": err.Error()})
		return
	}
	// measure the transponder bitrate for 2 seconds
	buf := make([]byte, 188*1024)
	var total atomic.Int64
	end := time.Now().Add(2 * time.Second)
	done := make(chan struct{})
	go func() {
		for time.Now().Before(end) {
			n, err := tu.Read(buf)
			if err != nil {
				break
			}
			total.Add(int64(n))
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(4 * time.Second):
	}
	st = tu.Stats()
	tu.Close()
	writeJSON(w, map[string]any{"lock": st.Lock, "stats": st, "kbps": total.Load() * 8 / 2 / 1000})
}
