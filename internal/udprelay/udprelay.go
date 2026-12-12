// Package udprelay reads every UDP/RTP input once and copies it to each
// channel that uses it, over 127.0.0.1.
//
// Why: when two programs bind the same *unicast* UDP port (SO_REUSEADDR),
// Linux gives every packet to only one of them (the newest). With 5 channels
// split from one input, each FFmpeg would starve the others, hit its 15 s
// "no packets" timeout and restart, again and again. One reader here fixes it,
// and also gives the input bitrate of UDP channels.
package udprelay

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

type Relay struct {
	mu      sync.Mutex
	sources map[string]*source // key: host:port|nic
	users   map[int]*user      // key: consumer id (stream id; scans use negative ids)
}

type user struct {
	key  string
	port int
}

type source struct {
	key     string
	conn    *net.UDPConn
	out     *net.UDPConn
	mu      sync.Mutex
	targets map[int]*net.UDPAddr
	bytes   atomic.Int64
	kbps    atomic.Int64
	packets atomic.Int64
	done    chan struct{}
}

func New() *Relay {
	return &Relay{sources: map[string]*source{}, users: map[int]*user{}}
}

// Attach gives consumer id its own local URL carrying the packets of src.
// src is an FFmpeg-style address like udp://@239.1.1.1:1234?... or
// udp://@192.168.22.39:40309?...; nicIP is the card for multicast joins.
// Calling it again with the same input keeps the same local port.
func (r *Relay) Attach(id int, src, nicIP string, timeoutSec int) (string, error) {
	host, port, err := hostPort(src)
	if err != nil {
		return "", err
	}
	key := net.JoinHostPort(host, port)
	if ip := net.ParseIP(host); ip != nil && ip.IsMulticast() {
		key += "|" + nicIP // the card matters only for multicast joins
	} else {
		nicIP = "" // unicast: one socket per port, whatever card was named
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if u, ok := r.users[id]; ok && u.key != key {
		r.detachLocked(id)
	}
	s := r.sources[key]
	if s == nil {
		s, err = open(key, host, port, nicIP)
		if err != nil {
			return "", err
		}
		r.sources[key] = s
	}
	u := r.users[id]
	if u == nil {
		p, err := freePort()
		if err != nil {
			return "", err
		}
		u = &user{key: key, port: p}
		r.users[id] = u
		s.mu.Lock()
		s.targets[id] = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p}
		s.mu.Unlock()
	}
	q := "fifo_size=1000000&overrun_nonfatal=1&buffer_size=8388608"
	if timeoutSec > 0 {
		q += fmt.Sprintf("&timeout=%d", timeoutSec*1000000)
	}
	return fmt.Sprintf("udp://@127.0.0.1:%d?%s", u.port, q), nil
}

// Detach stops copying to consumer id; the input is closed when nobody uses it.
func (r *Relay) Detach(id int) {
	r.mu.Lock()
	r.detachLocked(id)
	r.mu.Unlock()
}

func (r *Relay) detachLocked(id int) {
	u := r.users[id]
	if u == nil {
		return
	}
	delete(r.users, id)
	s := r.sources[u.key]
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.targets, id)
	left := len(s.targets)
	s.mu.Unlock()
	if left == 0 {
		delete(r.sources, u.key)
		close(s.done)
		s.conn.Close()
		s.out.Close()
	}
}

// Kbps is the measured input bitrate seen by consumer id (0 if none).
func (r *Relay) Kbps(id int) float64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if u := r.users[id]; u != nil {
		if s := r.sources[u.key]; s != nil {
			return float64(s.kbps.Load())
		}
	}
	return 0
}

// Inputs lists the open inputs (for diagnostics).
func (r *Relay) Inputs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for k, s := range r.sources {
		s.mu.Lock()
		n := len(s.targets)
		s.mu.Unlock()
		out = append(out, fmt.Sprintf("%s -> %d users, %d kbps", k, n, s.kbps.Load()))
	}
	return out
}

func hostPort(src string) (string, string, error) {
	u, err := url.Parse(src)
	if err != nil {
		return "", "", err
	}
	h, p, err := net.SplitHostPort(strings.TrimPrefix(u.Host, "@"))
	if err != nil {
		return "", "", fmt.Errorf("udp address %q: %v", src, err)
	}
	return h, p, nil
}

func open(key, host, port, nicIP string) (*source, error) {
	var conn *net.UDPConn
	var err error
	ip := net.ParseIP(host)
	if ip != nil && ip.IsMulticast() {
		var ifc *net.Interface
		if nicIP != "" {
			ifc = interfaceByIP(nicIP)
		}
		addr, _ := net.ResolveUDPAddr("udp4", net.JoinHostPort(host, port))
		conn, err = net.ListenMulticastUDP("udp4", ifc, addr)
	} else {
		lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
			var e error
			_ = c.Control(func(fd uintptr) {
				e = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
			})
			return e
		}}
		var pc net.PacketConn
		pc, err = lc.ListenPacket(context.Background(), "udp4", net.JoinHostPort(host, port))
		if err == nil {
			conn = pc.(*net.UDPConn)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read %s: %v", net.JoinHostPort(host, port), err)
	}
	_ = conn.SetReadBuffer(16 << 20)
	out, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		conn.Close()
		return nil, err
	}
	_ = out.SetWriteBuffer(16 << 20)
	s := &source{key: key, conn: conn, out: out, targets: map[int]*net.UDPAddr{}, done: make(chan struct{})}
	go s.read()
	go s.rate()
	return s, nil
}

func (s *source) read() {
	buf := make([]byte, 65536)
	var list []*net.UDPAddr
	for {
		n, _, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.done:
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		data := buf[:n]
		if n >= 12 && data[0] != 0x47 && data[0]&0xC0 == 0x80 { // RTP: drop the header
			hl := 12 + 4*int(data[0]&0x0F)
			if data[0]&0x10 != 0 && n >= hl+4 {
				hl += 4 + 4*(int(data[hl+2])<<8|int(data[hl+3]))
			}
			if hl >= n {
				continue
			}
			data = data[hl:]
		}
		s.bytes.Add(int64(len(data)))
		s.packets.Add(1)
		s.mu.Lock()
		list = list[:0]
		for _, a := range s.targets {
			list = append(list, a)
		}
		s.mu.Unlock()
		for _, a := range list {
			_, _ = s.out.WriteToUDP(data, a)
		}
	}
}

func (s *source) rate() {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	last := s.bytes.Load()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			b := s.bytes.Load()
			s.kbps.Store((b - last) * 8 / 2 / 1000)
			last = b
		}
	}
}

func freePort() (int, error) {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return 0, err
	}
	p := c.LocalAddr().(*net.UDPAddr).Port
	c.Close()
	return p, nil
}

func interfaceByIP(ip string) *net.Interface {
	ifs, _ := net.Interfaces()
	for i := range ifs {
		addrs, _ := ifs[i].Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.String() == ip {
				return &ifs[i]
			}
		}
	}
	return nil
}
