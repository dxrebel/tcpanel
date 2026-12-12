package scan

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

// Two programs; the video of program 102 is marked scrambled.
func TestParseInfoScrambled(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	f := t.TempDir() + "/m.ts"
	cmd := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=10", "-f", "lavfi", "-i", "testsrc=size=160x120:rate=10",
		"-t", "3", "-map", "0:v", "-map", "1:v", "-c:v", "mpeg2video",
		"-program", "program_num=101:title=ONE:st=0", "-program", "program_num=102:title=TWO:st=1",
		"-metadata:s:0", "service_name=ONE", "-f", "mpegts", f)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	b, _ := os.ReadFile(f)
	// find PIDs: first program's video is 0x100, second 0x101 (ffmpeg default)
	for i := 0; i+188 <= len(b); i += 188 {
		pid := int(b[i+1]&0x1F)<<8 | int(b[i+2])
		if pid == 0x101 {
			b[i+3] |= 0x80
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	in := parseInfo(ctx, bytes.NewReader(b))
	if !in.Scrambled[102] || in.Scrambled[101] {
		t.Fatalf("scrambled = %v", in.Scrambled)
	}
	if len(in.Services) != 2 {
		t.Fatalf("services = %v", in.Services)
	}
}
