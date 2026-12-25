// Package tsfilter extracts one program (by number) from an MPEG-TS multi-
// program stream (MPTS) and emits a clean single-program stream (SPTS): a
// rewritten PAT that lists only the chosen program, that program's PMT, and
// the elementary PIDs the PMT references (PCR, video, audio, data). Every other
// packet is dropped.
//
// This is what Astra does with udp://...#pnr=5002: handing FFmpeg a clean
// single-program stream keeps copy running at 1x with correct A/V, instead of
// feeding it the whole transponder and relying on -map (which left the second
// video in the pipeline and ran at 2x).
package tsfilter

const pktLen = 188

// Filter keeps the state needed to turn an MPTS into the SPTS of one program.
// It is not safe for concurrent use; give each consumer its own Filter.
type Filter struct {
	prog    int
	tsid    int          // transport_stream_id copied from the source PAT
	pmtPID  int          // PMT PID of prog (from PAT); -1 until known
	keep    map[int]bool // elementary PIDs of prog to forward (from PMT)
	patCC   byte         // continuity counter for the PAT we emit
	havePAT bool
	havePMT bool
}

// New makes a Filter for program prog.
func New(prog int) *Filter {
	return &Filter{prog: prog, pmtPID: -1, keep: map[int]bool{}}
}

// Ready reports whether both the PAT and the program's PMT have been seen, so
// the output is a complete SPTS.
func (f *Filter) Ready() bool { return f.havePAT && f.havePMT }

// Filter takes a datagram of whole 188-byte TS packets and returns the packets
// that belong to the chosen program (PAT is rewritten to a single program).
// The returned slice is freshly allocated. A trailing partial packet is ignored.
func (f *Filter) Filter(dg []byte) []byte {
	out := make([]byte, 0, len(dg))
	for off := 0; off+pktLen <= len(dg); off += pktLen {
		pkt := dg[off : off+pktLen]
		if pkt[0] != 0x47 {
			continue // lost sync; skip this packet
		}
		pid := int(pkt[1]&0x1F)<<8 | int(pkt[2])
		switch {
		case pid == 0: // PAT
			if p := f.onPAT(pkt); p != nil {
				out = append(out, p...)
			}
		case f.pmtPID >= 0 && pid == f.pmtPID: // the program's PMT
			f.onPMT(pkt)
			out = append(out, pkt...)
		case f.keep[pid]: // an elementary PID of the program
			out = append(out, pkt...)
		default:
			// other program / other PSI / null packets: drop
		}
	}
	return out
}

// sectionStart returns the section bytes of a PSI packet (after the TS header,
// adaptation field and pointer_field), or nil if this packet does not start a
// section. Only single-packet sections (the normal case for PAT/PMT) are read.
func sectionStart(pkt []byte) []byte {
	if pkt[1]&0x40 == 0 { // not payload_unit_start: a continuation, ignore
		return nil
	}
	p := 4
	if afc := (pkt[3] >> 4) & 3; afc == 2 || afc == 3 { // adaptation field present
		p += 1 + int(pkt[4])
	}
	if p >= pktLen {
		return nil
	}
	ptr := int(pkt[p])
	p += 1 + ptr
	if p >= pktLen {
		return nil
	}
	return pkt[p:]
}

// onPAT learns the program's PMT PID and returns a rewritten single-program PAT
// packet (or nil if this PAT does not carry our program).
func (f *Filter) onPAT(pkt []byte) []byte {
	s := sectionStart(pkt)
	if len(s) < 8 || s[0] != 0x00 {
		return nil
	}
	slen := int(s[1]&0x0F)<<8 | int(s[2])
	if len(s) < 3+slen || slen < 9 {
		return nil
	}
	tsid := int(s[3])<<8 | int(s[4])
	// program loop: program_number(2) + reserved(3b) + PID(13b), until CRC(4)
	pmt := -1
	for i := 8; i+4 <= 3+slen-4; i += 4 {
		pn := int(s[i])<<8 | int(s[i+1])
		pp := int(s[i+2]&0x1F)<<8 | int(s[i+3])
		if pn == f.prog {
			pmt = pp
			break
		}
	}
	if pmt < 0 {
		return nil // our program is not in this transponder's PAT
	}
	f.tsid, f.pmtPID, f.havePAT = tsid, pmt, true
	out := buildPAT(tsid, f.prog, pmt, f.patCC)
	f.patCC = (f.patCC + 1) & 0x0F
	return out
}

// onPMT reads which elementary PIDs (PCR + every ES) make up the program, so
// they are forwarded. The PMT packet itself is forwarded unchanged.
func (f *Filter) onPMT(pkt []byte) {
	s := sectionStart(pkt)
	if len(s) < 13 || s[0] != 0x02 {
		return
	}
	slen := int(s[1]&0x0F)<<8 | int(s[2])
	if len(s) < 3+slen || slen < 13 {
		return
	}
	keep := map[int]bool{}
	if pcr := int(s[8]&0x1F)<<8 | int(s[9]); pcr != 0x1FFF {
		keep[pcr] = true
	}
	pil := int(s[10]&0x0F)<<8 | int(s[11])
	for i := 12 + pil; i+5 <= 3+slen-4; {
		es := int(s[i+1]&0x1F)<<8 | int(s[i+2])
		il := int(s[i+3]&0x0F)<<8 | int(s[i+4])
		keep[es] = true
		i += 5 + il
	}
	if len(keep) > 0 {
		f.keep, f.havePMT = keep, true
	}
}

// buildPAT makes a 188-byte TS packet carrying a PAT with exactly one program.
func buildPAT(tsid, prog, pmtPID int, cc byte) []byte {
	p := make([]byte, pktLen)
	for i := range p {
		p[i] = 0xFF // stuffing
	}
	p[0] = 0x47
	p[1] = 0x40 // payload_unit_start, PID 0 high
	p[2] = 0x00 // PID 0 low
	p[3] = 0x10 | (cc & 0x0F)
	p[4] = 0x00 // pointer_field
	// section, starting at p[5]
	p[5] = 0x00                         // table_id = PAT
	p[6] = 0xB0                          // section_syntax=1, '0', reserved '11', len hi
	p[7] = 0x0D                          // section_length = 13
	p[8] = byte(tsid >> 8)              // transport_stream_id
	p[9] = byte(tsid)
	p[10] = 0xC1 // reserved '11', version 0, current_next=1
	p[11] = 0x00 // section_number
	p[12] = 0x00 // last_section_number
	p[13] = byte(prog >> 8)             // program_number
	p[14] = byte(prog)
	p[15] = 0xE0 | byte(pmtPID>>8&0x1F) // reserved '111', PMT PID hi
	p[16] = byte(pmtPID)               // PMT PID lo
	crc := crc32MPEG(p[5:17])
	p[17] = byte(crc >> 24)
	p[18] = byte(crc >> 16)
	p[19] = byte(crc >> 8)
	p[20] = byte(crc)
	return p
}

// crc32MPEG is the CRC used by MPEG-2 PSI sections (poly 0x04C11DB7, init all
// ones, MSB-first, no final xor).
func crc32MPEG(b []byte) uint32 {
	crc := uint32(0xFFFFFFFF)
	for _, x := range b {
		crc ^= uint32(x) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = (crc << 1) ^ 0x04C11DB7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}
