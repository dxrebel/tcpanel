package tsfilter_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"tcpanel/internal/scan"
	"tcpanel/internal/tsfilter"
)

// Build a 2-program MPTS, extract program 102, and check the result is a clean
// SPTS: only program 102 survives, with its own video+audio, and FFprobe reads
// it as a single valid program (proves the rewritten PAT + CRC are correct).
func TestExtractOneProgram(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	mpts := dir + "/mpts.ts"
	// program 101: one video + one audio; program 102: one video + one audio
	cmd := exec.Command(ff, "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000",
		"-t", "3",
		"-map", "0:v", "-map", "1:a", "-map", "2:v", "-map", "3:a",
		"-c:v", "mpeg2video", "-c:a", "mp2",
		"-program", "program_num=101:st=0:st=1",
		"-program", "program_num=102:st=2:st=3",
		"-f", "mpegts", mpts)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg mpts: %v %s", err, out)
	}
	raw, err := os.ReadFile(mpts)
	if err != nil {
		t.Fatal(err)
	}

	f := tsfilter.New(102)
	var spts bytes.Buffer
	for off := 0; off+188*7 <= len(raw); off += 188 * 7 { // 7-packet datagrams, like the relay
		spts.Write(f.Filter(raw[off : off+188*7]))
	}
	if !f.Ready() {
		t.Fatalf("filter never saw PAT+PMT")
	}
	if spts.Len() == 0 {
		t.Fatal("no output")
	}

	// our own parser: exactly one program, 102, with a video and an audio
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	in, err := scan.ReadInfo(ctx, writeTemp(t, dir, spts.Bytes()), "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := in.PMT[101]; ok {
		t.Fatalf("program 101 leaked into the SPTS")
	}
	pi := in.PMT[102]
	if pi == nil || len(pi.Video) != 1 || len(pi.Audio) != 1 {
		t.Fatalf("program 102 PMT = %+v", pi)
	}

	// ffprobe must read it as a single valid program (validates PAT CRC)
	if fp, err := exec.LookPath("ffprobe"); err == nil {
		out, err := exec.Command(fp, "-v", "error", "-show_entries", "program=program_id",
			"-of", "csv=p=0", writeTemp(t, dir, spts.Bytes())).CombinedOutput()
		if err != nil {
			t.Fatalf("ffprobe: %v %s", err, out)
		}
		got := bytes.TrimSpace(out)
		if !bytes.Contains(got, []byte("102")) || bytes.Contains(got, []byte("101")) {
			t.Fatalf("ffprobe programs = %q, want only 102", got)
		}
	}
}

func writeTemp(t *testing.T, dir string, b []byte) string {
	t.Helper()
	p := dir + "/spts.ts"
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
