// Package network lists the server's cards with live traffic, keeps the
// role of each card, and builds the firewall rules for the protection switches.
//
// The rules live only in tcpanel's own iptables chains (TCPANEL_IN,
// TCPANEL_OUT, TCPANEL_FWD), so rules of XUI, Astra or anything else are
// never touched. A small root service applies them (see Apply).
package network

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Role string

const (
	RoleMain   Role = "main"   // management / customer network
	RoleInput  Role = "input"  // FTA receiver multicast comes in here
	RoleOutput Role = "output" // direct cable to a server
	RoleUnused Role = ""
)

type Settings struct {
	Cards map[string]CardSetting `json:"cards"` // by card name, e.g. eno49
	// protection switches
	BlockMulticastMain bool `json:"block_multicast_main"`
	NoForwardMulticast bool `json:"no_forward_multicast"`
	TTL1               bool `json:"ttl1"`        // enforced by the command builder
	TieStreamToCard    bool `json:"tie_to_card"` // enforced by the panel
}

type CardSetting struct {
	Role  Role   `json:"role"`
	Label string `json:"label"`
}

type Card struct {
	Name      string   `json:"name"`
	Addresses []string `json:"addresses"`
	IPv4      string   `json:"ipv4"`
	MAC       string   `json:"mac"`
	Up        bool     `json:"up"`
	SpeedMbps int      `json:"speed_mbps"`
	RxMbps    float64  `json:"rx_mbps"`
	TxMbps    float64  `json:"tx_mbps"`
	Role      Role     `json:"role"`
	Label     string   `json:"label"`
}

func DefaultSettings() Settings {
	return Settings{Cards: map[string]CardSetting{}, BlockMulticastMain: false, NoForwardMulticast: true, TTL1: true, TieStreamToCard: true}
}

func LoadSettings(path string) Settings {
	s := DefaultSettings()
	b, err := os.ReadFile(path)
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	if s.Cards == nil {
		s.Cards = map[string]CardSetting{}
	}
	return s
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9_.:\-]{1,15}$`)

func (s Settings) Validate() error {
	mains := 0
	for name, c := range s.Cards {
		if !nameRe.MatchString(name) {
			return fmt.Errorf("bad card name %q", name)
		}
		switch c.Role {
		case RoleMain:
			mains++
		case RoleInput, RoleOutput, RoleUnused:
		default:
			return fmt.Errorf("card %s: unknown role %q", name, c.Role)
		}
		if len(c.Label) > 60 {
			return fmt.Errorf("card %s: label too long", name)
		}
	}
	if s.BlockMulticastMain && mains == 0 {
		return fmt.Errorf("choose which card is the main network before blocking multicast on it")
	}
	return nil
}

func SaveSettings(path string, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(s, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- traffic

type sample struct {
	t      time.Time
	rx, tx uint64
}

// Monitor samples /sys/class/net every 2 seconds.
type Monitor struct {
	mu   sync.Mutex
	last map[string]sample
	rate map[string][2]float64
}

func NewMonitor() *Monitor {
	m := &Monitor{last: map[string]sample{}, rate: map[string][2]float64{}}
	go func() {
		for {
			m.tick()
			time.Sleep(2 * time.Second)
		}
	}()
	return m
}

func readUint(path string) uint64 {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return v
}

func (m *Monitor) tick() {
	ifs, _ := net.Interfaces()
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, i := range ifs {
		base := filepath.Join("/sys/class/net", i.Name, "statistics")
		cur := sample{now, readUint(base + "/rx_bytes"), readUint(base + "/tx_bytes")}
		if p, ok := m.last[i.Name]; ok {
			dt := now.Sub(p.t).Seconds()
			if dt > 0 && cur.rx >= p.rx && cur.tx >= p.tx {
				m.rate[i.Name] = [2]float64{float64(cur.rx-p.rx) * 8 / dt / 1e6, float64(cur.tx-p.tx) * 8 / dt / 1e6}
			}
		}
		m.last[i.Name] = cur
	}
}

// Cards lists every card except loopback, with roles from settings.
func (m *Monitor) Cards(st Settings) []Card {
	ifs, _ := net.Interfaces()
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Card
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback != 0 {
			continue
		}
		c := Card{Name: i.Name, MAC: i.HardwareAddr.String(), Up: i.Flags&net.FlagUp != 0}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			c.Addresses = append(c.Addresses, a.String())
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && c.IPv4 == "" {
				c.IPv4 = ipn.IP.String()
			}
		}
		if sp := int(readUint(filepath.Join("/sys/class/net", i.Name, "speed"))); sp > 0 && sp < 1000000 {
			c.SpeedMbps = sp
		}
		r := m.rate[i.Name]
		c.RxMbps, c.TxMbps = r[0], r[1]
		cs := st.Cards[i.Name]
		c.Role, c.Label = cs.Role, cs.Label
		out = append(out, c)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out
}

// ---------------------------------------------------------------- firewall

// Rules returns iptables argument lists for our own chains.
func Rules(st Settings) [][]string {
	var r [][]string
	for name, c := range st.Cards {
		if c.Role == RoleMain && st.BlockMulticastMain {
			r = append(r,
				[]string{"-A", "TCPANEL_IN", "-i", name, "-d", "224.0.0.0/4", "-j", "DROP"},
				[]string{"-A", "TCPANEL_IN", "-i", name, "-p", "igmp", "-j", "DROP"},
				[]string{"-A", "TCPANEL_OUT", "-o", name, "-d", "224.0.0.0/4", "-j", "DROP"},
				[]string{"-A", "TCPANEL_OUT", "-o", name, "-p", "igmp", "-j", "DROP"})
		}
	}
	if st.NoForwardMulticast {
		r = append(r, []string{"-A", "TCPANEL_FWD", "-d", "224.0.0.0/4", "-j", "DROP"},
			[]string{"-A", "TCPANEL_FWD", "-p", "igmp", "-j", "DROP"})
	}
	return r
}

// Apply (run as root by tcpanel-netguard.service) rebuilds only our chains.
func Apply(st Settings) error {
	ipt := func(args ...string) error {
		out, err := exec.Command("iptables", append([]string{"-w"}, args...)...).CombinedOutput()
		if err != nil {
			return fmt.Errorf("iptables %s: %v: %s", strings.Join(args, " "), err, out)
		}
		return nil
	}
	for chain, parent := range map[string]string{"TCPANEL_IN": "INPUT", "TCPANEL_OUT": "OUTPUT", "TCPANEL_FWD": "FORWARD"} {
		if ipt("-n", "-L", chain) != nil {
			if err := ipt("-N", chain); err != nil {
				return err
			}
		}
		if err := ipt("-F", chain); err != nil {
			return err
		}
		if ipt("-C", parent, "-j", chain) != nil {
			if err := ipt("-I", parent, "1", "-j", chain); err != nil {
				return err
			}
		}
	}
	for _, r := range Rules(st) {
		if err := ipt(r...); err != nil {
			return err
		}
	}
	return nil
}
