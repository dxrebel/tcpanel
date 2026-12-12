// tcpanel-agent: GPU transcoder agent + web panel.
//
//	tcpanel-agent [run]  -config /etc/tcpanel/config.json      start (systemd does this)
//	tcpanel-agent init   -panel 0.0.0.0:8899 -user admin       first setup (password from stdin)
//	tcpanel-agent passwd                                       new password (from stdin)
//	tcpanel-agent set    -panel 0.0.0.0:9000 -stream "" -user boss
//	tcpanel-agent show                                         print ports, user, API token
//	tcpanel-agent run -print 1                                 only show the FFmpeg command
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"tcpanel/internal/dvb"
	"time"

	"tcpanel/internal/api"
	"tcpanel/internal/auth"
	"tcpanel/internal/ffcmd"
	"tcpanel/internal/httpts"
	"tcpanel/internal/model"
	"tcpanel/internal/network"
	"tcpanel/internal/remote"
	"tcpanel/internal/settings"
	"tcpanel/internal/supervisor"
	"tcpanel/internal/sysinfo"
)

const defaultSettings = "/var/lib/tcpanel/settings.json"

// one shared reader, so several answers can be piped in
var stdin = bufio.NewReader(os.Stdin)

// version is set at build time: -ldflags "-X main.version=v6"
var version = "dev"

func main() {
	cmd := "run"
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "run":
		err = run(args)
	case "init":
		err = initCmd(args)
	case "passwd":
		err = passwdCmd(args)
	case "set":
		err = setCmd(args)
	case "show":
		err = showCmd(args)
	case "netguard":
		err = netguardCmd(args)
	case "version":
		fmt.Println(version)
	case "dvb-tune": // child process that owns one tuner (see internal/dvb/helper.go)
		err = dvb.RunHelper(args)
	case "dvb-probe": // short-lived child: read every tuner's signal/busy, print JSON
		err = dvb.RunProbe(args)
	case "remote":
		err = remote.Run()
	case "remote-setup":
		err = remoteSetupCmd(args)
	default:
		err = fmt.Errorf("unknown command %q (run, init, passwd, set, show)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------- commands

func readPassword(prompt string) (string, error) {
	tty := false
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		tty = true
		fmt.Fprint(os.Stderr, prompt)
		s := exec.Command("stty", "-echo")
		s.Stdin = os.Stdin
		_ = s.Run()
		defer func() {
			s := exec.Command("stty", "echo")
			s.Stdin = os.Stdin
			_ = s.Run()
			fmt.Fprintln(os.Stderr)
		}()
	}
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no password given")
	}
	_ = tty
	return strings.TrimRight(line, "\r\n"), nil
}

func initCmd(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	path := fs.String("settings", defaultSettings, "settings file")
	panel := fs.String("panel", "0.0.0.0:8899", "panel IP:port")
	stream := fs.String("stream", "", "stream output IP:port (empty = same as panel)")
	user := fs.String("user", "admin", "panel username")
	force := fs.Bool("force", false, "overwrite existing settings")
	fs.Parse(args)
	if _, err := os.Stat(*path); err == nil && !*force {
		return fmt.Errorf("%s exists; use 'passwd' / 'set', or -force", *path)
	}
	pw, err := readPassword("New panel password (min 10 chars): ")
	if err != nil {
		return err
	}
	if err := settings.CheckPassword(pw); err != nil {
		return err
	}
	h, err := settings.Hash(pw)
	if err != nil {
		return err
	}
	s := settings.Settings{PanelListen: *panel, StreamListen: *stream, Username: *user,
		PasswordHash: h, APIToken: settings.NewToken(), HTTPTSBase: 30000}
	if err := s.Validate(); err != nil {
		return err
	}
	st := settings.New(*path, s)
	if err := st.Update(func(*settings.Settings) error { return nil }); err != nil {
		return err
	}
	fmt.Println("saved", *path)
	return nil
}

func passwdCmd(args []string) error {
	fs := flag.NewFlagSet("passwd", flag.ExitOnError)
	path := fs.String("settings", defaultSettings, "settings file")
	fs.Parse(args)
	st, err := settings.Open(*path)
	if err != nil {
		return err
	}
	pw, err := readPassword("New panel password (min 10 chars): ")
	if err != nil {
		return err
	}
	if err := settings.CheckPassword(pw); err != nil {
		return err
	}
	h, err := settings.Hash(pw)
	if err != nil {
		return err
	}
	if err := st.Update(func(c *settings.Settings) error { c.PasswordHash = h; return nil }); err != nil {
		return err
	}
	fmt.Println("password changed; run: systemctl reload tcpanel-agent")
	return nil
}

