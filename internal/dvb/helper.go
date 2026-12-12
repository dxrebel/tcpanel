package dvb

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The panel never talks to a tuner itself: a small child process
// ("tcpanel-agent dvb-tune") does it. If the driver hangs, only that child
// hangs; the panel and the other channels keep running.

// Status is one line the helper prints on stderr.
type Status struct {
	Lock  bool      `json:"lock"`
	Stats Stats     `json:"stats"`
	Kbps  int64     `json:"kbps"`
	Error string    `json:"error,omitempty"`
	Done  bool      `json:"done,omitempty"` // test finished
	At    time.Time `json:"at"`
}

// RunHelper is the dvb-tune subcommand: args = mode (stream|test), tune JSON.
func RunHelper(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: dvb-tune stream|test '<tune json>'")
	}
	var t Tune
	if err := json.Unmarshal([]byte(args[1]), &t); err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stderr)
	emit := func(s Status) { s.At = time.Now(); _ = enc.Encode(s) }
	tu, st, err := Open(t, 8*time.Second)
	if err != nil {
		emit(Status{Lock: false, Stats: st, Error: err.Error(), Done: true})
		return err
	}
	defer tu.Close()
	var bytes atomic.Int64
	if args[0] == "test" {
		go func() {
			buf := make([]byte, 188*1024)
			for {
				n, err := tu.Read(buf)
				if err != nil {
					return
				}
				bytes.Add(int64(n))
			}
		}()
		time.Sleep(2 * time.Second)
		emit(Status{Lock: true, Stats: tu.Stats(), Kbps: bytes.Load() * 8 / 2 / 1000, Done: true})
		return nil
	}
	emit(Status{Lock: true, Stats: st})
	go func() {
		last := int64(0)
		for range time.Tick(2 * time.Second) {
			b := bytes.Load()
			s := tu.Stats()
			emit(Status{Lock: s.Lock, Stats: s, Kbps: (b - last) * 8 / 2 / 1000})
			last = b
		}
	}()
	buf := make([]byte, 188*512)
	w := bufio.NewWriterSize(os.Stdout, 188*512)
	for {
		n, err := tu.Read(buf)
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		bytes.Add(int64(n))
		if _, err := w.Write(buf[:n]); err != nil {
			return nil // panel closed the pipe
		}
		if w.Buffered() >= 188*7*8 {
			if err := w.Flush(); err != nil {
				return nil
			}
		}
	}
}

func helperCmd(ctx context.Context, mode string, t Tune) (*exec.Cmd, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	js, _ := json.Marshal(t)
	cmd := exec.CommandContext(ctx, self, "dvb-tune", mode, string(js))
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL, Setpgid: true}
	return cmd, nil
}

// Stream starts a helper for t. onStatus gets its signal reports. Reading
// returns the transponder; Close kills the helper without waiting for it.
func Stream(t Tune, onStatus func(Status)) (io.ReadCloser, error) {
	cmd, err := helperCmd(context.Background(), "stream", t)
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	errp, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &proc{cmd: cmd, out: out}
	go func() {
		sc := bufio.NewScanner(errp)
		for sc.Scan() {
			var s Status
			if json.Unmarshal(sc.Bytes(), &s) == nil {
				if s.Error != "" {
					p.setErr(s.Error)
				}
				if onStatus != nil {
					onStatus(s)
				}
			}
		}
	}()
	go func() { _ = cmd.Wait() }() // reaped whenever it ends (never blocks the panel)
	return p, nil
}

type proc struct {
	cmd  *exec.Cmd
	out  io.ReadCloser
	mu   sync.Mutex
	err  string
	once sync.Once
}

func (p *proc) setErr(e string) { p.mu.Lock(); p.err = e; p.mu.Unlock() }

func (p *proc) Read(b []byte) (int, error) {
	n, err := p.out.Read(b)
	if err != nil {
		time.Sleep(100 * time.Millisecond) // let the last status line arrive
		p.mu.Lock()
		e := p.err
		p.mu.Unlock()
		if e != "" {
			return n, errors.New(e)
		}
		return n, fmt.Errorf("tuner stopped (%v)", err)
	}
	return n, nil
}

func (p *proc) Close() error {
	p.once.Do(func() {
		if p.cmd.Process != nil {
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		}
		go p.out.Close()
	})
	return nil
}

// Test tunes in a helper and reports lock, signal and bitrate. A helper that
// does not answer within limit is abandoned (the tuner driver hangs).
func Test(t Tune, limit time.Duration) Status {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd, err := helperCmd(ctx, "test", t)
	if err != nil {
		return Status{Error: err.Error()}
	}
	errp, err := cmd.StderrPipe()
	if err != nil {
		return Status{Error: err.Error()}
	}
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return Status{Error: err.Error()}
	}
	res := make(chan Status, 1)
	go func() {
		sc := bufio.NewScanner(errp)
		var last Status
		for sc.Scan() {
			var s Status
			if json.Unmarshal(sc.Bytes(), &s) == nil {
				last = s
				if s.Done {
					break
				}
			}
		}
		res <- last
	}()
	go func() { _ = cmd.Wait() }()
	select {
	case s := <-res:
		if !s.Done && s.Error == "" {
			s.Error = "the tuner test stopped without an answer"
		}
		return s
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		return Status{Error: fmt.Sprintf("the tuner driver did not answer in %d s; this tuner may be in use by Astra or stuck — the panel left it alone", int(limit.Seconds()))}
	}
}
