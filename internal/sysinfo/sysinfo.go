// Package sysinfo samples the server's CPU (total and per thread) and memory
// every 2 seconds and keeps a short history for the dashboard graph.
package sysinfo

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const historyLen = 90 // 90 x 2 s = 3 minutes

type Info struct {
	Model         string      `json:"model"`
	Sockets       int         `json:"sockets"`
	Cores         int         `json:"cores"`   // physical cores
	Threads       int         `json:"threads"` // logical CPUs
	TotalPct      float64     `json:"total_pct"`
	PerThread     []float64   `json:"per_thread"`
	History       []float64   `json:"history"`        // total %, oldest first
	ThreadHistory [][]float64 `json:"thread_history"` // per thread, oldest first
	MemUsedMB     int         `json:"mem_used_mb"`
	MemTotMB      int         `json:"mem_total_mb"`
	Load          [3]string   `json:"load"`
}

type Sampler struct {
	mu      sync.Mutex
	info    Info
	prev    map[string][2]uint64 // cpu name -> (idle, total)
	history []float64
	thHist  [][]float64
}

func New() *Sampler {
	s := &Sampler{prev: map[string][2]uint64{}}
	s.info.Model, s.info.Sockets, s.info.Cores, s.info.Threads = cpuInfo()
	go func() {
		for {
			s.tick()
			time.Sleep(2 * time.Second)
		}
	}()
	return s
}

func (s *Sampler) Get() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.info
	i.PerThread = append([]float64(nil), s.info.PerThread...)
	i.History = append([]float64(nil), s.history...)
	i.ThreadHistory = make([][]float64, len(s.thHist))
	for k, h := range s.thHist {
		i.ThreadHistory[k] = append([]float64(nil), h...)
	}
	return i
}

func cpuInfo() (model string, sockets, cores, threads int) {
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return
	}
	defer f.Close()
	phys := map[string]bool{}
	coreIDs := map[string]bool{}
	cur := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "processor":
			threads++
		case "model name":
			if model == "" {
				model = v
			}
		case "physical id":
			cur = v
			phys[v] = true
		case "core id":
			coreIDs[cur+"/"+v] = true
		}
	}
	sockets, cores = len(phys), len(coreIDs)
	if sockets == 0 {
		sockets = 1
	}
	if cores == 0 {
		cores = threads
	}
	return
}

func (s *Sampler) tick() {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return
	}
	defer f.Close()
	var total float64
	var per []float64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "cpu") {
			break
		}
		fs := strings.Fields(line)
		var sum, idle uint64
		for i, x := range fs[1:] {
			n, _ := strconv.ParseUint(x, 10, 64)
			if i == 8 || i == 9 { // guest time is already inside user/nice
				continue
			}
			sum += n
			if i == 3 || i == 4 { // idle + iowait
				idle += n
			}
		}
		pct := 0.0
		if p, ok := s.prev[fs[0]]; ok && sum > p[1] {
			pct = 100 * (1 - float64(idle-p[0])/float64(sum-p[1]))
		}
		s.prev[fs[0]] = [2]uint64{idle, sum}
		if fs[0] == "cpu" {
			total = pct
		} else {
			per = append(per, pct)
		}
	}
	var memTot, memAvail int
	if b, err := os.ReadFile("/proc/meminfo"); err == nil {
		for _, l := range strings.Split(string(b), "\n") {
			fs := strings.Fields(l)
			if len(fs) < 2 {
				continue
			}
			n, _ := strconv.Atoi(fs[1])
			switch fs[0] {
			case "MemTotal:":
				memTot = n / 1024
			case "MemAvailable:":
				memAvail = n / 1024
			}
		}
	}
	var load [3]string
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fs := strings.Fields(string(b))
		if len(fs) >= 3 {
			copy(load[:], fs[:3])
		}
	}
	s.mu.Lock()
	s.info.TotalPct, s.info.PerThread = total, per
	s.info.MemTotMB, s.info.MemUsedMB, s.info.Load = memTot, memTot-memAvail, load
	s.history = append(s.history, total)
	if len(s.history) > historyLen {
		s.history = s.history[len(s.history)-historyLen:]
	}
	for len(s.thHist) < len(per) {
		s.thHist = append(s.thHist, nil)
	}
	for k, v := range per {
		h := append(s.thHist[k], float64(int(v*10))/10) // one decimal keeps the JSON small
		if len(h) > historyLen {
			h = h[len(h)-historyLen:]
		}
		s.thHist[k] = h
	}
	s.mu.Unlock()
}
