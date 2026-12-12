package model

import (
	"testing"
	"time"
)

func TestScheduleMatches(t *testing.T) {
	at := func(wd time.Weekday, h, m int) time.Time {
		d := time.Date(2026, 12, 13, h, m, 0, 0, time.Local) // a Sunday
		return d.AddDate(0, 0, int(wd))
	}
	s := &Schedule{Weekdays: []int{1, 3}, Hours: []int{4, 16}, Minutes: []int{30}}
	if !s.Matches(at(time.Monday, 4, 30)) || !s.Matches(at(time.Wednesday, 16, 30)) {
		t.Fatal("should match")
	}
	if s.Matches(at(time.Tuesday, 4, 30)) || s.Matches(at(time.Monday, 4, 31)) || s.Matches(at(time.Monday, 5, 30)) {
		t.Fatal("should not match")
	}
	every := &Schedule{Hours: []int{3}} // every day 03:00
	if !every.Matches(at(time.Friday, 3, 0)) || every.Matches(at(time.Friday, 3, 1)) {
		t.Fatal("daily 03:00 wrong")
	}
	if (&Schedule{}).Matches(at(time.Friday, 0, 0)) || (*Schedule)(nil).Matches(time.Now()) {
		t.Fatal("empty schedule must be off")
	}
}

func TestInSleep(t *testing.T) {
	tm := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.Local) }
	w := []string{"23:00-06:00", "12:00-12:30"}
	for _, c := range []struct {
		h, m int
		want bool
	}{{23, 0, true}, {2, 0, true}, {5, 59, true}, {6, 0, false}, {12, 15, true}, {12, 30, false}, {18, 0, false}} {
		if InSleep(w, tm(c.h, c.m)) != c.want {
			t.Fatalf("%02d:%02d want %v", c.h, c.m, c.want)
		}
	}
	if CheckSleep([]string{"25:00-01:00"}) == nil || CheckSleep([]string{"01:00"}) == nil || CheckSleep(w) != nil {
		t.Fatal("CheckSleep wrong")
	}
}
