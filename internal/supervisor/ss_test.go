package supervisor

import "testing"

func TestParseSS(t *testing.T) {
	out := "ESTAB 0 0 103.76.111.178:51234 1.2.3.4:8000 users:((\"ffmpeg\",pid=2378001,fd=3))\n" +
		"\t cubic wscale:7,7 rto:204 bytes_sent:512 bytes_acked:513 bytes_received:9876543 segs_out:10\n" +
		"ESTAB 0 0 103.76.111.178:51235 1.2.3.5:80 users:((\"ffmpeg\",pid=2378001,fd=9))\n" +
		"\t cubic bytes_received:1000\n" +
		"ESTAB 0 0 127.0.0.1:8899 127.0.0.1:40000 users:((\"tcpanel-agent\",pid=77,fd=12))\n" +
		"\t cubic bytes_received:42\n"
	m := parseSS(out)
	if m[2378001] != 9877543 || m[77] != 42 {
		t.Fatalf("got %v", m)
	}
}
