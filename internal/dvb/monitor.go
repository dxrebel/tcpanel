package dvb

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Monitor probes the tuner cards in the background, so the panel never
// waits on a slow driver: every probe has a time limit and a tuner that
// does not answer is skipped until its last probe returns.
type Monitor struct {
	Owned func() map[int]bool // adapters the panel has open (set by the API)

	mu      sync.Mutex
	info    map[int]Device // name and range, read once per adapter
	state   map[int]Device
	stats   map[int]Stats
	pending map[int]bool
	ready   bool
}

func NewMonitor() *Monitor {
	m := &Monitor{info: map[int]Device{}, state: map[int]Device{}, stats: map[int]Stats{}, pending: map[int]bool{}}
	go m.loop()
	return m
}

// Snapshot returns the last known devices and signal (never blocks).
func (m *Monitor) Snapshot() ([]Device, map[int]Stats, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	devs := make([]Device, 0, len(m.state))
	for _, d := range m.state {
		devs = append(devs, d)
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i].Adapter < devs[j].Adapter })
	st := make(map[int]Stats, len(m.stats))
	for k, v := range m.stats {
		st[k] = v
	}
	return devs, st, m.ready
}

func (m *Monitor) loop() {
	for {
		m.round()
		time.Sleep(3 * time.Second)
	}
}

func (m *Monitor) round() {
	dirs, _ := filepath.Glob("/dev/dvb/adapter*")
	owned := map[int]bool{}
	if m.Owned != nil {
		owned = m.Owned()
	}
	var wg sync.WaitGroup
	seen := map[int]bool{}
	for _, d := range dirs {
		mm := reAdapter.FindStringSubmatch(d)
		if mm == nil {
			continue
		}
		n, _ := strconv.Atoi(mm[1])
		seen[n] = true
		m.mu.Lock()
		if m.pending[n] { // previous probe still stuck in the driver
			if d, ok := m.state[n]; ok {
				d.Slow = true
				m.state[n] = d
			}
			m.mu.Unlock()
			continue
		}
		m.pending[n] = true
		m.mu.Unlock()
		wg.Add(1)
		done := make(chan struct{})
		go func(n int, dir string) {
			defer close(done)
			m.probe(n, dir, owned[n])
			m.mu.Lock()
			delete(m.pending, n)
			m.mu.Unlock()
		}(n, d)
		go func() { // do not let one tuner hold the round
			defer wg.Done()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
			}
		}()
	}
	wg.Wait()
	m.mu.Lock()
	for n := range m.state {
		if !seen[n] {
			delete(m.state, n)
			delete(m.stats, n)
		}
	}
	m.ready = true
	m.mu.Unlock()
}

func (m *Monitor) probe(n int, dir string, owned bool) {
	fe := filepath.Join(dir, "frontend0")
	m.mu.Lock()
	dev, known := m.info[n]
	m.mu.Unlock()
	if !known {
		dev = Device{Adapter: n, Present: true}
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
		m.mu.Lock()
		m.info[n] = dev
		m.mu.Unlock()
	}
	// busy: someone else has it open for tuning (only a write open tells)
	busy := false
	if !owned {
		if f, err := os.OpenFile(fe, os.O_RDWR|syscall.O_NONBLOCK, 0); err != nil {
			busy = errors.Is(err, syscall.EBUSY)
		} else {
			f.Close()
		}
	}
	dev.Busy = busy
	var st Stats
	ok := false
	if busy || owned {
		if s, err := Peek(n); err == nil {
			st, ok = s, true
		}
	}
	m.mu.Lock()
	m.state[n] = dev
	if ok {
		m.stats[n] = st
	} else {
		delete(m.stats, n)
	}
	m.mu.Unlock()
}
