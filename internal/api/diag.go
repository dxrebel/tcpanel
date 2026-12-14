package api

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"tcpanel/internal/ffcmd"
	"tcpanel/internal/network"
	"tcpanel/internal/remote"
)

var (
	reURL      = regexp.MustCompile(`(?i)\b(https?|rtmps?|rtsp|srt|icecast|rist)://[^\s'"|\]]+`)
	reUserInfo = regexp.MustCompile(`//[^/@\s]+@`)
)

// redact hides passwords and tokens in addresses: user:pass@, query values,
// and the middle of http paths (Xtream style /user/pass/123.ts).
func redact(text string) string {
	return reURL.ReplaceAllStringFunc(text, func(u string) string {
		u = reUserInfo.ReplaceAllString(u, "//***@")
		if i := strings.IndexByte(u, '?'); i >= 0 {
			q := strings.Split(u[i+1:], "&")
			for k, kv := range q {
				if n, _, ok := strings.Cut(kv, "="); ok {
					q[k] = n + "=***"
				}
			}
			u = u[:i+1] + strings.Join(q, "&")
		}
		if strings.HasPrefix(strings.ToLower(u), "http") {
			rest := u[strings.Index(u, "//")+2:]
			host, path, ok := strings.Cut(rest, "/")
			if ok {
				segs := strings.Split(path, "/")
				if len(segs) > 2 && (host == "" || !strings.HasPrefix(host, "127.0.0.1")) {
					for i := 0; i < len(segs)-1; i++ {
						if segs[i] != "stream" && segs[i] != "live" && segs[i] != "play" {
							segs[i] = "***"
						}
					}
				}
				u = u[:strings.Index(u, "//")+2] + host + "/" + strings.Join(segs, "/")
			}
		}
		return u
	})
}

func readTrim(p string) string { b, _ := os.ReadFile(p); return strings.TrimSpace(string(b)) }

func osName() string {
	for _, l := range strings.Split(readTrim("/etc/os-release"), "\n") {
		if strings.HasPrefix(l, "PRETTY_NAME=") {
			return strings.Trim(strings.TrimPrefix(l, "PRETTY_NAME="), `"`)
		}
	}
	return "?"
}

