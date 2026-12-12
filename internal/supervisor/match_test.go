package supervisor

import "testing"

func TestGPUDecodeFailMatch(t *testing.T) {
	reason := "ffmpeg stopped (exit status 218): Impossible to convert between the formats supported by the filter 'graph 0 input from stream 0:0' and the filter 'auto_scale_0' | [vost#0:0/h264_nvenc @ 0x1] Could not open encoder before EOF"
	if !reGPUDecodeFail.MatchString(reason) {
		t.Fatal("should switch to CPU decode")
	}
	if reGPUDecodeFail.MatchString("Error opening input: Connection refused") {
		t.Fatal("network errors must not switch decoder")
	}
}

func TestLastProblemPrefersCause(t *testing.T) {
	c := &channel{}
	for _, l := range []string{
		"Impossible to convert between the formats supported by the filter 'graph 0 input from stream 0:0' and the filter 'auto_scale_0'",
		"[fc#0 @ 0x1] Error reinitializing filters!",
		"[fc#0 @ 0x1] Task finished with error code: -38 (Function not implemented)",
		"[vost#0:0/h264_nvenc @ 0x1] Could not open encoder before EOF",
		"[vost#0:0/h264_nvenc @ 0x1] Task finished with error code: -22 (Invalid argument)",
		"[vost#0:0/h264_nvenc @ 0x1] Terminating thread with return code -22 (Invalid argument)",
	} {
		c.addLog(l)
	}
	got := c.lastProblem()
	if len(got) < 20 || got[:22] != "Impossible to convert " {
		t.Fatalf("cause should come first, got: %s", got)
	}
}

func TestRealReport2(t *testing.T) {
	c := &channel{}
	for _, l := range []string{
		"[h264 @ 0x1] decoder->cvdl->cuvidCreateDecoder(&decoder->decoder, params) failed -> CUDA_ERROR_INVALID_VALUE: invalid argument",
		"[h264 @ 0x1] Using more than 32 (37) decode surfaces might cause nvdec to fail.",
		"[h264 @ 0x1] Try lowering the amount of threads. Using 16 right now.",
		"[h264 @ 0x1] Failed setup for format cuda: hwaccel initialisation returned error.",
		"Impossible to convert between the formats supported by the filter 'graph 0 input from stream 0:0' and the filter 'auto_scale_0'",
		"[fc#0 @ 0x1] Error reinitializing filters!",
		"[vost#0:0/h264_nvenc @ 0x1] Could not open encoder before EOF",
		"[vost#0:0/h264_nvenc @ 0x1] Task finished with error code: -22 (Invalid argument)",
		"[vost#0:0/h264_nvenc @ 0x1] Terminating thread with return code -22 (Invalid argument)",
		"[out#0/tee @ 0x1] Nothing was written into output file, because at least one of its streams received no packets.",
		"Conversion failed!",
	} {
		c.addLog(l)
	}
	why := c.lastProblem()
	if !reGPUDecodeFail.MatchString(why) {
		t.Fatalf("fallback would not trigger: %s", why)
	}
	t.Log(why)
}
