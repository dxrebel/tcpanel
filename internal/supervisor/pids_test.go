package supervisor

import (
	"os"
	"os/exec"
	"testing"

	"tcpanel/internal/model"
)

// Program 5001 carries TWO videos + TWO audios (a simulcast MPTS program, like
// the real transponder). resolvePIDs must pick exactly ONE video PID and list
// the audio PIDs, so the builder maps one video instead of the whole program
// (which made ffmpeg process both videos and run at 2x).
func TestResolvePIDsOneVideo(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	f := t.TempDir() + "/mpts.ts"
	cmd := exec.Command(ff, "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=25",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000",
		"-t", "3",
		"-map", "0:v", "-map", "1:v", "-map", "2:a", "-map", "3:a",
		"-c:v", "mpeg2video", "-c:a", "mp2",
		"-program", "program_num=5001:st=0:st=1:st=2:st=3",
		"-f", "mpegts", f)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	if _, err := os.Stat(f); err != nil {
		t.Fatal(err)
	}

	c := &channel{stream: model.Stream{
		ID: 1, Program: 5001, Mode: model.ModeCopy, Sources: []string{f},
	}}
	st := c.getStream()
	var m Manager
	m.resolvePIDs(c, &st, 0)

	if st.VideoPID == 0 {
		t.Fatalf("no video PID resolved; log=%v", c.logTail)
	}
	if len(st.AudioPIDs) != 2 {
		t.Fatalf("audio PIDs = %v, want 2", st.AudioPIDs)
	}
	// second call must hit the cache and give the same result
	st2 := c.getStream()
	m.resolvePIDs(c, &st2, 0)
	if st2.VideoPID != st.VideoPID {
		t.Fatalf("cache mismatch: %x vs %x", st2.VideoPID, st.VideoPID)
	}
}