func (s *Server) diagReport() string {
	var b strings.Builder
	w := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	host, _ := os.Hostname()
	w("tcpanel diagnostics  %s", time.Now().Format(time.RFC3339))
	w("version: %s   host: %s   os: %s   kernel: %s", s.Version, host, osName(), readTrim("/proc/sys/kernel/osrelease"))
	w("uptime: %s s   load: %s", strings.Fields(readTrim("/proc/uptime") + " 0")[0], readTrim("/proc/loadavg"))
	var fs syscall.Statfs_t
	if syscall.Statfs(s.Mgr.Env.WorkDir, &fs) == nil {
		w("disk free in %s: %.1f GB", s.Mgr.Env.WorkDir, float64(fs.Bavail)*float64(fs.Bsize)/1e9)
	}
	ci := s.Panel.Sys.Get()
	w("cpu: %s  sockets %d  cores %d  threads %d  total %.1f%%  ram %d/%d MB", ci.Model, ci.Sockets, ci.Cores, ci.Threads, ci.TotalPct, ci.MemUsedMB, ci.MemTotMB)
	c := ffcmd.Probe(s.Mgr.FFmpeg)
	w("\n== FFmpeg\npath: %s  found: %v\n%s\nnvenc: %v  hevc_nvenc: %v  cuda filters: %v  libfdk_aac: %v  drawtext: %v  delogo: %v\nproblem: %s", c.Path, c.Found, c.Version, c.NVENC, c.HEVCNVENC, c.CUDAFilters, c.FDKAAC, c.Drawtext, c.Delogo, c.Problem)
	drv, _ := exec.Command("nvidia-smi", "--query-gpu=driver_version", "--format=csv,noheader").Output()
	w("\n== GPUs (driver %s)", strings.TrimSpace(strings.Split(string(drv)+"\n", "\n")[0]))
	for _, g := range ffcmd.QueryGPUs() {
		w("GPU %d %s  enc %d%%  core %d%%  mem %d/%d MB  %d C  sessions %d", g.Index, g.Name, g.EncUtil, g.GPUUtil, g.MemUsed, g.MemTot, g.Temp, g.Sess)
	}
	w("\n== Network")
	ns := network.LoadSettings(s.Panel.NetPath)
	for _, cd := range s.Panel.Net.Cards(ns) {
		w("%-10s %-16s role=%-6s up=%v speed=%d in=%.1fMbps out=%.1fMbps", cd.Name, cd.IPv4, cd.Role, cd.Up, cd.SpeedMbps, cd.RxMbps, cd.TxMbps)
	}
	w("protection: block_mc_main=%v no_forward=%v tie_to_card=%v", ns.BlockMulticastMain, ns.NoForwardMulticast, ns.TieStreamToCard)
	for _, k := range []string{"net/core/rmem_max", "net/core/rmem_default", "net/ipv4/igmp_max_memberships", "net/ipv4/conf/all/rp_filter", "net/ipv4/ip_forward"} {
		w("sysctl %s = %s", strings.ReplaceAll(k, "/", "."), readTrim("/proc/sys/"+k))
	}
	cfg := s.Mgr.Config()
	statuses := s.Mgr.Statuses()
	sort.Slice(statuses, func(i, j int) bool { return statuses[i].ID < statuses[j].ID })
	w("\n== Channels (%d)", len(statuses))
	for _, st := range statuses {
		sc := cfg.Stream(st.ID)
		if sc == nil {
			continue
		}
		eff, _ := cfg.Effective(*sc)
		var outs []string
		for _, o := range sc.Outputs {
			outs = append(outs, string(o.Type))
		}
		w("\n--- #%d %s  state=%s  mode=%s  gpu-choice=%s  gpu=%d  restarts=%d  source#%d  speed=%.2f  cpu=%.1f%%", st.ID, st.Name, st.State, eff.Mode, sc.GPU, st.GPU, st.Restarts, st.Source+1, st.Speed, st.CPU)
		for i, src := range sc.Sources {
			w("input #%d: %s", i+1, src)
		}
		w("outputs: %s", strings.Join(outs, ", "))
		if st.LastError != "" {
			w("last error: %s", st.LastError)
		}
		for _, l := range st.InputInfo {
			w("  in  %s", l)
		}
		if plan, err := s.Mgr.Plan(st.ID); err == nil {
			w("command: %s", Preview(plan.Args))
		} else {
			w("command error: %v", err)
		}
		logs := s.Mgr.Log(st.ID)
		if len(logs) > 40 {
			logs = logs[len(logs)-40:]
		}
		for _, l := range logs {
			w("  log %s", l)
		}
	}
	w("\n== Events")
	for i, e := range s.Mgr.Events() {
		if i >= 60 {
			break
		}
		w("%s %s", e.Time.Format("01-02 15:04:05"), e.Text)
	}
	return redact(b.String())
}

func (s *Server) diagnostics(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if r.URL.Query().Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="tcpanel-diagnostics-`+time.Now().Format("20060102-1504")+`.txt"`)
	}
	_, _ = w.Write([]byte(s.diagReport()))
}

func (s *Server) sendDiagnostics(w http.ResponseWriter, r *http.Request) {
	if err := os.WriteFile(remote.DiagFile, []byte(s.diagReport()), 0o640); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	if err := remote.Request("diag"); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) remoteStatus(w http.ResponseWriter, r *http.Request) {
	st := remote.ReadStatus()
	writeJSON(w, map[string]any{"status": st, "running": s.Version})
}

func (s *Server) remoteAction(w http.ResponseWriter, r *http.Request) {
	var q struct{ Action string }
	if !readJSON(w, r, &q, 1024) {
		return
	}
	if q.Action != "check" && q.Action != "install" && q.Action != "restart" {
		http.Error(w, "unknown action", 400)
		return
	}
	if err := remote.Request(q.Action); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	s.Mgr.Event(false, "update: %s requested", q.Action)
	writeJSON(w, map[string]bool{"ok": true})
}
