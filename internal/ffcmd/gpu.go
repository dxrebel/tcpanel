package ffcmd

import (
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"tcpanel/internal/model"
)

// GPUInfo is one row of nvidia-smi.
type GPUInfo struct {
	Index   int    `json:"index"`
	Name    string `json:"name"`
	EncUtil int    `json:"encoder_util"`
	GPUUtil int    `json:"gpu_util"`
	MemUsed int    `json:"mem_used_mb"`
	MemTot  int    `json:"mem_total_mb"`
	Temp    int    `json:"temp_c"`
	Sess    int    `json:"encoder_sessions"`
}

var (
	gpuMu    sync.Mutex
	gpuCache []GPUInfo
	gpuAt    time.Time
)

// QueryGPUs reads the cards with nvidia-smi (cached for 2 s). Empty list when there is none.
func QueryGPUs() []GPUInfo {
	gpuMu.Lock()
	defer gpuMu.Unlock()
	if time.Since(gpuAt) < 2*time.Second {
		return gpuCache
	}
	gpuCache, gpuAt = queryGPUs(), time.Now()
	return gpuCache
}

func queryGPUs() []GPUInfo {
	out, err := exec.Command("nvidia-smi",
		"--query-gpu=index,name,utilization.encoder,utilization.gpu,memory.used,memory.total,temperature.gpu,encoder.stats.sessionCount",
		"--format=csv,noheader,nounits").Output()
	if err != nil {
		return nil
	}
	var res []GPUInfo
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, ",")
		if len(f) < 8 {
			continue
		}
		n := func(i int) int { v, _ := strconv.Atoi(strings.TrimSpace(f[i])); return v }
		res = append(res, GPUInfo{n(0), strings.TrimSpace(f[1]), n(2), n(3), n(4), n(5), n(6), n(7)})
	}
	return res
}

// PickGPU turns the per-channel choice into a device index.
// "cpu" -> -1, "0"/"1" -> that card, "auto" -> card with fewest channels
// assigned (then lowest encoder load). No cards -> -1.
func PickGPU(choice model.GPUChoice, gpus []GPUInfo, assigned map[int]int) int {
	if len(gpus) == 0 || choice == "cpu" {
		return -1
	}
	if choice != "" && choice != "auto" {
		if i, err := strconv.Atoi(string(choice)); err == nil {
			for _, g := range gpus {
				if g.Index == i {
					return i
				}
			}
		}
	}
	best, bestScore := -1, 1<<30
	for _, g := range gpus {
		score := assigned[g.Index]*100 + g.EncUtil
		if score < bestScore {
			best, bestScore = g.Index, score
		}
	}
	return best
}
