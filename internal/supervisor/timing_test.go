package supervisor

import (
	"io"
	"strings"
	"testing"
	"time"

	"tcpanel/internal/model"
)

// A channel reporting a steady ~2x speed (copy mode set on the profile, so
// st.Mode is empty) must get itsscale=0.5 and ask for a restart.
func TestAutoTimingHalf(t *testing.T) {
	old := autoTimingDelay
	autoTimingDelay = 0 // fire as soon as it is seen fast twice
	defer func() { autoTimingDelay = old }()

	c := &channel{stream: model.Stream{ID: 1, Sources: []string{"udp://@224.2.2.2:2008"}, Program: 5002}}
	reason := make(chan string, 1)
	// two progress ticks at 2.01x; the first arms the timer, the second fires
	feed := "speed=2.01x\nprogress=continue\nspeed=2.01x\nprogress=continue\n"
	done := make(chan struct{})
	go func() { parseProgress(strings.NewReader(feed), c, model.Limits{}, reason); close(done) }()

	select {
	case r := <-reason:
		if !strings.Contains(r, "timing") {
			t.Fatalf("unexpected reason: %q", r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("auto timing fix never fired")
	}
	if got := c.timingScale(); got != 0.5 {
		t.Fatalf("itsscale = %v, want 0.5", got)
	}
	<-done
}

// A normal 1x channel must NOT be touched.
func TestAutoTimingLeavesNormalAlone(t *testing.T) {
	old := autoTimingDelay
	autoTimingDelay = 0
	defer func() { autoTimingDelay = old }()

	c := &channel{stream: model.Stream{ID: 2}}
	reason := make(chan string, 1)
	feed := "speed=1.01x\nprogress=continue\nspeed=1.00x\nprogress=continue\n"
	parseProgress(io.Reader(strings.NewReader(feed)), c, model.Limits{}, reason)
	if c.timingScale() != 0 {
		t.Fatalf("1x channel was scaled to %v", c.timingScale())
	}
	select {
	case r := <-reason:
		t.Fatalf("unexpected restart for a 1x channel: %q", r)
	default:
	}
}

// A manual ITSScale must disable the auto fix.
func TestAutoTimingManualOverride(t *testing.T) {
	old := autoTimingDelay
	autoTimingDelay = 0
	defer func() { autoTimingDelay = old }()

	c := &channel{stream: model.Stream{ID: 3, ITSScale: 1}} // user chose "Normal"
	reason := make(chan string, 1)
	feed := "speed=2.01x\nprogress=continue\nspeed=2.01x\nprogress=continue\n"
	parseProgress(strings.NewReader(feed), c, model.Limits{}, reason)
	if c.timingScale() != 0 {
		t.Fatalf("manual override was ignored, got %v", c.timingScale())
	}
}
