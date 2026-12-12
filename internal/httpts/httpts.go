// Package httpts serves MPEG-TS over HTTP. FFmpeg sends each variant to a
// loopback UDP port; one reader per port copies the packets to every viewer.
package httpts

import (
	"net"
	"net/http"
	"sync"
	"time"
)

type Hub struct {
	mu    sync.Mutex
	feeds map[int]*feed
}

type feed struct {
	mu      sync.Mutex
	clients map[chan []byte]struct{}
	bytes   uint64  // received from FFmpeg since start
	last    uint64  // value at the previous rate sample
	kbps    float64 // measured output bitrate of this feed
}

func New() *Hub {
	h := &Hub{feeds: map[int]*feed{}}
	go h.rateLoop()
	return h
}

// rateLoop turns byte counters into kbit/s every 2 seconds.
func (h *Hub) rateLoop() {
	for {
		time.Sleep(2 * time.Second)
		h.mu.Lock()
		for _, f := range h.feeds {
			f.mu.Lock()
			f.kbps = float64(f.bytes-f.last) * 8 / 2 / 1000
			f.last = f.bytes
			f.mu.Unlock()
		}
		h.mu.Unlock()
	}
}

// Clients is the number of viewers watching this port right now.
func (h *Hub) Clients(port int) int {
	h.mu.Lock()
	f, ok := h.feeds[port]
	h.mu.Unlock()
	if !ok {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.clients)
}

// Kbps is the measured MPEG-TS bitrate FFmpeg sends to this port (0 if none).
func (h *Hub) Kbps(port int) float64 {
	h.mu.Lock()
	f, ok := h.feeds[port]
	h.mu.Unlock()
	if !ok {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kbps
}

// Feed starts (once) a reader on 127.0.0.1:port.
func (h *Hub) feed(port int) (*feed, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if f, ok := h.feeds[port]; ok {
		return f, nil
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadBuffer(8 << 20)
	f := &feed{clients: map[chan []byte]struct{}{}}
	h.feeds[port] = f
	go func() {
		buf := make([]byte, 65536)
		for {
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			pkt := append([]byte(nil), buf[:n]...)
			f.mu.Lock()
			f.bytes += uint64(n)
			for c := range f.clients {
				select {
				case c <- pkt:
				default: // slow viewer: drop rather than block everyone
				}
			}
			f.mu.Unlock()
		}
	}()
	return f, nil
}

// Listen opens the port up front so FFmpeg's packets are not refused.
func (h *Hub) Listen(port int) error { _, err := h.feed(port); return err }

// Serve streams the feed to one HTTP viewer until they disconnect.
func (h *Hub) Serve(w http.ResponseWriter, r *http.Request, port int) {
	f, err := h.feed(port)
	if err != nil {
		http.Error(w, "feed unavailable", http.StatusServiceUnavailable)
		return
	}
	ch := make(chan []byte, 2048)
	f.mu.Lock()
	f.clients[ch] = struct{}{}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); delete(f.clients, ch); f.mu.Unlock() }()

	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-cache")
	fl, _ := w.(http.Flusher)
	idle := time.NewTimer(15 * time.Second)
	defer idle.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-idle.C:
			return // no data for 15 s: channel is down
		case pkt := <-ch:
			if _, err := w.Write(pkt); err != nil {
				return
			}
			if fl != nil && len(ch) == 0 {
				fl.Flush()
			}
			idle.Reset(15 * time.Second)
		}
	}
}
