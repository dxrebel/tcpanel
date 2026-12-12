// Package auth handles panel sessions and slows down password guessing.
package auth

import (
	"crypto/rand"
	"encoding/base64"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	CookieName  = "tcp_session"
	sessionLife = 12 * time.Hour
	maxFails    = 5
	lockFor     = 15 * time.Minute
)

type session struct {
	user    string
	csrf    string
	expires time.Time
}

type Sessions struct {
	mu    sync.Mutex
	m     map[string]*session
	fails map[string][]time.Time // per client IP
}

func NewSessions() *Sessions {
	return &Sessions{m: map[string]*session{}, fails: map[string][]time.Time{}}
}

func rnd() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func ClientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// Locked reports whether this IP has too many recent failed logins.
func (s *Sessions) Locked(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := time.Now().Add(-lockFor)
	var keep []time.Time
	for _, t := range s.fails[ip] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	s.fails[ip] = keep
	return len(keep) >= maxFails
}

func (s *Sessions) Fail(ip string) {
	s.mu.Lock()
	s.fails[ip] = append(s.fails[ip], time.Now())
	s.mu.Unlock()
}

// Create starts a session and returns (cookie value, csrf token).
func (s *Sessions) Create(ip, user string) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.fails, ip)
	id, csrf := rnd(), rnd()
	s.m[id] = &session{user: user, csrf: csrf, expires: time.Now().Add(sessionLife)}
	return id, csrf
}

// Check returns user and csrf token for a valid session cookie.
func (s *Sessions) Check(r *http.Request) (user, csrf string, ok bool) {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return "", "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ss, found := s.m[c.Value]
	if !found || time.Now().After(ss.expires) {
		delete(s.m, c.Value)
		return "", "", false
	}
	return ss.user, ss.csrf, true
}

func (s *Sessions) Delete(r *http.Request) {
	if c, err := r.Cookie(CookieName); err == nil {
		s.mu.Lock()
		delete(s.m, c.Value)
		s.mu.Unlock()
	}
}

// DropAll logs everyone out (after a password change).
func (s *Sessions) DropAll() {
	s.mu.Lock()
	s.m = map[string]*session{}
	s.mu.Unlock()
}

func SetCookie(w http.ResponseWriter, r *http.Request, val string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: val, Path: "/", MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteStrictMode,
		Secure: r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")})
}
