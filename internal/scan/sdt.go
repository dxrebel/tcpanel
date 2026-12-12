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
	"strconv"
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
		sdtSection(s, out)
		seen[secNo] = true
		last = lastSec
		if last >= 0 && len(seen) > last && len(out) > 0 {
			break // every section of the table seen
		}
	}
	return out
}

// sdtSection reads the services of one complete SDT section.
func sdtSection(s []byte, out map[int]Service) {
	slen := len(s) - 3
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
}

// Info is what ReadInfo finds in the raw TS.
type Info struct {
	Services  map[int]Service
	Scrambled map[int]bool      // program -> its video/audio packets are scrambled
	CA        map[int]bool      // program -> PMT has a CA descriptor (encrypted service)
	PMT       map[int]*ProgInfo // program -> PID/codec/language detail (Astra-style)
}

// ProgInfo is the detail of one program's PMT.
type ProgInfo struct {
	PCR   int      `json:"pcr"`
	Video []ESInfo `json:"video"`
	Audio []ESInfo `json:"audio"`
	Other []ESInfo `json:"other"`
	CAIDs []int    `json:"ca_ids"` // CA_system_id values (06f2, 0944, ...)
}

// ESInfo is one elementary stream (video/audio/data) of a program.
type ESInfo struct {
	PID   int    `json:"pid"`
	Codec string `json:"codec"`
	Lang  string `json:"lang,omitempty"`
}

func streamCodec(t byte) (kind, codec string) {
	switch t {
	case 0x01, 0x02:
		return "video", "MPEG-2"
	case 0x1b:
		return "video", "H.264"
	case 0x24:
		return "video", "HEVC"
	case 0x03, 0x04:
		return "audio", "MP2"
	case 0x0f:
		return "audio", "AAC"
	case 0x11:
		return "audio", "AAC-LATM"
	case 0x81, 0x87:
		return "audio", "AC-3"
	case 0x06:
		return "data", "private" // could be AC-3/teletext/subtitle (seen in descriptors)
	case 0x05:
		return "data", "private"
	default:
		return "data", "type 0x" + strconv.FormatInt(int64(t), 16)
	}
}

// ReadInfo reads the TS for `wait`: SDT names, and which programs are
// scrambled (encrypted channels cannot be played without a CAM).
func ReadInfo(ctx context.Context, rawURL, nicIP string, wait time.Duration) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	r, closeFn, err := openTS(ctx, rawURL, nicIP)
	if err != nil {
		return Info{}, err
	}
	defer closeFn()
	return parseInfo(ctx, r), nil
}

