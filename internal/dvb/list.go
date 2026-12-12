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
		base := filepath.Join("/sys/class/dvb", "dvb"+m[1]+".frontend0", "device")
		if link, err := os.Readlink(base); err == nil {
			dev.Card = strings.TrimPrefix(filepath.Base(link), "0000:")
		}
		// model from the PCI subsystem id (works without opening the tuner)
		if sd, err := os.ReadFile(filepath.Join(base, "subsystem_device")); err == nil {
			id := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(sd)), "0x"))
			if len(id) == 4 && (id[0] == '6') { // TBS models: 6904, 6909, 6903...
				dev.Name = "TBS " + id
			}
		}
		out = append(out, dev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter < out[j].Adapter })
	return out
}
