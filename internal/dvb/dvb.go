// Package dvb tunes DVB-S/S2 tuner cards (Linux DVB API v5) and reads the
// whole transponder (all PIDs) from the DVR device, like Astra does.
//
// Read-only opens are allowed while another program (Astra) owns a tuner, so
// the panel can show the signal of every adapter, but it only tunes adapters
// nobody else is using.
package dvb

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// ---- ioctl numbers (linux/dvb/frontend.h, dmx.h) ----

func ioc(dir, nr, size uintptr) uintptr { return dir<<30 | size<<16 | 'o'<<8 | nr }

const (
	iocNone  = 0
	iocWrite = 1
	iocRead  = 2
)

var (
	feGetInfo        = ioc(iocRead, 61, 168)
	feDiseqcSendCmd  = ioc(iocWrite, 63, 7)
	feSetTone        = ioc(iocNone, 66, 0)
	feSetVoltage     = ioc(iocNone, 67, 0)
	feReadStatus     = ioc(iocRead, 69, 4)
	feReadBER        = ioc(iocRead, 70, 4)
	feReadSignal     = ioc(iocRead, 71, 2)
	feReadSNR        = ioc(iocRead, 72, 2)
	feReadUNC        = ioc(iocRead, 73, 4)
	feSetProperty    = ioc(iocWrite, 82, 16)
	dmxStop          = ioc(iocNone, 42, 0)
	dmxSetPESFilter  = ioc(iocWrite, 44, 20)
	dmxSetBufferSize = ioc(iocNone, 45, 0)
)

const (
	dtvTune           = 1
	dtvClear          = 2
	dtvFrequency      = 3
	dtvModulation     = 4
	dtvInversion      = 6
	dtvSymbolRate     = 8
	dtvInnerFEC       = 9
	dtvPilot          = 12
	dtvRolloff        = 13
	dtvDeliverySystem = 17
	dtvStreamID       = 42

	sysDVBS  = 5
	sysDVBS2 = 6

	modQPSK   = 0
	mod8PSK   = 9
	mod16APSK = 10
	mod32APSK = 11

	fecAuto       = 9
	inversionAuto = 2
	pilotAuto     = 2
	rolloffAuto   = 3

	toneOn    = 0
	toneOff   = 1
	volt13    = 0
	volt18    = 1
	voltOff   = 2
	hasLock   = 0x10
	hasSignal = 0x01
	hasSync   = 0x08
)

// dtvProperty is struct dtv_property (packed, 76 bytes on amd64).
type dtvProperty struct {
	Cmd      uint32
	Reserved [3]uint32
	Data     uint32
	_        [52]byte
	Result   int32
}

type dtvProperties struct {
	Num   uint32
	_     uint32
	Props uintptr
}

func ioctl(fd int, req, arg uintptr) error {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, arg)
	if e != 0 {
		return e
	}
	return nil
}

// ---- devices ----

// Device is one /dev/dvb/adapterN/frontend0.
type Device struct {
	Adapter int    `json:"adapter"`
	Name    string `json:"name"`
	Busy    bool   `json:"busy"`    // opened for tuning by another program (Astra...)
	BusyBy  string `json:"busy_by"` // process name if we can see it
	MinMHz  int    `json:"min_mhz"` // IF range
	MaxMHz  int    `json:"max_mhz"`
	Present bool   `json:"present"`
	Slow    bool   `json:"slow"` // the driver did not answer the last probe in time
}

var reAdapter = regexp.MustCompile(`adapter(\d+)$`)

