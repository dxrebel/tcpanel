package scan

import (
	"bufio"
	"context"
	"io"
	"sort"
	"time"
)

// RunReader scans a transponder (or any MPTS) by reading its TS directly,
// without ffprobe. ffprobe on a never-ending live UDP stream can hang and get
// killed ("signal: killed"); reading the TS ourselves for a fixed time always
// terminates. It returns every program with name, video/audio, bitrate,
// scrambled flag and PMT detail.
func RunReader(ctx context.Context, rawURL, nicIP string, seconds int) (*Result, error) {
	if seconds <= 0 {
		seconds = 6
	}
	ctx2, cancel := context.WithTimeout(ctx, time.Duration(seconds+6)*time.Second)
	defer cancel()
	r, closeFn, err := openTS(ctx2, rawURL, nicIP)
	if err != nil {
		return nil, err
	}
	defer closeFn()

	br := bufio.NewReaderSize(r, 1<<16)
	in := Info{Services: map[int]Service{}, Scrambled: map[int]bool{}, CA: map[int]bool{}, PMT: map[int]*ProgInfo{}}
	secs := map[int][]byte{}
	patPMT := map[int]int{} // pmt pid -> program
	esProg := map[int]int{} // es pid -> program
	bytesByPID := map[int]int64{}
	total, scr := map[int]int{}, map[int]int{}
	pkt := make([]byte, 188)
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)
	for time.Now().Before(deadline) {
		if ctx2.Err() != nil {
			break
		}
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
		if afc&1 != 0 {
			bytesByPID[pid] += 184
			total[pid]++
			if pkt[3]&0xC0 != 0 {
				scr[pid]++
			}
		}
		_, isPMT := patPMT[pid]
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
		case pid == 0 && s[0] == 0x00 && slen >= 9:
			for i := 8; i+4 <= 3+slen-4; i += 4 {
				prog := int(s[i])<<8 | int(s[i+1])
				pp := int(s[i+2]&0x1F)<<8 | int(s[i+3])
				if prog != 0 {
					patPMT[pp] = prog
				}
			}
		case pid == 0x11 && s[0] == 0x42 && slen >= 12:
			sdtSection(s, in.Services)
		case isPMT && s[0] == 0x02 && slen >= 13:
			prog := int(s[3])<<8 | int(s[4])
			pi := &ProgInfo{}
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
				if c2 := descCodec(desc); c2 != "" {
					codec = c2
					if st == 0x06 && c2 == "AC-3" {
						kind = "audio"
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

	// build the program list
	progPIDs := map[int][]int{} // program -> all its PIDs (PMT + ES)
	for pmt, prog := range patPMT {
		progPIDs[prog] = append(progPIDs[prog], pmt)
	}
	for es, prog := range esProg {
		progPIDs[prog] = append(progPIDs[prog], es)
	}
	var progs []int
	for prog := range progPIDs {
		progs = append(progs, prog)
	}
	sort.Ints(progs)

	res := &Result{Seconds: seconds}
	for _, prog := range progs {
		var bytes int64
		for _, pid := range progPIDs[prog] {
			bytes += bytesByPID[pid]
		}
		kbps := int(bytes * 8 / int64(seconds) / 1000)
		p := Program{Number: prog, Kbps: kbps, Live: kbps > 0}
		if sv, ok := in.Services[prog]; ok {
			p.Name, p.Provider = sv.Name, sv.Provider
		}
		if pm := in.PMT[prog]; pm != nil {
			p.PMT = pm
			if len(pm.Video) > 0 {
				p.Video = codecRes(pm.Video[0].Codec)
			}
			p.Audio = audioText(pm.Audio)
			for _, id := range pm.CAIDs {
				p.CAS = append(p.CAS, hex4(id))
			}
		}
		p.Scrambled, p.Encrypted = in.Scrambled[prog], in.CA[prog]
		res.Programs = append(res.Programs, p)
	}
	return res, nil
}

func codecRes(c string) string {
	if c == "" {
		return "-"
	}
	return c
}

func audioText(a []ESInfo) string {
	if len(a) == 0 {
		return "-"
	}
	seen := map[string]bool{}
	var langs []string
	for _, e := range a {
		if e.Lang != "" && !seen[e.Lang] {
			seen[e.Lang] = true
			langs = append(langs, e.Lang)
		}
	}
	s := a[0].Codec
	if len(a) > 1 {
		s += " ×" + itoa(len(a))
	}
	if len(langs) > 0 {
		s += " " + join(langs, "/")
	}
	return s
}

func hex4(id int) string {
	const d = "0123456789abcdef"
	return string([]byte{d[(id>>12)&0xf], d[(id>>8)&0xf], d[(id>>4)&0xf], d[id&0xf]})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func join(s []string, sep string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += sep
		}
		out += x
	}
	return out
}
