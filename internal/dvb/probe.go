package dvb

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Probe is the live state of one tuner, read WITHOUT tuning it.
type Probe struct {
	Adapter int    `json:"adapter"`
	Name    string `json:"name"` // real model, e.g. "TurboSight TBS 6909 DVB-S/S2"
	Free    bool   `json:"free"` // open read-only worked and nothing is locked on it
	Busy    bool   `json:"busy"` // another program (Astra) is tuned to it, or holds it
	Signal  bool   `json:"has_signal"`
	Stats   Stats  `json:"stats"`
	StatsOK bool   `json:"stats_ok"`
}

// probeOne reads one adapter READ-ONLY only. A read-only open works while
// Astra tunes the card, and never takes the tuner for writing, so it cannot
// disturb Astra and avoids the write-open/close path that hangs this driver.
// If the tuner is locked, another program is using it (Busy); if it opens but
// is not locked, it is Free; EBUSY means a program holds it exclusively.
func probeOne(n int) Probe {
	p := Probe{Adapter: n}
	fe := "/dev/dvb/adapter" + strconv.Itoa(n) + "/frontend0"
	f, err := os.OpenFile(fe, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.EBUSY) {
			p.Busy = true
		}
		return p
	}
	defer f.Close()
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
		if status&hasLock != 0 {
			p.Busy = true // locked to a transponder: a program (Astra) is using it
		} else {
			p.Free = true
		}
	} else {
		p.Free = true
	}
	return p
}

// RunProbe is the "dvb-probe" subcommand: probe every adapter CONCURRENTLY
// (so one slow tuner does not hold up the rest), print whatever answered
// within the deadline as JSON, and exit. It runs as a short-lived child so a
// driver that hangs cannot stop the panel.
func RunProbe(args []string) error {
	dirs, _ := filepath.Glob("/dev/dvb/adapter*")
	var nums []int
	for _, d := range dirs {
		if m := reAdapter.FindStringSubmatch(d); m != nil {
			n, _ := strconv.Atoi(m[1])
			nums = append(nums, n)
		}
	}
	ch := make(chan Probe, len(nums))
	var wg sync.WaitGroup
	for _, n := range nums {
		wg.Add(1)
		go func(n int) { defer wg.Done(); ch <- probeOne(n) }(n)
	}
	go func() { wg.Wait(); close(ch) }()
	out := map[int]Probe{}
	deadline := time.After(4 * time.Second)
	for {
		select {
		case p, ok := <-ch:
			if !ok {
				return emit(out)
			}
			out[p.Adapter] = p
		case <-deadline:
			return emit(out) // print what answered; hung opens are left out
		}
	}
}

func emit(out map[int]Probe) error {
	list := make([]Probe, 0, len(out))
	for _, p := range out {
		list = append(list, p)
	}
	return json.NewEncoder(os.Stdout).Encode(list)
}

// ProbeAll runs the probe in a child process with a time limit. It returns
// ok=true even on a partial result, so a few hung tuners do not blank the UI.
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