func setCmd(args []string) error {
	fs := flag.NewFlagSet("set", flag.ExitOnError)
	path := fs.String("settings", defaultSettings, "settings file")
	panel := fs.String("panel", "", "new panel IP:port")
	stream := fs.String("stream", "-", `new stream IP:port ("" = same as panel)`)
	user := fs.String("user", "", "new username")
	fs.Parse(args)
	st, err := settings.Open(*path)
	if err != nil {
		return err
	}
	old := st.Get()
	err = st.Update(func(c *settings.Settings) error {
		if *panel != "" {
			if *panel != old.PanelListen && !settings.PortFree(*panel) {
				return fmt.Errorf("%s is already used by another program", *panel)
			}
			c.PanelListen = *panel
		}
		if *stream != "-" {
			if *stream != "" && *stream != old.StreamListen && !settings.PortFree(*stream) {
				return fmt.Errorf("%s is already used by another program", *stream)
			}
			c.StreamListen = *stream
		}
		if *user != "" {
			c.Username = *user
		}
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Println("saved; run: systemctl reload tcpanel-agent  (streams keep running)")
	return nil
}

func showCmd(args []string) error {
	fs := flag.NewFlagSet("show", flag.ExitOnError)
	path := fs.String("settings", defaultSettings, "settings file")
	fs.Parse(args)
	st, err := settings.Open(*path)
	if err != nil {
		return err
	}
	s := st.Get()
	stream := s.StreamListen
	if stream == "" {
		stream = "(same as panel)"
	}
	fmt.Printf("panel:     %s\nstreams:   %s\nusername:  %s\napi token: %s\n", s.PanelListen, stream, s.Username, s.APIToken)
	return nil
}

// ---------------------------------------------------------------- run

func run(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cfgPath := fs.String("config", "/var/lib/tcpanel/config.json", "channels + profiles (the panel saves here)")
	seed := fs.String("seed", "/etc/tcpanel/config.json", "copied to -config on first start")
	setPath := fs.String("settings", defaultSettings, "login, ports, API token")
	work := fs.String("workdir", "/var/lib/tcpanel", "HLS/DASH/MSS/JPEG folder")
	ffmpeg := fs.String("ffmpeg", "/opt/tcpanel/ffmpeg/bin/ffmpeg", "ffmpeg binary")
	ffprobe := fs.String("ffprobe", "/opt/tcpanel/ffmpeg/bin/ffprobe", "ffprobe binary")
	font := fs.String("font", "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf", "font for overlay text")
	printID := fs.Int("print", 0, "print the FFmpeg command for this stream id and exit")
	gpu := fs.Int("gpu", -2, "with -print: force GPU index (-1 = CPU)")
	fs.Parse(args)

	if _, err := os.Stat(*cfgPath); os.IsNotExist(err) {
		c, err := model.Load(*seed)
		if err != nil {
			c = &model.Config{}
		}
		if err := c.Save(*cfgPath); err != nil {
			return err
		}
	}
	cfg, err := model.Load(*cfgPath)
	if err != nil {
		return err
	}
	env := ffcmd.Env{WorkDir: *work, FontFile: *font}

	if *printID > 0 {
		for _, s := range cfg.Streams {
			if s.ID != *printID {
				continue
			}
			g := *gpu
			if g == -2 {
				g = ffcmd.PickGPU(s.GPU, ffcmd.QueryGPUs(), nil)
			}
			p, err := cfg.Effective(s)
			if err != nil {
				return err
			}
			plan, err := ffcmd.Build(s, p, g, 0, env)
			if err != nil {
				return err
			}
			fmt.Println(api.Preview(plan.Args))
			return nil
		}
		return fmt.Errorf("stream %d not found", *printID)
	}

	store, err := settings.Open(*setPath)
	if err != nil {
		return err
	}
	if b := store.Get().HTTPTSBase; b > 0 {
		env.HTTPTSBase = b
	}
	mgr := supervisor.New(*ffmpeg, env, cfg, *cfgPath)
	hub := httpts.New()
	for _, s := range cfg.Streams { // open HTTP-TS loopback ports before FFmpeg sends
		nv := 1
		if p, err := cfg.Effective(s); err == nil {
			nv = len(p.Video)
		}
		if nv == 0 {
			nv = 1
		}
		for _, o := range s.Outputs {
			if o.Type != model.OutHTTPTS {
				continue
			}
			for v := 0; v < nv; v++ {
				if o.Variant < 0 || o.Variant == v {
					if err := hub.Listen(ffcmd.HTTPTSPort(env, s.ID, v)); err != nil {
						log.Printf("stream %d: HTTP-TS port: %v", s.ID, err)
					}
				}
			}
		}
	}

	srv := &api.Server{Mgr: mgr, Hub: hub, Settings: store, Sessions: auth.NewSessions(), FFprobe: *ffprobe, Version: version,
		Panel: &api.Panel{NetPath: filepath.Join(*work, "network.json"), LogoDir: filepath.Join(*work, "logos"), Net: network.NewMonitor(), Sys: sysinfo.New()}}
	ls := &listeners{srv: srv}
	srv.ApplyListen = ls.apply
	if err := ls.apply(store.Get()); err != nil {
		return err
	}
	mgr.ViewerCount = func(id int) int {
		n := 0
		for v := 0; v < 16; v++ {
			n += hub.Clients(ffcmd.HTTPTSPort(env, id, v))
		}
		return n
	}
	mgr.StartAll()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	for s := range sig {
		if s == syscall.SIGHUP { // systemctl reload: new ports / password, streams keep running
			if err := store.Reload(); err != nil {
				log.Printf("reload: %v", err)
				continue
			}
			srv.Sessions.DropAll()
			if err := ls.apply(store.Get()); err != nil {
				log.Printf("reload: %v", err)
			}
			log.Print("settings reloaded")
			continue
		}
		break
	}
	log.Print("stopping channels")
	ls.shutdown() // close listeners first so an update frees the ports at once
	var wg sync.WaitGroup
	for _, s := range cfg.Streams { // stop channels in parallel, not one by one
		wg.Add(1)
		go func(id int) { defer wg.Done(); mgr.Stop(id) }(s.ID)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second): // never block the restart on a stubborn ffmpeg
	}
	return nil
}

// listeners swaps HTTP servers when ports change, without touching channels.
type listeners struct {
	mu          sync.Mutex
	srv         *api.Server
	panel       *http.Server
	panelShared bool // panel also serves /stream
	stream      *http.Server
}

func serve(addr string, h http.Handler) (*http.Server, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	hs := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	go func() {
		if err := hs.Serve(l); err != nil && err != http.ErrServerClosed {
			log.Printf("%s: %v", addr, err)
		}
	}()
	log.Printf("listening on %s", addr)
	return hs, nil
}

func stop(hs *http.Server) {
	if hs == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = hs.Shutdown(ctx)
}

func (l *listeners) apply(s settings.Settings) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	shared := s.StreamListen == ""
	if l.panel == nil || l.panel.Addr != s.PanelListen || l.panelShared != shared {
		old := l.panel
		if old != nil && old.Addr == s.PanelListen {
			stop(old) // same port, only the routes change: free the port first
			old = nil
		}
		hs, err := serve(s.PanelListen, l.srv.PanelHandler(shared))
		if err != nil {
			return fmt.Errorf("panel %s: %w", s.PanelListen, err)
		}
		stop(old)
		l.panel, l.panelShared = hs, shared
	}
	if shared {
		stop(l.stream)
		l.stream = nil
		return nil
	}
	if l.stream == nil || l.stream.Addr != s.StreamListen {
		hs, err := serve(s.StreamListen, l.srv.StreamHandler())
		if err != nil {
			return fmt.Errorf("streams %s: %w", s.StreamListen, err)
		}
		stop(l.stream)
		l.stream = hs
	}
	return nil
}

