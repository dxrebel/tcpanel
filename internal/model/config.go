package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type AudioPreset struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Codec    string `json:"codec"`
	Bitrate  int    `json:"bitrate_kbps"`
	Channels int    `json:"channels"` // 0 = keep source
}

// Category groups channels (Live, Sports, Movies ...), like XAccel's CATEGORY.
type Category struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"` // live, movie, series, radio
}

// Bouquet is a named list of channels, like XAccel's BOUQUET.
type Bouquet struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type Config struct {
	Profiles     []Profile     `json:"profiles"`
	Streams      []Stream      `json:"streams"`
	AudioPresets []AudioPreset `json:"audio_presets"`
	Categories   []Category    `json:"categories"`
	Bouquets     []Bouquet     `json:"bouquets"`
	Adapters     []Adapter     `json:"adapters"` // DVB tuners; streams use them as dvb://<id>
}

// Adapter is one tuned DVB-S/S2 transponder (like an Astra adapter).
type Adapter struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Enabled    bool   `json:"enabled"`
	Adapter    int    `json:"adapter"`     // /dev/dvb/adapterN
	System     string `json:"system"`      // dvbs | dvbs2
	FreqMHz    int    `json:"freq_mhz"`    // 11760
	Pol        string `json:"pol"`         // H V L R
	SymbolRate int    `json:"symbol_rate"` // kBaud 34270
	Modulation string `json:"modulation"`  // auto qpsk 8psk 16apsk 32apsk
	LNB        string `json:"lnb"`         // universal | c | single
	LOF1       int    `json:"lof1"`
	LOF2       int    `json:"lof2"`
	SLOF       int    `json:"slof"`
	Diseqc     int    `json:"diseqc"` // 0 none, 1..4
	StreamID   int    `json:"stream_id"`
}

func (c *Config) Adapter(id int) *Adapter {
	for i := range c.Adapters {
		if c.Adapters[i].ID == id {
			return &c.Adapters[i]
		}
	}
	return nil
}

func (c *Config) NextAdapterID() int {
	n := 0
	for _, a := range c.Adapters {
		if a.ID > n {
			n = a.ID
		}
	}
	return n + 1
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.Check(); err != nil {
		return nil, err
	}
	return &c, nil
}

// Check finds broken references and duplicate ids.
func (c *Config) Check() error {
	seen := map[int]bool{}
	for _, p := range c.Profiles {
		if seen[p.ID] || p.ID <= 0 {
			return fmt.Errorf("profile id %d is missing or used twice", p.ID)
		}
		seen[p.ID] = true
	}
	seen = map[int]bool{}
	for _, s := range c.Streams {
		if seen[s.ID] || s.ID <= 0 || s.ID > 2000 {
			return fmt.Errorf("stream id %d is missing, too big or used twice", s.ID)
		}
		seen[s.ID] = true
		if s.Custom == nil && c.Profile(s.ProfileID) == nil {
			return fmt.Errorf("stream %d: profile %d not found", s.ID, s.ProfileID)
		}
		if strings.TrimSpace(s.Name) == "" {
			return fmt.Errorf("stream %d has no name", s.ID)
		}
	}
	seen = map[int]bool{}
	for _, a := range c.Adapters {
		if seen[a.ID] || a.ID <= 0 {
			return fmt.Errorf("adapter id %d is missing or used twice", a.ID)
		}
		seen[a.ID] = true
	}
	return nil
}

func (c *Config) Save(path string) error {
	if err := c.Check(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Clone gives a deep copy (via JSON) so a change can be tried safely.
func (c *Config) Clone() *Config {
	b, _ := json.Marshal(c)
	var n Config
	_ = json.Unmarshal(b, &n)
	return &n
}

func (c *Config) Profile(id int) *Profile {
	for i := range c.Profiles {
		if c.Profiles[i].ID == id {
			return &c.Profiles[i]
		}
	}
	return nil
}

func (c *Config) Stream(id int) *Stream {
	for i := range c.Streams {
		if c.Streams[i].ID == id {
			return &c.Streams[i]
		}
	}
	return nil
}

func (c *Config) NextStreamID() int {
	n := 1
	for _, s := range c.Streams {
		if s.ID >= n {
			n = s.ID + 1
		}
	}
	return n
}

func (c *Config) NextProfileID() int {
	n := 1
	for _, p := range c.Profiles {
		if p.ID >= n {
			n = p.ID + 1
		}
	}
	return n
}

// Effective is the profile a stream really runs with: its own settings or the
// saved profile, then the channel's mode and logo on top.
func (c *Config) Effective(s Stream) (Profile, error) {
	var p Profile
	if s.Custom != nil {
		p = *s.Custom
	} else if sp := c.Profile(s.ProfileID); sp != nil {
		p = *sp
	} else {
		return p, fmt.Errorf("profile %d not found", s.ProfileID)
	}
	if s.Mode != "" {
		p.Mode = s.Mode
	}
	if s.Overlay != nil {
		p.Overlay = s.Overlay
	}
	if s.OverlayText != nil {
		p.OverlayText = s.OverlayText
		if s.OverlayText.Text == "" {
			p.OverlayText = nil
		}
	}
	if p.Mode == ModeLogo && (p.Overlay == nil || p.Overlay.Image == "") {
		return p, errors.New("mode is 'transcode with logo' but no logo is chosen")
	}
	if p.Mode != ModeLogo {
		p.Overlay = nil
	}
	return p, nil
}
