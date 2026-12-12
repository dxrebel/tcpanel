// Package api is the agent's HTTP side: a token-protected control API under
// /api and the public stream outputs under /stream.
package api

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"tcpanel/internal/model"

	"tcpanel/internal/auth"
	"tcpanel/internal/detect"
	"tcpanel/internal/ffcmd"
	"tcpanel/internal/httpts"
	"tcpanel/internal/settings"
	"tcpanel/internal/supervisor"
	"tcpanel/internal/web"
)

type Server struct {
	Mgr      *supervisor.Manager
	Hub      *httpts.Hub
	Settings *settings.Store
	Sessions *auth.Sessions
	FFprobe  string
	Panel    *Panel
	Version  string
	// ApplyListen is called after the ports were changed in Settings.
	ApplyListen func(settings.Settings) error
}

// PanelHandler serves the web panel and /api. When withStreams is true the
// public /stream outputs are served on the same port too.
func (s *Server) PanelHandler(withStreams bool) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", web.Handler())
	mux.HandleFunc("POST /api/login", s.login)
	mux.HandleFunc("POST /api/logout", s.logout)
	mux.HandleFunc("GET /api/me", s.me)
	mux.HandleFunc("GET /api/settings", s.auth(s.getSettings))
	mux.HandleFunc("POST /api/settings", s.auth(s.saveSettings))
	mux.HandleFunc("POST /api/settings/token", s.auth(s.newToken))
	mux.HandleFunc("GET /api/status", s.auth(s.status))
	mux.HandleFunc("GET /api/streams/{id}/command", s.auth(s.command))
	mux.HandleFunc("GET /api/streams/{id}/log", s.auth(s.log))
	mux.HandleFunc("POST /api/streams/{id}/{action}", s.auth(s.action))
	mux.HandleFunc("POST /api/detect", s.auth(s.detect))
	mux.HandleFunc("POST /api/scan", s.auth(s.scanInput))
	s.panelRoutes(mux)
	if withStreams {
		s.streamRoutes(mux)
	}
	return securityHeaders(mux)
}

// StreamHandler serves only the public outputs (own port, no panel).
func (s *Server) StreamHandler() http.Handler {
	mux := http.NewServeMux()
	s.streamRoutes(mux)
	return mux
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/stream/") {
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; font-src https://fonts.gstatic.com; img-src 'self' data:; frame-ancestors 'none'")
		}
		h.ServeHTTP(w, r)
	})
}

func (s *Server) streamRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /stream/{id}/index.ts", s.httpTS)
	mux.HandleFunc("GET /stream/{id}/{v}/index.ts", s.httpTS)
	mux.HandleFunc("GET /stream/{id}/embed.html", s.embed)
	files := http.StripPrefix("/stream/", http.FileServer(http.Dir(filepath.Join(s.Mgr.Env.WorkDir, "stream"))))
	mux.HandleFunc("GET /stream/", func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/overlay.txt") {
			http.NotFound(w, r)
			return
		}
		if id, err := strconv.Atoi(strings.SplitN(strings.TrimPrefix(r.URL.Path, "/stream/"), "/", 2)[0]); err == nil && !s.cardAllowed(r, id) {
			http.NotFound(w, r)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".m3u8") || strings.HasSuffix(r.URL.Path, ".mpd") {
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/stream/"), "/")
			if id, err := strconv.Atoi(parts[0]); err == nil {
				if src, ok := s.Mgr.IsDirect(id); ok && len(parts) == 2 && parts[1] == "index.m3u8" {
					http.Redirect(w, r, src, http.StatusFound)
					return
				}
				s.Mgr.Touch(id) // on-demand channels start with the first viewer
			}
		}
		if ext := filepath.Ext(r.URL.Path); ext == ".m3u8" || ext == ".mpd" || ext == ".jpg" || strings.HasSuffix(r.URL.Path, "/Manifest") {
			w.Header().Set("Cache-Control", "no-cache")
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		files.ServeHTTP(w, r)
	})
}

// auth accepts either "Authorization: Bearer <API token>" or a panel
// session. Session calls that change something must send X-CSRF-Token.
func (s *Server) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if hdr := r.Header.Get("Authorization"); strings.HasPrefix(hdr, "Bearer ") {
			tok := s.Settings.Get().APIToken
			if subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(hdr, "Bearer ")), []byte(tok)) == 1 {
				h(w, r)
				return
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, csrf, ok := s.Sessions.Check(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrf)) != 1 {
			http.Error(w, "bad csrf token", http.StatusForbidden)
			return
		}
		h(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func idOf(r *http.Request) (int, error) { return strconv.Atoi(r.PathValue("id")) }

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"gpus": ffcmd.QueryGPUs(), "streams": s.Mgr.Statuses()})
}

