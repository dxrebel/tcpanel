package supervisor

import (
	"bufio"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------- /proc

type procSample struct {
	t            time.Time
	cpuTicks     uint64
	rchar, wchar uint64
}

const clkTck = 100 // USER_HZ on Linux

func readProc(pid int) (ticks, rss, rchar, wchar uint64, ok bool) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')')
	if i < 0 {
		return
	}
	f := strings.Fields(s[i+2:])
	if len(f) < 22 {
		return
	}
	ut, _ := strconv.ParseUint(f[11], 10, 64)
	st, _ := strconv.ParseUint(f[12], 10, 64)
	rssPages, _ := strconv.ParseUint(f[21], 10, 64)
	ticks, rss = ut+st, rssPages*uint64(os.Getpagesize())
	if io, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/io"); err == nil {
		for _, line := range strings.Split(string(io), "\n") {
			k, v, _ := strings.Cut(line, ": ")
			n, _ := strconv.ParseUint(strings.TrimSpace(v), 10, 64)
			switch k {
			case "rchar":
				rchar = n
			case "wchar":
				wchar = n
			}
		}
	}
	return ticks, rss, rchar, wchar, true
}

// ---------------------------------------------------------------- nvidia-smi pmon

type gpuProc struct {
	GPU int
	SM  int
	Enc int
	Dec int
	FB  int // MB
}

var (
	pmonMu  sync.Mutex
	pmonAt  time.Time
	pmonRes map[int]gpuProc
)

// gpuByPID runs "nvidia-smi pmon -c 1 -s um" (cached 5 s).
func gpuByPID() map[int]gpuProc {
	pmonMu.Lock()
	defer pmonMu.Unlock()
	if time.Since(pmonAt) < 5*time.Second && pmonRes != nil {
		return pmonRes
	}
	pmonAt = time.Now()
	res := map[int]gpuProc{}
	out, err := exec.Command("nvidia-smi", "pmon", "-c", "1", "-s", "um").Output()
	if err == nil {
		var cols []string
		sc := bufio.NewScanner(strings.NewReader(string(out)))
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "# gpu") || strings.HasPrefix(line, "#gpu") {
				cols = strings.Fields(strings.TrimPrefix(line, "#"))
				continue
			}
			if strings.HasPrefix(line, "#") || cols == nil {
				continue
			}
			f := strings.Fields(line)
			val := func(name string) int {
				for i, c := range cols {
					if c == name && i < len(f) {
						n, _ := strconv.Atoi(f[i])
						return n
					}
				}
				return 0
			}
			pid := val("pid")
			if pid <= 0 {
				continue
			}
			p := res[pid]
			p.GPU, p.SM, p.Enc, p.Dec = val("gpu"), p.SM+val("sm"), p.Enc+val("enc"), p.Dec+val("dec")
			p.FB += val("fb")
			res[pid] = p
		}
	}
	pmonRes = res
	return res
}

// ---------------------------------------------------------------- ffmpeg info dump

var (
	reTags  = regexp.MustCompile(` \([^()]*/ 0x[0-9A-Fa-f]+\)`)
	reTb    = regexp.MustCompile(`, [0-9.]+k? tb[rnc]`)
	reSAR   = regexp.MustCompile(` \[SAR [^\]]*\]`)
	reNoise = regexp.MustCompile(`Opening '.*' for (reading|writing)|Skip \('#|^\s*Metadata:|^\s*(variant_bitrate|handler_name|vendor_id|encoder|service_name|service_provider|comment)\s*:|^\s*Side data|cpb: |^\s*Duration:|^\s*Program \d|Press \[q\]`)
)

func cleanStreamLine(l string) string {
	l = strings.TrimSpace(l)
	l = reTags.ReplaceAllString(l, "")
	l = reTb.ReplaceAllString(l, "")
	l = reSAR.ReplaceAllString(l, "")
	l = strings.Replace(l, " (default)", "", 1)
	return l
}

// infoParser follows FFmpeg's start-up dump of inputs and outputs.
type infoParser struct {
	block  string // "", "in", "out"
	in     []string
	out    []string
	inHead string
}

// feed returns true when the line is start-up noise that should not go to the log.
func (p *infoParser) feed(line string) (noise bool) {
	t := strings.TrimSpace(line)
	switch {
	case strings.HasPrefix(t, "Input #"):
		p.block, p.in, p.inHead = "in", nil, t
		return false
	case strings.HasPrefix(t, "Output #"):
		p.block = "out"
		if strings.HasPrefix(t, "Output #0") {
			p.out = nil
		}
		return false
	case strings.HasPrefix(t, "Stream mapping:"):
		p.block = "map"
		return true
	case strings.HasPrefix(t, "Stream #") && p.block == "in":
		p.in = append(p.in, cleanStreamLine(t))
		return false
	case strings.HasPrefix(t, "Stream #") && p.block == "out":
		p.out = append(p.out, cleanStreamLine(t))
		return false
	case p.block == "map" && strings.HasPrefix(t, "Stream #"):
		return true
	}
	return reNoise.MatchString(line)
}
