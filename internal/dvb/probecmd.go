package dvb

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

// probeChild runs "dvb-probe" with a hard deadline; on timeout the whole
// process group is killed so a hung driver thread is the only thing left.
func probeChild(self string, limit time.Duration) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "dvb-probe")
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Setpgid: true}
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil, false
	}
	if err != nil {
		return out, len(out) > 0
	}
	return out, true
}
