package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"tcpanel/internal/auth"
	"tcpanel/internal/settings"
)

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	if s.Sessions.Locked(ip) {
		http.Error(w, "too many failed logins, wait 15 minutes", http.StatusTooManyRequests)
		return
	}
	var q struct{ Username, Password string }
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&q) != nil {
		http.Error(w, "bad json", 400)
		return
	}
	cur := s.Settings.Get()
	userOK := subtle.ConstantTimeCompare([]byte(q.Username), []byte(cur.Username)) == 1
	passOK := settings.Verify(q.Password, cur.PasswordHash) // always run: same time for bad user
	if !userOK || !passOK {
		s.Sessions.Fail(ip)
		time.Sleep(time.Second)
		http.Error(w, "wrong username or password", http.StatusUnauthorized)
		return
	}
	id, csrf := s.Sessions.Create(ip, cur.Username)
	auth.SetCookie(w, r, id, int((12 * time.Hour).Seconds()))
	writeJSON(w, map[string]string{"user": cur.Username, "csrf": csrf})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.Sessions.Delete(r)
	auth.SetCookie(w, r, "", -1)
	writeJSON(w, map[string]string{"ok": "1"})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	user, csrf, ok := s.Sessions.Check(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	writeJSON(w, map[string]string{"user": user, "csrf": csrf})
}

type settingsView struct {
	Username     string `json:"username"`
	Email        string `json:"email"`
	PanelListen  string `json:"panel_listen"`
	StreamListen string `json:"stream_listen"`
	APIToken     string `json:"api_token"`
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request) {
	c := s.Settings.Get()
	writeJSON(w, settingsView{c.Username, c.Email, c.PanelListen, c.StreamListen, c.APIToken})
}

func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Username        string `json:"username"`
		Email           string `json:"email"`
		PanelListen     string `json:"panel_listen"`
		StreamListen    string `json:"stream_listen"`
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		ConfirmPassword string `json:"confirm_password"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&q) != nil {
		http.Error(w, "bad json", 400)
		return
	}
	old := s.Settings.Get()
	if !settings.Verify(q.CurrentPassword, old.PasswordHash) {
		time.Sleep(time.Second)
		http.Error(w, "current password is wrong", http.StatusForbidden)
		return
	}
	q.PanelListen, q.StreamListen = strings.TrimSpace(q.PanelListen), strings.TrimSpace(q.StreamListen)
	pwChanged := q.NewPassword != ""
	err := s.Settings.Update(func(c *settings.Settings) error {
		c.Username, c.Email = strings.TrimSpace(q.Username), strings.TrimSpace(q.Email)
		if pwChanged {
			if q.NewPassword != q.ConfirmPassword {
				return errors.New("new passwords do not match")
			}
			if err := settings.CheckPassword(q.NewPassword); err != nil {
				return err
			}
			h, err := settings.Hash(q.NewPassword)
			if err != nil {
				return err
			}
			c.PasswordHash = h
		}
		if q.PanelListen != old.PanelListen && !settings.PortFree(q.PanelListen) {
			return errors.New("panel port is already used by another program")
		}
		if q.StreamListen != "" && q.StreamListen != old.StreamListen && !settings.PortFree(q.StreamListen) {
			return errors.New("stream port is already used by another program")
		}
		c.PanelListen, c.StreamListen = q.PanelListen, q.StreamListen
		return nil
	})
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	cur := s.Settings.Get()
	moved := cur.PanelListen != old.PanelListen || cur.StreamListen != old.StreamListen
	writeJSON(w, map[string]any{"ok": true, "relogin": pwChanged || cur.Username != old.Username, "moved": moved, "panel_listen": cur.PanelListen})
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	if pwChanged || cur.Username != old.Username {
		s.Sessions.DropAll()
	}
	if moved && s.ApplyListen != nil {
		go func() { time.Sleep(500 * time.Millisecond); _ = s.ApplyListen(cur) }()
	}
}

func (s *Server) newToken(w http.ResponseWriter, r *http.Request) {
	tok := settings.NewToken()
	if err := s.Settings.Update(func(c *settings.Settings) error { c.APIToken = tok; return nil }); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, map[string]string{"api_token": tok})
}
