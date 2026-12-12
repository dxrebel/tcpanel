package ffcmd

import (
	"net"
	"strings"
	"testing"
)

func firstCard(t *testing.T) (string, string) {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
				return i.Name, n.IP.String()
			}
		}
	}
	t.Skip("no card with IPv4")
	return "", ""
}

func TestResolveUDP(t *testing.T) {
	card, ip := firstCard(t)
	// Astra style multicast: card name gives localaddr
	u, nic, err := ResolveUDP("udp://"+card+"@239.1.1.1:1234", "", 10)
	if err != nil || nic != ip || !strings.HasPrefix(u, "udp://@239.1.1.1:1234?") || !strings.Contains(u, "localaddr="+ip) || !strings.Contains(u, "timeout=10000000") {
		t.Fatalf("multicast: %s %s %v", u, nic, err)
	}
	// Astra style unicast to this server's own IP: listen on that IP
	u, _, err = ResolveUDP("udp://"+card+"@"+ip+":40309", "", 0)
	if err != nil || !strings.HasPrefix(u, "udp://@"+ip+":40309?") || strings.Contains(u, "localaddr") {
		t.Fatalf("unicast: %s %v", u, err)
	}
	// remote unicast IP: listen on all cards
	u, _, _ = ResolveUDP("udp://8.8.8.8:5000", "", 0)
	if !strings.HasPrefix(u, "udp://@:5000?") {
		t.Fatalf("remote: %s", u)
	}
	// FFmpeg style stays the same
	u, _, _ = ResolveUDP("udp://@239.2.2.2:5000?pkt_size=1316", "10.0.0.5", 0)
	if !strings.HasPrefix(u, "udp://@239.2.2.2:5000?pkt_size=1316&") || !strings.Contains(u, "localaddr=10.0.0.5") {
		t.Fatalf("ffmpeg style: %s", u)
	}
	// card that does not exist (the person's eno3)
	if _, _, err := ResolveUDP("udp://eno3@192.168.22.39:40309", "", 0); err == nil || !strings.Contains(err.Error(), "eno3") || !strings.Contains(err.Error(), card) {
		t.Fatalf("missing card should name the real cards: %v", err)
	}
}
