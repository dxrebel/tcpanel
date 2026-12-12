package dvb

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// List finds the tuner cards without opening them. Opening a tuner (even
// only to read its name or signal) can hang inside some TBS drivers while
// another tuner of the same card is busy, and a process stuck in the driver
// cannot even be killed. So the panel only looks at /dev and /sys here.
func List() []Device {
	dirs, _ := filepath.Glob("/dev/dvb/adapter*")
	var out []Device
	for _, d := range dirs {
		m := reAdapter.FindStringSubmatch(d)
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[1])
		if _, err := os.Stat(filepath.Join(d, "frontend0")); err != nil {
			continue
		}
		dev := Device{Adapter: n, Present: true, Name: "DVB tuner"}
		if link, err := os.Readlink(filepath.Join("/sys/class/dvb", "dvb"+m[1]+".frontend0", "device")); err == nil {
			pci := filepath.Base(link)
			dev.Card = strings.TrimPrefix(pci, "0000:")
			base := filepath.Join("/sys/class/dvb", "dvb"+m[1]+".frontend0", "device")
			if v, _ := os.ReadFile(filepath.Join(base, "vendor")); strings.TrimSpace(string(v)) == "0x6253" {
				dev.Name = "TBS tuner"
			}
			if sd, err := os.ReadFile(filepath.Join(base, "subsystem_device")); err == nil {
				if id, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(string(sd), "0x")), 16, 32); err == nil && dev.Name == "TBS tuner" {
					dev.Name = "TBS " + strconv.FormatInt(id, 16)
				}
			}
		}
		out = append(out, dev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter < out[j].Adapter })
	return out
}