// command returns the exact argument list plus a readable preview line.
func (s *Server) command(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		http.Error(w, "bad id", 400)
		return
	}
	plan, err := s.Mgr.Plan(id)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]any{"args": plan.Args, "gpu": plan.GPU, "preview": Preview(plan.Args)})
}

// Preview quotes arguments for display only; the agent never runs this string.
func Preview(args []string) string {
	var b strings.Builder
	b.WriteString("ffmpeg")
	for _, a := range args {
		b.WriteByte(' ')
		if strings.ContainsAny(a, " |[]'\"\\;&()$*?") {
			b.WriteString("'" + strings.ReplaceAll(a, "'", `'\''`) + "'")
		} else {
			b.WriteString(a)
		}
	}
	return b.String()
}

func (s *Server) log(w http.ResponseWriter, r *http.Request) {
	id, _ := idOf(r)
	writeJSON(w, s.Mgr.Log(id))
}

func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		http.Error(w, "bad id", 400)
		return
	}
	switch r.PathValue("action") {
	case "start":
		err = s.Mgr.Start(id)
	case "stop":
		s.Mgr.Stop(id)
	case "restart":
		err = s.Mgr.Restart(id)
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	writeJSON(w, map[string]string{"ok": "1"})
}

type urlReq struct {
	URL string `json:"url"`
	NIC string `json:"nic"`
}

func (s *Server) detect(w http.ResponseWriter, r *http.Request) {
	var q urlReq
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&q) != nil {
		http.Error(w, "bad json", 400)
		return
	}
	writeJSON(w, map[string]string{"kind": string(detect.Detect(q.URL))})
}

func net4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 255 {
			return false
		}
	}
	return true
}

func (s *Server) httpTS(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	v := 0
	if vs := r.PathValue("v"); vs != "" {
		if v, err = strconv.Atoi(vs); err != nil || v < 0 || v > 15 {
			http.NotFound(w, r)
			return
		}
	}
	if !s.cardAllowed(r, id) {
		http.NotFound(w, r)
		return
	}
	if src, ok := s.Mgr.IsDirect(id); ok {
		http.Redirect(w, r, src, http.StatusFound)
		return
	}
	s.Mgr.Touch(id)
	s.Hub.Serve(w, r, ffcmd.HTTPTSPort(s.Mgr.Env, id, v))
}

func (s *Server) embed(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	fmt.Fprintf(w, `<!DOCTYPE html><html><head><meta name="viewport" content="width=device-width,initial-scale=1">
<style>html,body{margin:0;background:#000;height:100%%}video{width:100%%;height:100%%}</style>
<script src="https://cdn.jsdelivr.net/npm/hls.js@1"></script></head><body>
<video id="v" controls autoplay muted playsinline></video><script>
var src="/stream/%d/index.m3u8",v=document.getElementById("v");
if(v.canPlayType("application/vnd.apple.mpegurl")){v.src=src}else if(window.Hls){var h=new Hls({lowLatencyMode:true});h.loadSource(src);h.attachMedia(v)}
</script></body></html>`, id)
}

// cardAllowed: when a channel's HTTP outputs (HTTP-TS, HLS, DASH, MSS, JPEG)
// are tied to a card, viewers must come in through that card's IP. Requests
// from this server itself (127.0.0.1, e.g. XUI pulling locally) always work.
func (s *Server) cardAllowed(r *http.Request, id int) bool {
	cfg := s.Mgr.Config()
	var nics []string
	for _, st := range cfg.Streams {
		if st.ID != id {
			continue
		}
		for _, o := range st.Outputs {
			switch o.Type {
			case model.OutHTTPTS, model.OutHLS, model.OutHLSFMP4, model.OutDASH, model.OutMSS, model.OutJPEG:
				if o.NIC == "" {
					return true
				}
				nics = append(nics, o.NIC)
			}
		}
	}
	if len(nics) == 0 {
		return true
	}
	la, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if la == nil {
		return true
	}
	host, _, err := net.SplitHostPort(la.String())
	if err != nil {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		host = v4.String()
	}
	for _, n := range nics {
		if n == host {
			return true
		}
	}
	return false
}