func parseInfo(ctx context.Context, r io.Reader) Info {
	in := Info{Services: map[int]Service{}, Scrambled: map[int]bool{}, CA: map[int]bool{}, PMT: map[int]*ProgInfo{}}
	br := bufio.NewReaderSize(r, 1<<16)
	secs := map[int][]byte{}
	pmtPID := map[int]int{} // pid -> program
	esProg := map[int]int{} // elementary pid -> program
	total, scr := map[int]int{}, map[int]int{}
	pkt := make([]byte, 188)
	for ctx.Err() == nil {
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
		afc := (pkt[3] >> 4) & 3
		if afc&1 != 0 { // has payload
			total[pid]++
			if pkt[3]&0xC0 != 0 {
				scr[pid]++
			}
		}
		_, isPMT := pmtPID[pid]
		if pid != 0 && pid != 0x11 && !isPMT {
			continue
		}
		p := 4
		if afc == 2 || afc == 3 {
			p += 1 + int(pkt[4])
		}
		if p >= 188 || afc&1 == 0 {
			continue
		}
		payload := pkt[p:]
		if pkt[1]&0x40 != 0 {
			ptr := int(payload[0])
			if 1+ptr > len(payload) {
				continue
			}
			secs[pid] = append([]byte(nil), payload[1+ptr:]...)
		} else if secs[pid] != nil {
			secs[pid] = append(secs[pid], payload...)
		}
		sec := secs[pid]
		if len(sec) < 3 {
			continue
		}
		slen := int(sec[1]&0x0F)<<8 | int(sec[2])
		if len(sec) < 3+slen {
			continue
		}
		s := sec[:3+slen]
		secs[pid] = nil
		switch {
		case pid == 0 && s[0] == 0x00 && slen >= 9: // PAT
			for i := 8; i+4 <= 3+slen-4; i += 4 {
				prog := int(s[i])<<8 | int(s[i+1])
				pp := int(s[i+2]&0x1F)<<8 | int(s[i+3])
				if prog != 0 {
					pmtPID[pp] = prog
				}
			}
		case pid == 0x11 && s[0] == 0x42 && slen >= 12:
			sdtSection(s, in.Services)
		case isPMT && s[0] == 0x02 && slen >= 13:
			prog := int(s[3])<<8 | int(s[4])
			pi := &ProgInfo{} // rebuilt from this (latest) PMT section, not appended
			in.PMT[prog] = pi
			pi.PCR = int(s[8]&0x1F)<<8 | int(s[9])
			pil := int(s[10]&0x0F)<<8 | int(s[11])
			progCA := s[12:min(12+pil, 3+slen-4)]
			if hasCA(progCA) {
				in.CA[prog] = true
			}
			addCAIDs(pi, progCA)
			for i := 12 + pil; i+5 <= 3+slen-4; {
				st := s[i]
				es := int(s[i+1]&0x1F)<<8 | int(s[i+2])
				il := int(s[i+3]&0x0F)<<8 | int(s[i+4])
				esProg[es] = prog
				desc := s[i+5 : min(i+5+il, 3+slen-4)]
				if hasCA(desc) {
					in.CA[prog] = true
				}
				addCAIDs(pi, desc)
				kind, codec := streamCodec(st)
				if c2 := descCodec(desc); c2 != "" { // AC-3/teletext/subtitle via descriptor
					codec = c2
					if st == 0x06 {
						kind = "audio"
						if c2 == "teletext" || c2 == "subtitle" {
							kind = "data"
						}
					}
				}
				e := ESInfo{PID: es, Codec: codec, Lang: descLang(desc)}
				switch kind {
				case "video":
					pi.Video = append(pi.Video, e)
				case "audio":
					pi.Audio = append(pi.Audio, e)
				default:
					pi.Other = append(pi.Other, e)
				}
				i += 5 + il
			}
		}
	}
	for es, prog := range esProg {
		if total[es] > 10 && scr[es]*2 > total[es] {
			in.Scrambled[prog] = true
		}
	}
	return in
}

func hasCA(desc []byte) bool {
	for d := 0; d+2 <= len(desc); d += 2 + int(desc[d+1]) {
		if desc[d] == 0x09 {
			return true
		}
	}
	return false
}

// addCAIDs collects CA_system_id values from CA descriptors (tag 0x09).
func addCAIDs(pi *ProgInfo, desc []byte) {
	for d := 0; d+2 <= len(desc); d += 2 + int(desc[d+1]) {
		if desc[d] == 0x09 && int(desc[d+1]) >= 2 && d+4 <= len(desc) {
			id := int(desc[d+2])<<8 | int(desc[d+3])
			dup := false
			for _, x := range pi.CAIDs {
				if x == id {
					dup = true
				}
			}
			if !dup {
				pi.CAIDs = append(pi.CAIDs, id)
			}
		}
	}
}

// descLang reads the ISO-639 language descriptor (tag 0x0A).
func descLang(desc []byte) string {
	for d := 0; d+2 <= len(desc); d += 2 + int(desc[d+1]) {
		if desc[d] == 0x0A && int(desc[d+1]) >= 3 && d+5 <= len(desc) {
			return strings.ToLower(strings.TrimSpace(string(desc[d+2 : d+5])))
		}
	}
	return ""
}

// descCodec spots AC-3, teletext and subtitle streams carried on type 0x06.
func descCodec(desc []byte) string {
	for d := 0; d+2 <= len(desc); d += 2 + int(desc[d+1]) {
		switch desc[d] {
		case 0x6a, 0x7a: // AC-3 / enhanced AC-3 descriptor
			return "AC-3"
		case 0x56:
			return "teletext"
		case 0x59:
			return "subtitle"
		}
	}
	return ""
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