func (l *listeners) shutdown() {
	l.mu.Lock()
	defer l.mu.Unlock()
	stop(l.panel)
	stop(l.stream)
}

// netguardCmd is run as root by tcpanel-netguard.service whenever the panel
// saves network.json. It only rebuilds tcpanel's own iptables chains.
func netguardCmd(args []string) error {
	fs := flag.NewFlagSet("netguard", flag.ExitOnError)
	path := fs.String("settings", "/var/lib/tcpanel/network.json", "network settings")
	dry := fs.Bool("dry", false, "only print the rules")
	fs.Parse(args)
	st := network.LoadSettings(*path)
	if err := st.Validate(); err != nil {
		return err
	}
	if *dry {
		for _, r := range network.Rules(st) {
			fmt.Println("iptables " + strings.Join(r, " "))
		}
		return nil
	}
	if err := network.Apply(st); err != nil {
		return err
	}
	fmt.Printf("applied %d rules\n", len(network.Rules(st)))
	return nil
}

// remoteSetupCmd stores the GitHub repo and token for updates (root only).
func remoteSetupCmd(args []string) error {
	fs := flag.NewFlagSet("remote-setup", flag.ExitOnError)
	repo := fs.String("repo", "", "GitHub repo, owner/name")
	fs.Parse(args)
	if os.Geteuid() != 0 {
		return errors.New("run as root: sudo tcpanel-agent remote-setup -repo owner/name")
	}
	if *repo == "" {
		fmt.Fprint(os.Stderr, "GitHub repo (owner/name): ")
		line, _ := stdin.ReadString('\n')
		*repo = strings.TrimSpace(line)
	}
	tok, err := readPassword("GitHub token (fine-grained, this repo only): ")
	if err != nil {
		return err
	}
	if err := remote.Setup(*repo, strings.TrimSpace(tok)); err != nil {
		return err
	}
	fmt.Println("saved " + remote.EnvFile + "; checking GitHub ...")
	if err := remote.RunAction("check"); err != nil {
		return err
	}
	st := remote.ReadStatus()
	fmt.Printf("ok: repo %s, running %s, latest %s\n", st.Repo, st.Current, st.Latest)
	return nil
}
