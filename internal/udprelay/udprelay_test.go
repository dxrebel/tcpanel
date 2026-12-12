package udprelay

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Two channels on one unicast port, named with and without a card, must both
// get every packet through one shared socket.
func TestSharedUnicast(t *testing.T) {
	r := New()
	free, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	src := "udp://@127.0.0.1:" + strconv.Itoa(port) + "?reuse=1"
	u1, err := r.Attach(1, src, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	u2, err := r.Attach(2, src, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.sources) != 1 {
		t.Fatalf("want 1 shared input, got %d: %v", len(r.sources), r.Inputs())
	}
	listen := func(u string) *net.UDPConn {
		hp := strings.TrimPrefix(strings.SplitN(u, "?", 2)[0], "udp://@")
		a, _ := net.ResolveUDPAddr("udp4", hp)
		c, err := net.ListenUDP("udp4", a)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c1, c2 := listen(u1), listen(u2)
	defer c1.Close()
	defer c2.Close()
	tx, _ := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	pkt := make([]byte, 1316)
	pkt[0] = 0x47
	for i := 0; i < 20; i++ {
		tx.Write(pkt)
	}
	for i, c := range []*net.UDPConn{c1, c2} {
		c.SetReadDeadline(time.Now().Add(2 * time.Second))
		n := 0
		buf := make([]byte, 2000)
		for n < 20 {
			if _, _, err := c.ReadFromUDP(buf); err != nil {
				break
			}
			n++
		}
		if n != 20 {
			t.Fatalf("channel %d got %d of 20 packets", i+1, n)
		}
	}
	r.Detach(1)
	r.Detach(2)
	if len(r.sources) != 0 {
		t.Fatal("input not closed after last channel left")
	}
}