// Devices lists the tuner cards. ownedBy: adapters this panel has open.
func Devices(ownedBy map[int]bool) []Device {
	dirs, _ := filepath.Glob("/dev/dvb/adapter*")
	var out []Device
	for _, d := range dirs {
		m := reAdapter.FindStringSubmatch(d)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		dev := Device{Adapter: n, Present: true}
		fe := filepath.Join(d, "frontend0")
		if f, err := os.OpenFile(fe, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
			var info [168]byte
			if ioctl(int(f.Fd()), feGetInfo, uintptr(unsafe.Pointer(&info[0]))) == nil {
				i := 0
				for i < 128 && info[i] != 0 {
					i++
				}
				dev.Name = string(info[:i])
				le := func(o int) uint32 {
					return uint32(info[o]) | uint32(info[o+1])<<8 | uint32(info[o+2])<<16 | uint32(info[o+3])<<24
				}
				dev.MinMHz, dev.MaxMHz = int(le(132)/1000), int(le(136)/1000)
			}
			f.Close()
		}
		if !ownedBy[n] {
			if f, err := os.OpenFile(fe, os.O_RDWR|syscall.O_NONBLOCK, 0); err != nil {
				if errors.Is(err, syscall.EBUSY) {
					dev.Busy = true
					dev.BusyBy = holder(fe)
				}
			} else {
				f.Close()
			}
		}
		out = append(out, dev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter < out[j].Adapter })
	return out
}

// holder finds which process has the device open (needs permission to read
// /proc/<pid>/fd; root-owned processes stay unknown).
func holder(path string) string {
	procs, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, p := range procs {
		if t, err := os.Readlink(p); err == nil && t == path {
			pid := filepath.Base(filepath.Dir(filepath.Dir(p)))
			if b, err := os.ReadFile("/proc/" + pid + "/comm"); err == nil {
				return string(b[:len(b)-1])
			}
		}
	}
	return ""
}

// ---- tuning ----

// Tune is what to lock to. Frequencies in MHz, symbol rate in kBaud.
type Tune struct {
	Adapter    int    `json:"adapter"`
	System     string `json:"system"`      // dvbs | dvbs2
	FreqMHz    int    `json:"freq_mhz"`    // satellite frequency, e.g. 11760
	Pol        string `json:"pol"`         // H V L R
	SymbolRate int    `json:"symbol_rate"` // kBaud, e.g. 34270
	Modulation string `json:"modulation"`  // auto qpsk 8psk 16apsk 32apsk
	LNB        string `json:"lnb"`         // universal | c | single
	LOF1       int    `json:"lof1"`        // MHz (single / universal low)
	LOF2       int    `json:"lof2"`        // MHz (universal high)
	SLOF       int    `json:"slof"`        // MHz (universal switch)
	Diseqc     int    `json:"diseqc"`      // 0 = none, 1..4 committed port
	StreamID   int    `json:"stream_id"`   // multistream (-1 / 0 = off)
}

func (t Tune) Check() error {
	switch t.System {
	case "dvbs", "dvbs2":
	default:
		return errors.New("system must be DVB-S or DVB-S2")
	}
	switch t.Pol {
	case "H", "V", "L", "R":
	default:
		return errors.New("polarisation must be H, V, L or R")
	}
	if t.FreqMHz < 2000 || t.FreqMHz > 13000 {
		return errors.New("frequency must be the satellite frequency in MHz, e.g. 11760")
	}
	if t.SymbolRate < 1000 || t.SymbolRate > 45000 {
		return errors.New("symbol rate must be in kBaud, 1000 to 45000 (e.g. 34270)")
	}
	if t.Diseqc < 0 || t.Diseqc > 4 {
		return errors.New("DiSEqC port must be 0 to 4")
	}
	if t.Adapter < 0 || t.Adapter > 255 {
		return errors.New("bad adapter number")
	}
	_, _, err := t.IF()
	return err
}

// IF returns the intermediate frequency (kHz) and whether the 22 kHz tone
// (high band) is on.
func (t Tune) IF() (int, bool, error) {
	lof1, lof2, slof := t.LOF1, t.LOF2, t.SLOF
	var ifMHz int
	hi := false
	switch t.LNB {
	case "", "universal":
		if lof1 == 0 {
			lof1 = 9750
		}
		if lof2 == 0 {
			lof2 = 10600
		}
		if slof == 0 {
			slof = 11700
		}
		if t.FreqMHz >= slof {
			ifMHz, hi = t.FreqMHz-lof2, true
		} else {
			ifMHz = t.FreqMHz - lof1
		}
	case "c":
		if lof1 == 0 {
			lof1 = 5150
		}
		ifMHz = lof1 - t.FreqMHz
	case "single":
		if lof1 == 0 {
			return 0, false, errors.New("single LNB needs its LOF in MHz")
		}
		ifMHz = t.FreqMHz - lof1
		if ifMHz < 0 {
			ifMHz = -ifMHz
		}
	default:
		return 0, false, errors.New("LNB must be universal, c or single")
	}
	if ifMHz < 950 || ifMHz > 2150 {
		return 0, false, fmt.Errorf("frequency %d MHz with this LNB gives %d MHz, outside the tuner range 950-2150 MHz: check the frequency and LNB", t.FreqMHz, ifMHz)
	}
	return ifMHz * 1000, hi, nil
}

