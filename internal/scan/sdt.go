package scan

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// Service is one entry of the DVB Service Description Table (PID 0x11).
type Service struct {
	Name     string
	Provider string
	Type     int
}

// ReadSDT reads the raw MPEG-TS of a udp://, http(s):// or file input for up
// to `wait` and returns service names by program number. ffprobe often stops
// before the SDT arrives, which is why the names were empty.
func ReadSDT(ctx context.Context, rawURL, nicIP string, wait time.Duration) (map[int]Service, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	r, closeFn, err := openTS(ctx, rawURL, nicIP)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	return parseSDT(ctx, r), nil
}

// openTS gives a reader of TS packets for the input.
func openTS(ctx context.Context, raw, nicIP string) (io.Reader, func(), error) {
	switch {
	case strings.HasPrefix(raw, "/"):
		f, err := os.Open(raw)
		if err != nil {
			return nil, nil, err
		}
		return f, func() { f.Close() }, nil
	case strings.HasPrefix(raw, "http://"), strings.HasPrefix(raw, "https://"):
		req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, nil, err
		}
		return resp.Body, func() { resp.Body.Close() }, nil
	case strings.HasPrefix(raw, "udp://"), strings.HasPrefix(raw, "rtp://"):
		u, err := url.Parse(raw)
		if err != nil {
			return nil, nil, err
		}
		host := strings.TrimPrefix(u.Host, "@")
		h, port, err := net.SplitHostPort(host)
		if err != nil {
			return nil, nil, err
		}
		ip := net.ParseIP(h)
		var conn *net.UDPConn
		if ip != nil && ip.IsMulticast() {
			var ifc *net.Interface
			if nicIP != "" {
				ifc = interfaceByIP(nicIP)
			}
			addr, _ := net.ResolveUDPAddr("udp4", net.JoinHostPort(h, port))
			conn, err = net.ListenMulticastUDP("udp4", ifc, addr) // sets SO_REUSEADDR
		} else {
			lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
				var e error
				_ = c.Control(func(fd uintptr) {
					e = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
				})
				return e
			}}
			var pc net.PacketConn
			pc, err = lc.ListenPacket(ctx, "udp4", net.JoinHostPort(h, port))
			if err == nil {
				conn = pc.(*net.UDPConn)
			}
		}
		if err != nil {
			return nil, nil, err
		}
		_ = conn.SetReadBuffer(4 << 20)
		go func() { <-ctx.Done(); conn.Close() }()
		pr, pw := io.Pipe()
		go func() {
			buf := make([]byte, 65536)
			for {
				n, _, err := conn.ReadFromUDP(buf)
				if err != nil {
					pw.CloseWithError(err)
					return
				}
				data := buf[:n]
				if n >= 12 && data[0]&0xC0 == 0x80 && data[0] != 0x47 { // RTP header
					data = data[12:]
				}
				if _, err := pw.Write(data); err != nil {
					return
				}
			}
		}()
		return pr, func() { conn.Close(); pr.Close() }, nil
	}
	return nil, nil, errors.New("unsupported input for SDT")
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

// parseSDT collects SDT sections from PID 0x11 until ctx ends or all
// sections of one version were seen.
func parseSDT(ctx context.Context, r io.Reader) map[int]Service {
	br := bufio.NewReaderSize(r, 1<<16)
	out := map[int]Service{}
	var sec []byte
	seen := map[int]bool{}
	last := -1
	pkt := make([]byte, 188)
	for ctx.Err() == nil {
		// find sync
		b, err := br.ReadByte()
		if err != nil {
			break
		}
		if b != 0x47 {
			continue
		}
		pkt[0] = b
		if _, err := io.ReadFull(br, pkt[1:]); err != nil {
			break
		}
		pid := int(pkt[1]&0x1F)<<8 | int(pkt[2])
		if pid != 0x11 {
			continue
		}
		pusi := pkt[1]&0x40 != 0
		p := 4
		if afc := (pkt[3] >> 4) & 3; afc == 2 || afc == 3 {
			p += 1 + int(pkt[4])
		}
		if p >= 188 {
			continue
		}
		payload := pkt[p:]
		if pusi {
			ptr := int(payload[0])
			if 1+ptr > len(payload) {
				continue
			}
			sec = append([]byte(nil), payload[1+ptr:]...)
		} else if sec != nil {
			sec = append(sec, payload...)
		}
		if len(sec) < 3 {
			continue
		}
		slen := int(sec[1]&0x0F)<<8 | int(sec[2])
		if len(sec) < 3+slen {
			continue
		}
		s := sec[:3+slen]
		sec = nil
		if s[0] != 0x42 || slen < 12 { // SDT actual
			continue
		}
		secNo, lastSec := int(s[6]), int(s[7])
		for i := 11; i+5 <= 3+slen-4; {
			sid := int(s[i])<<8 | int(s[i+1])
			dlen := int(s[i+3]&0x0F)<<8 | int(s[i+4])
			d := i + 5
			end := d + dlen
			if end > 3+slen-4 {
				break
			}
			for d+2 <= end {
				tag, l := s[d], int(s[d+1])
				if d+2+l > end {
					break
				}
				if tag == 0x48 && l >= 3 { // service_descriptor
					body := s[d+2 : d+2+l]
					st := int(body[0])
					pl := int(body[1])
					if 2+pl < len(body) {
						prov := body[2 : 2+pl]
						nl := int(body[2+pl])
						if 3+pl+nl <= len(body) {
							out[sid] = Service{Name: dvbText(body[3+pl : 3+pl+nl]), Provider: dvbText(prov), Type: st}
						}
					}
				}
				d += 2 + l
			}
			i = end
		}
		seen[secNo] = true
		last = lastSec
		if last >= 0 && len(seen) > last && len(out) > 0 {
			break // every section of the table seen
		}
	}
	return out
}

// dvbText decodes DVB strings: an optional character table byte first.
func dvbText(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if b[0] == 0x10 && len(b) >= 3 { // ISO 8859-n
		b = b[3:]
	} else if b[0] == 0x15 { // UTF-8
		return strings.TrimSpace(string(b[1:]))
	} else if b[0] < 0x20 {
		b = b[1:]
	}
	r := make([]rune, 0, len(b))
	for _, c := range b {
		if c >= 0x80 && c < 0xA0 { // DVB control codes (emphasis, CR/LF)
			continue
		}
		r = append(r, rune(c)) // Latin-1 for the rest
	}
	return strings.TrimSpace(string(r))
}
