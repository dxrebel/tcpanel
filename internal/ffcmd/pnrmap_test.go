package ffcmd

import (
	"strings"
	"testing"

	"tcpanel/internal/model"
)

// When the relay hands back a clean single-program TS (program selected via the
// UDPIn callback), the copy map must be plain global specifiers (0:v:0 + the
// chosen audio), not 0:p:N or a by-PID map.
func TestProgramFilteredMap(t *testing.T) {
	s := model.Stream{
		ID: 1, Mode: model.ModeCopy, Program: 5002, AudioTrack: 2,
		Sources: []string{"udp://@224.2.2.2:2008"},
		Outputs: []model.Output{{Type: model.OutHTTPTS}},
	}
	env := Env{WorkDir: "/tmp", UDPIn: func(u, nic string, prog int) (string, error) {
		if prog != 5002 {
			t.Fatalf("UDPIn got program %d, want 5002", prog)
		}
		return "udp://@127.0.0.1:30999?fifo_size=1000000", nil // relay's filtered local URL
	}}
	plan, err := Build(s, model.Profile{}, -1, 0, env)
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(plan.Args, " ")
	if strings.Contains(cmd, "0:p:5002") {
		t.Fatalf("still maps by program: %s", cmd)
	}
	if strings.Contains(cmd, "0:#0x") {
		t.Fatalf("unexpected by-PID map on filtered input: %s", cmd)
	}
	if !strings.Contains(cmd, "-map 0:v:0") {
		t.Fatalf("no plain video map: %s", cmd)
	}
	// AudioTrack 2 is selected at -map, so the tee select must not re-filter to a:1
	if !strings.Contains(cmd, "-map 0:a:1") {
		t.Fatalf("audio track 2 not mapped as 0:a:1: %s", cmd)
	}
}
