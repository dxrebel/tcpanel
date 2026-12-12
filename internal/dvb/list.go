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
// tbsModel maps a TBS card's PCI subsystem/device id to its model name.
func tbsModel(sub, dev string) string {
	// TBS subsystem ids look like 6904, 6909, 6903, 6908, 6522...
	if len(sub) == 4 && (sub[0] == '6' || sub[0] == '5') {
		return "TBS " + sub
	}
	return ""
}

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
		// model from the PCI subsystem id (works without opening the tuner).
		// If we cannot name it, show the raw vendor:device so it can be mapped.
		rd := func(f string) string {
			b, _ := os.ReadFile(filepath.Join(base, f))
			return strings.TrimPrefix(strings.TrimSpace(string(b)), "0x")
		}
		sdev, sven, dvid := rd("subsystem_device"), rd("subsystem_vendor"), rd("device")
		if name := tbsModel(sdev, dvid); name != "" {
			dev.Name = name
		} else if sven != "" || sdev != "" {
			dev.Name = "DVB tuner [" + sven + ":" + sdev + "]"
		}
		out = append(out, dev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Adapter < out[j].Adapter })
	return out
}
