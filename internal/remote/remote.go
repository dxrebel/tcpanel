// Package remote updates tcpanel from a GitHub release and sends diagnostics
// reports to the same (private) GitHub repo as an issue.
//
// Security model:
//   - The panel (user tcpanel) can only ASK: it writes one word ("check",
//     "install" or "diag") into /var/lib/tcpanel/remote/request.
//   - A root oneshot service (tcpanel-remote) reads that word, and itself
//     downloads the release with the token from /etc/tcpanel/update.env
//     (root only). The panel never chooses which file gets installed.
//   - The binary must match the .sha256 file of the same release and must
//     run "version" before it replaces /usr/local/bin/tcpanel-agent.
//   - Status is written to /var/lib/tcpanel-remote (root-owned), so the panel
//     user cannot redirect root's writes with a symlink.
package remote

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const (
	EnvFile     = "/etc/tcpanel/update.env"
	RequestFile = "/var/lib/tcpanel/remote/request"
	DiagFile    = "/var/lib/tcpanel/remote/diag.txt"
	StatusDir   = "/var/lib/tcpanel-remote"
	StatusFile  = StatusDir + "/status.json"
	BinPath     = "/usr/local/bin/tcpanel-agent"
	AssetName   = "tcpanel-agent-linux-amd64"
	BackupDir   = "/var/lib/tcpanel-remote/backup"
)

// APIBase is GitHub's API. TCPANEL_GITHUB_API overrides it (tests only).
var APIBase = func() string {
	if v := os.Getenv("TCPANEL_GITHUB_API"); v != "" {
		return v
	}
	return "https://api.github.com"
}()

type Status struct {
	Configured bool      `json:"configured"`
	Repo       string    `json:"repo"`
	Current    string    `json:"current"`
	Latest     string    `json:"latest"`
	Notes      string    `json:"notes"`
	Available  bool      `json:"update_available"`
	State      string    `json:"state"` // idle, checked, installed, diag_sent, error
	Message    string    `json:"message"`
	DiagURL    string    `json:"diag_url,omitempty"`
	Time       time.Time `json:"time"`
}

type Config struct{ Repo, Token string }

var repoRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]+/[A-Za-z0-9_.\-]+$`)

func LoadConfig(path string) (Config, error) {
	var c Config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.TrimSpace(k) {
		case "REPO":
			c.Repo = v
		case "TOKEN":
			c.Token = v
		}
	}
	if !repoRe.MatchString(c.Repo) {
		return c, errors.New("REPO must look like owner/name")
	}
	return c, nil
}

// ReadStatus is used by the panel.
func ReadStatus() Status {
	var s Status
	b, err := os.ReadFile(StatusFile)
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.State == "" {
		s.State = "idle"
	}
	return s
}

// Request is used by the panel: it only names the action.
func Request(action string) error {
	switch action {
	case "check", "install", "diag", "restart":
	default:
		return errors.New("unknown action")
	}
	if err := os.MkdirAll(filepath.Dir(RequestFile), 0o750); err != nil {
		return err
	}
	tmp := RequestFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(action+"\n"), 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, RequestFile)
}

// readNoFollow reads a small file written by the panel user, refusing symlinks.
func readNoFollow(path string, max int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	return io.ReadAll(io.LimitReader(f, max))
}

func writeStatus(s Status) {
	s.Time = time.Now()
	_ = os.MkdirAll(StatusDir, 0o755)
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := StatusFile + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, StatusFile)
	}
}

type release struct {
	Tag    string `json:"tag_name"`
	Body   string `json:"body"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"url"` // API url, needs Accept: application/octet-stream
		Size int64  `json:"size"`
	} `json:"assets"`
}

func (c Config) get(url, accept string, max int64) ([]byte, error) {
	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	cl := &http.Client{Timeout: 5 * time.Minute} // Go drops Authorization on the redirect to the storage host
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return nil, fmt.Errorf("GitHub answered %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	return io.ReadAll(io.LimitReader(resp.Body, max))
}

func (c Config) latest() (*release, error) {
	b, err := c.get(APIBase+"/repos/"+c.Repo+"/releases/latest", "application/vnd.github+json", 1<<20)
	if err != nil {
		return nil, err
	}
	var r release
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

func binVersion(path string) string {
	out, err := exec.Command(path, "version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// Run is the root side (tcpanel-agent remote, started by tcpanel-remote.path).
// It does nothing when there is no request (the path unit also fires on delete).
func Run() error {
	b, err := readNoFollow(RequestFile, 64)
	_ = os.Remove(RequestFile)
	action := strings.TrimSpace(string(b))
	if err != nil || action == "" {
		return nil
	}
	return RunAction(action)
}

// RunAction performs check, install or diag.
func RunAction(action string) error {
	st := ReadStatus()
	st.Current = binVersion(BinPath)
	cfg, err := LoadConfig(EnvFile)
	if err != nil {
		st.Configured, st.State = false, "error"
		st.Message = "Updates are not set up yet: run 'sudo tcpanel-agent remote-setup' on the server."
		writeStatus(st)
		return err
	}
	st.Configured, st.Repo = true, cfg.Repo
	fail := func(e error) error {
		st.State, st.Message = "error", e.Error()
		writeStatus(st)
		return e
	}
	switch action {
	case "check":
		r, err := cfg.latest()
		if err != nil {
			return fail(err)
		}
		st.Latest, st.Notes, st.Available = r.Tag, r.Body, r.Tag != st.Current
		st.State, st.Message = "checked", ""
		if !st.Available {
			st.Message = "You have the newest version."
		}
		writeStatus(st)
	case "install":
		r, err := cfg.latest()
		if err != nil {
			return fail(err)
		}
		st.Latest, st.Notes = r.Tag, r.Body
		var binURL, sumURL string
		for _, a := range r.Assets {
			switch a.Name {
			case AssetName:
				binURL = a.URL
			case AssetName + ".sha256":
				sumURL = a.URL
			}
		}
		if binURL == "" || sumURL == "" {
			return fail(fmt.Errorf("release %s has no %s and %s.sha256", r.Tag, AssetName, AssetName))
		}
		sumB, err := cfg.get(sumURL, "application/octet-stream", 4096)
		if err != nil {
			return fail(err)
		}
		want := strings.ToLower(strings.Fields(string(sumB) + " x")[0])
		bin, err := cfg.get(binURL, "application/octet-stream", 200<<20)
		if err != nil {
			return fail(err)
		}
		got := sha256.Sum256(bin)
		if hex.EncodeToString(got[:]) != want {
			return fail(errors.New("downloaded file does not match its sha256: not installed"))
		}
		tmp := BinPath + ".new"
		if err := os.WriteFile(tmp, bin, 0o755); err != nil {
			return fail(err)
		}
		if v := binVersion(tmp); v != r.Tag {
			os.Remove(tmp)
			return fail(fmt.Errorf("new binary says version %q, release is %q: not installed", v, r.Tag))
		}
		_ = os.MkdirAll(BackupDir, 0o700)
		if old, err := os.ReadFile(BinPath); err == nil {
			_ = os.WriteFile(filepath.Join(BackupDir, "tcpanel-agent."+safeName(st.Current)), old, 0o700)
		}
		if err := os.Rename(tmp, BinPath); err != nil {
			return fail(err)
		}
		st.Current, st.Available, st.State = r.Tag, false, "installed"
		st.Message = "Installed " + r.Tag + ". The panel restarts now (channels restart for a few seconds)."
		writeStatus(st)
		_ = exec.Command("systemctl", "restart", "tcpanel-agent").Run()
	case "restart":
		st.State, st.Message = "installed", "Restarting the panel to run the installed version."
		writeStatus(st)
		_ = exec.Command("systemctl", "restart", "tcpanel-agent").Run()
	case "diag":
		body, err := readNoFollow(DiagFile, 200<<10)
		if err != nil {
			return fail(errors.New("no diagnostics report found"))
		}
		text := string(body)
		if len(text) > 60000 { // GitHub issue body limit is 65536
			text = text[:60000] + "\n... (cut)"
		}
		payload, _ := json.Marshal(map[string]any{
			"title": "Diagnostics " + time.Now().Format("2006-01-02 15:04"),
			"body":  "```\n" + strings.ReplaceAll(text, "```", "'''") + "\n```",
		})
		req, _ := http.NewRequest("POST", APIBase+"/repos/"+cfg.Repo+"/issues", strings.NewReader(string(payload)))
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			return fail(err)
		}
		defer resp.Body.Close()
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		if resp.StatusCode != 201 {
			return fail(fmt.Errorf("GitHub answered %s: %s (the token needs Issues: read and write)", resp.Status, strings.TrimSpace(string(rb))))
		}
		var is struct {
			URL string `json:"html_url"`
		}
		_ = json.Unmarshal(rb, &is)
		st.State, st.DiagURL, st.Message = "diag_sent", is.URL, "Report sent to GitHub."
		writeStatus(st)
	default:
		return fail(fmt.Errorf("unknown request %q", action))
	}
	return nil
}

func safeName(s string) string {
	return regexp.MustCompile(`[^A-Za-z0-9_.\-]`).ReplaceAllString(s, "_")
}

// Setup writes /etc/tcpanel/update.env (root, 0600).
func Setup(repo, token string) error {
	if !repoRe.MatchString(repo) {
		return errors.New("repo must look like owner/name")
	}
	if strings.ContainsAny(token, " \n\r\"'") || len(token) < 20 {
		return errors.New("token looks wrong")
	}
	if err := os.MkdirAll(filepath.Dir(EnvFile), 0o750); err != nil {
		return err
	}
	return os.WriteFile(EnvFile, []byte("REPO="+repo+"\nTOKEN="+token+"\n"), 0o600)
}
