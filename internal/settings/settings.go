// Package settings keeps the panel login, ports and API token in one file
// (/var/lib/tcpanel/settings.json, mode 0600). The panel's Settings page and
// the command line both change it.
package settings

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

const iterations = 600000 // OWASP 2023 value for PBKDF2-HMAC-SHA256

type Settings struct {
	PanelListen  string `json:"panel_listen"`  // e.g. 0.0.0.0:8899  (login + API)
	StreamListen string `json:"stream_listen"` // e.g. 0.0.0.0:8898  (HLS, HTTP-TS ...); "" = same as panel
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
	APIToken     string `json:"api_token"`
	Email        string `json:"email"`
	HTTPTSBase   int    `json:"httpts_base"` // loopback UDP ports for HTTP-TS, default 30000
}

type Store struct {
	path string
	mu   sync.RWMutex
	s    Settings
}

func Open(path string) (*Store, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	st := &Store{path: path}
	if err := json.Unmarshal(b, &st.s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if st.s.Username == "" || st.s.PasswordHash == "" {
		return nil, errors.New("no username/password yet: run 'tcpanel-agent init'")
	}
	return st, nil
}

// New creates a store for a file that does not exist yet.
func New(path string, s Settings) *Store { return &Store{path: path, s: s} }

func (st *Store) Get() Settings { st.mu.RLock(); defer st.mu.RUnlock(); return st.s }

func (st *Store) Update(f func(*Settings) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	next := st.s
	if err := f(&next); err != nil {
		return err
	}
	if err := next.Validate(); err != nil {
		return err
	}
	if err := writeAtomic(st.path, next); err != nil {
		return err
	}
	st.s = next
	return nil
}

func (st *Store) Reload() error {
	b, err := os.ReadFile(st.path)
	if err != nil {
		return err
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if err := s.Validate(); err != nil {
		return err
	}
	st.mu.Lock()
	st.s = s
	st.mu.Unlock()
	return nil
}

func writeAtomic(path string, s Settings) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	// keep the old owner when root edits the file (the service user must read it)
	if fi, err := os.Stat(path); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			_ = os.Chown(tmp, int(st.Uid), int(st.Gid))
		}
	}
	return os.Rename(tmp, path)
}

var userRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]{3,32}$`)

func (s Settings) Validate() error {
	if !userRe.MatchString(s.Username) {
		return errors.New("username: 3-32 letters, digits, _ . -")
	}
	if err := checkListen(s.PanelListen); err != nil {
		return fmt.Errorf("panel address: %w", err)
	}
	if s.StreamListen != "" {
		if err := checkListen(s.StreamListen); err != nil {
			return fmt.Errorf("stream address: %w", err)
		}
		_, pp, _ := net.SplitHostPort(s.PanelListen)
		_, sp, _ := net.SplitHostPort(s.StreamListen)
		if pp == sp {
			return errors.New("panel and stream ports must differ (or leave stream empty)")
		}
	}
	if len(s.APIToken) < 24 {
		return errors.New("API token too short")
	}
	return nil
}

func checkListen(a string) error {
	h, p, err := net.SplitHostPort(a)
	if err != nil {
		return errors.New("use ip:port, e.g. 0.0.0.0:8899")
	}
	if h != "" && net.ParseIP(h) == nil {
		return errors.New("bad IP")
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return errors.New("port must be 1-65535")
	}
	return nil
}

// PortFree says whether addr can be opened right now.
func PortFree(addr string) bool {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func CheckPassword(pw string) error {
	if len(pw) < 10 {
		return errors.New("password must be at least 10 characters")
	}
	if strings.ContainsAny(pw, "\n\r") {
		return errors.New("password has a line break")
	}
	return nil
}

// Hash gives "pbkdf2-sha256$<iter>$<salt>$<hash>".
func Hash(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	k, err := pbkdf2.Key(sha256.New, pw, salt, iterations, 32)
	if err != nil {
		return "", err
	}
	e := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iterations, e.EncodeToString(salt), e.EncodeToString(k)), nil
}

func Verify(pw, stored string) bool {
	p := strings.Split(stored, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return false
	}
	it, err := strconv.Atoi(p[1])
	if err != nil || it < 1000 {
		return false
	}
	e := base64.RawStdEncoding
	salt, err1 := e.DecodeString(p[2])
	want, err2 := e.DecodeString(p[3])
	if err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, it, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

func NewToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