// Stats is the signal of a frontend.
type Stats struct {
	Lock    bool   `json:"lock"`
	Signal  int    `json:"signal"`  // percent
	Quality int    `json:"quality"` // percent (from SNR)
	BER     uint32 `json:"ber"`
	UNC     uint32 `json:"unc"`
	Status  uint32 `json:"status"`
}

func readStats(fd int) Stats {
	var st Stats
	var status uint32
	_ = ioctl(fd, feReadStatus, uintptr(unsafe.Pointer(&status)))
	st.Status = status
	st.Lock = status&hasLock != 0
	var sig, snr uint16
	if ioctl(fd, feReadSignal, uintptr(unsafe.Pointer(&sig))) == nil {
		st.Signal = int(sig) * 100 / 65535
	}
	if ioctl(fd, feReadSNR, uintptr(unsafe.Pointer(&snr))) == nil {
		st.Quality = int(snr) * 100 / 65535
	}
	_ = ioctl(fd, feReadBER, uintptr(unsafe.Pointer(&st.BER)))
	_ = ioctl(fd, feReadUNC, uintptr(unsafe.Pointer(&st.UNC)))
	return st
}

// Peek reads the signal of an adapter without tuning it (works while Astra
// uses it).
func Peek(adapter int) (Stats, error) {
	f, err := os.OpenFile(fmt.Sprintf("/dev/dvb/adapter%d/frontend0", adapter), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return Stats{}, err
	}
	defer f.Close()
	return readStats(int(f.Fd())), nil
}

// Tuner is an open, tuned adapter that streams the whole transponder.
type Tuner struct {
	t   Tune
	fe  *os.File
	dmx *os.File
	dvr *os.File
}

