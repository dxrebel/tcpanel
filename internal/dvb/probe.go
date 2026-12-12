package dvb

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// Probe is the live state of one tuner, read without tuning it.
type Probe struct {
	Adapter int    `json:"adapter"`
	Name    string `json:"name"` // real model from the tuner, e.g. "TurboSight TBS 6909 DVB-S/S2"
	Free    bool   `json:"free"` // the panel could tune it (no RW owner)
	Busy    bool   `json:"busy"` // another program (Astra) holds it
	Signal  bool   `json:"has_signal"`
	Stats   Stats  `json:"stats"`
	StatsOK bool   `json:"stats_ok"`
}

// probeOne reads one adapter. A read-only open works even while Astra tunes
// the card, so the signal shows; a read-write open tells free vs busy.
func probeOne(n int) Probe {
	p := Probe{Adapter: n}
	fe := "/dev/dvb/adapter" + strconv.Itoa(n) + "/frontend0"
	locked := false
	if f, err := os.OpenFile(fe, os.O_RDONLY|syscall.O_NONBLOCK, 0); err == nil {
		var info [168]byte
		if ioctl(int(f.Fd()), feGetInfo, uintptr(unsafe.Pointer(&info[0]))) == nil {
			i := 0
			for i < 128 && info[i] != 0 {
				i++
			}
			p.Name = string(info[:i])
		}
		var status uint32
		if ioctl(int(f.Fd()), feReadStatus, uintptr(unsafe.Pointer(&status))) == nil {
			p.Stats = readStats(int(f.Fd()))
			p.StatsOK = true
			p.Signal = status&(hasSignal|hasLock) != 0
			locked = status&hasLock != 0
		}
		f.Close()
	}
	if locked {
		p.Busy = true // it is locked to a transponder: another program is using it; do not open it read-write
		return p
	}
	// no lock: safe to test whether we could tune it
	if f, err := os.OpenFile(fe, os.O_RDWR|syscall.O_NONBLOCK, 0); err != nil {
		p.Busy = errors.Is(err, syscall.EBUSY)
	} else {
		p.Free = true
		f.Close()
	}
	return p
}

// RunProbe is the "dvb-probe" subcommand: probe every adapter, print JSON,
// exit. It runs as a short-lived child so a driver hang cannot stop the panel.
func RunProbe(args []string) error {
	dirs, _ := filepath.Glob("/dev/dvb/adapter*")
	var out []Probe
	for _, d := range dirs {
		m := reAdapter.FindStringSubmatch(d)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		out = append(out, probeOne(n))
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

// ProbeAll runs the probe in a child process with a time limit. If the child
// hangs in the driver it is abandoned and ok=false is returned, so the caller
// can stop probing instead of piling up stuck children.
func ProbeAll(self string, limit time.Duration) (map[int]Probe, bool) {
	out, ok := probeChild(self, limit)
	if !ok {
		return nil, false
	}
	var list []Probe
	if json.Unmarshal(out, &list) != nil {
		return nil, false
	}
	res := map[int]Probe{}
	for _, p := range list {
		res[p.Adapter] = p
	}
	return res, true
}
