package udprelay

import (
	"context"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"tcpanel/internal/scan"
)

// End-to-end through the relay: feed a 2-program MPTS over real UDP, attach with
// program 102, and confirm the relay hands back a clean SPTS (only program 102).
func TestRelayProgramFilter(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	mpts := dir + "/mpts.ts"
	cmd := exec.Command(ff, "-v", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=880:sample_rate=48000",
		"-t", "4",
		"-map", "0:v", "-map", "1:a", "-map", "2:v", "-map", "3:a",
		"-c:v", "mpeg2video", "-c:a", "mp2",
		"-program", "program_num=101:st=0:st=1",
		"-program", "program_num=102:st=2:st=3",
		"-f", "mpegts", mpts)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	raw, err := os.ReadFile(mpts)
	if err != nil {
		t.Fatal(err)
	}

	free, _ := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	port := free.LocalAddr().(*net.UDPAddr).Port
	free.Close()
	src := "udp://@127.0.0.1:" + strconv.Itoa(port) + "?reuse=1"

	r := New()
	u, err := r.AttachProg(1, src, "", 102, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Detach(1)

	// listen on the relay's local output
	hp := strings.TrimPrefix(strings.SplitN(u, "?", 2)[0], "udp://@")
	la, _ := net.ResolveUDPAddr("udp4", hp)
	out, err := net.ListenUDP("udp4", la)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()

	// feed the MPTS in 7-packet datagrams, looping so PAT/PMT recur
	stop := make(chan struct{})
	go func() {
		tx, _ := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
		defer tx.Close()
		for {
			for off := 0; off+1316 <= len(raw); off += 1316 {
				select {
				case <-stop:
					return
				default:
				}
				tx.Write(raw[off : off+1316])
				time.Sleep(200 * time.Microsecond)
			}
		}
	}()
	defer close(stop)

	// collect the filtered output for a bit
	spts := dir + "/out.ts"
	f, _ := os.Create(spts)
	out.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 2000)
	got := 0
	for time.Now().Before(time.Now().Add(2 * time.Second)) {
		out.SetReadDeadline(time.Now().Add(1500 * time.Millisecond))
		n, _, err := out.ReadFromUDP(buf)
		if err != nil {
			break
		}
		f.Write(buf[:n])
		if got += n; got > 300*1024 {
			break
		}
	}
	f.Close()
	if got == 0 {
		t.Fatal("relay forwarded nothing")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	in, err := scan.ReadInfo(ctx, spts, "", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, bad := in.PMT[101]; bad {
		t.Fatalf("program 101 leaked through the relay filter")
	}
	if pi := in.PMT[102]; pi == nil || len(pi.Video) == 0 {
		t.Fatalf("program 102 missing from relay output: %+v", pi)
	}
}