// Open tunes the adapter and waits up to wait for a lock.
func Open(t Tune, wait time.Duration) (*Tuner, Stats, error) {
	if err := t.Check(); err != nil {
		return nil, Stats{}, err
	}
	ifkHz, hi, _ := t.IF()
	base := fmt.Sprintf("/dev/dvb/adapter%d/", t.Adapter)
	fe, err := os.OpenFile(base+"frontend0", os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.EBUSY) {
			return nil, Stats{}, fmt.Errorf("adapter %d is used by another program (Astra?); the panel will not take it", t.Adapter)
		}
		return nil, Stats{}, fmt.Errorf("adapter %d: %v", t.Adapter, err)
	}
	fd := int(fe.Fd())
	fail := func(err error) (*Tuner, Stats, error) { fe.Close(); return nil, Stats{}, err }

	volt := uintptr(volt13)
	if t.Pol == "H" || t.Pol == "L" {
		volt = volt18
	}
	_ = ioctl(fd, feSetTone, toneOff)
	if err := ioctl(fd, feSetVoltage, volt); err != nil {
		return fail(fmt.Errorf("set LNB voltage: %v", err))
	}
	time.Sleep(20 * time.Millisecond)
	if t.Diseqc > 0 { // DiSEqC 1.0 committed switch
		b := byte(0xF0) | byte((t.Diseqc-1)*4)
		if volt == volt18 {
			b |= 2
		}
		if hi {
			b |= 1
		}
		cmd := [7]byte{0xE0, 0x10, 0x38, b, 0, 0, 4}
		if err := ioctl(fd, feDiseqcSendCmd, uintptr(unsafe.Pointer(&cmd[0]))); err != nil {
			return fail(fmt.Errorf("DiSEqC: %v", err))
		}
		time.Sleep(20 * time.Millisecond)
	}
	tone := uintptr(toneOff)
	if hi {
		tone = toneOn
	}
	_ = ioctl(fd, feSetTone, tone)

	sys := uint32(sysDVBS2)
	if t.System == "dvbs" {
		sys = sysDVBS
	}
	mod := uint32(modQPSK)
	switch t.Modulation {
	case "8psk":
		mod = mod8PSK
	case "16apsk":
		mod = mod16APSK
	case "32apsk":
		mod = mod32APSK
	case "", "auto", "qpsk":
		if t.System == "dvbs2" && t.Modulation != "qpsk" {
			mod = mod8PSK // auto: most DVB-S2 HD transponders are 8PSK; drivers lock QPSK too
		}
	}
	props := []dtvProperty{
		{Cmd: dtvClear},
		{Cmd: dtvDeliverySystem, Data: sys},
		{Cmd: dtvFrequency, Data: uint32(ifkHz)},
		{Cmd: dtvModulation, Data: mod},
		{Cmd: dtvSymbolRate, Data: uint32(t.SymbolRate * 1000)},
		{Cmd: dtvInnerFEC, Data: fecAuto},
		{Cmd: dtvInversion, Data: inversionAuto},
	}
	if sys == sysDVBS2 {
		props = append(props, dtvProperty{Cmd: dtvPilot, Data: pilotAuto}, dtvProperty{Cmd: dtvRolloff, Data: rolloffAuto})
		if t.StreamID > 0 {
			props = append(props, dtvProperty{Cmd: dtvStreamID, Data: uint32(t.StreamID)})
		}
	}
	props = append(props, dtvProperty{Cmd: dtvTune})
	p := dtvProperties{Num: uint32(len(props)), Props: uintptr(unsafe.Pointer(&props[0]))}
	if err := ioctl(fd, feSetProperty, uintptr(unsafe.Pointer(&p))); err != nil {
		return fail(fmt.Errorf("tune: %v", err))
	}
	deadline := time.Now().Add(wait)
	var st Stats
	for {
		st = readStats(fd)
		if st.Lock || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !st.Lock {
		return fail(fmt.Errorf("no lock on %d %s %d (signal %d%%): check dish, LNB, DiSEqC port and the transponder values", t.FreqMHz, t.Pol, t.SymbolRate, st.Signal))
	}
	dmx, err := os.OpenFile(base+"demux0", os.O_RDWR, 0)
	if err != nil {
		return fail(fmt.Errorf("demux: %v", err))
	}
	_ = ioctl(int(dmx.Fd()), dmxSetBufferSize, 4<<20)
	// pid 0x2000 = every PID of the transponder, sent to dvr0
	var flt [20]byte
	flt[0], flt[1] = 0x00, 0x20 // pid 0x2000 little endian
	putU32 := func(o int, v uint32) {
		flt[o], flt[o+1], flt[o+2], flt[o+3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
	}
	putU32(4, 0)   // DMX_IN_FRONTEND
	putU32(8, 2)   // DMX_OUT_TS_TAP
	putU32(12, 20) // DMX_PES_OTHER
	putU32(16, 4)  // DMX_IMMEDIATE_START
	if err := ioctl(int(dmx.Fd()), dmxSetPESFilter, uintptr(unsafe.Pointer(&flt[0]))); err != nil {
		dmx.Close()
		return fail(fmt.Errorf("demux filter: %v", err))
	}
	dvr, err := os.OpenFile(base+"dvr0", os.O_RDONLY, 0)
	if err != nil {
		dmx.Close()
		return fail(fmt.Errorf("dvr: %v", err))
	}
	return &Tuner{t: t, fe: fe, dmx: dmx, dvr: dvr}, st, nil
}

// Read gives TS packets of the whole transponder.
func (tu *Tuner) Read(b []byte) (int, error) {
	n, err := tu.dvr.Read(b)
	if err != nil && errors.Is(err, syscall.EOVERFLOW) { // buffer overrun: keep going
		return 0, nil
	}
	return n, err
}

// Stats reads the current signal.
func (tu *Tuner) Stats() Stats { return readStats(int(tu.fe.Fd())) }

func (tu *Tuner) Close() error {
	_ = ioctl(int(tu.dmx.Fd()), dmxStop, 0)
	tu.dvr.Close()
	tu.dmx.Close()
	_ = ioctl(int(tu.fe.Fd()), feSetVoltage, voltOff)
	return tu.fe.Close()
}

var _ io.ReadCloser = (*Tuner)(nil)
