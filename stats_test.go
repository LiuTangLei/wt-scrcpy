package main

import (
	"testing"
	"time"
)

func TestActiveSessionStats(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.stats = &sessionStats{quality: profiles["detail"]}
	var src videoClock
	step := func(ms int64, count int64, idle bool) {
		now := time.Duration(ms) * time.Millisecond
		src.latest.Store(now.Microseconds())
		src.frames.Store(uint64(count))
		src.captureUS.Store(6500)
		r.observe(now, &src, delivery{Mark: now.Microseconds() - 37000, HeldMS: 7, RTT: 24, Received: count, Drawn: count - 1}, idle)
	}
	step(100, 3, true)
	step(150, 6, true)
	step(200, 9, false)
	step(250, 8, false) // rejected counters
	r.scrollUntil = 300 * time.Millisecond
	step(250, 12, true)
	step(300, 15, true)
	step(700, 20, false) // paused reporting
	s := r.stats
	if s.active != 100*time.Millisecond || s.captured != 6 || s.drawn != 6 || s.received != 6 || s.loop.count != 2 ||
		s.loop.String() != "30/30/30" || s.rtt.String() != "24/24/24" || s.queued.String() != "7/7/7" {
		t.Fatalf("wrong activity window: %s, %d/%d/%d, %s %s %s", s.active, s.captured, s.received, s.drawn, &s.loop, &s.rtt, &s.queued)
	}
}

func TestSessionTimingTail(t *testing.T) {
	var samples timingSamples
	if samples.String() != "-" {
		t.Fatal("an empty window has no timing estimate")
	}
	for i := 1; i <= 19; i++ {
		samples.add(time.Duration(i) * time.Millisecond)
	}
	samples.add(1500 * time.Millisecond)
	if samples.String() != "10/19/1500" {
		t.Fatalf("unexpected timing distribution: %s", &samples)
	}
}

func TestQualityWindowsTrackSelection(t *testing.T) {
	s := sessionStats{quality: profiles["detail"]}
	a := delivery{Mark: 10_000, Received: 5, Drawn: 4, Bytes: 125000}
	b := delivery{Mark: 20_000, Received: 11, Drawn: 10, Bytes: 200000}
	if s.edges() != "-" {
		t.Fatal("unexpected size without capture")
	}
	s.sample(100*time.Millisecond, 6, delivery{}, a, 0, 0, 2400)
	s.quality = profiles["balanced"]
	s.sample(100*time.Millisecond, 6, a, b, 0, 0, 1280)
	if s.edges() != "1280/2400" || s.hop.String() != "-" {
		t.Fatal("capture size must use real frames, missing transport has no estimate")
	}
	if s.fps() != "60.0/55.0/50.0" || s.detail.summary("detail") != " detail=0.10s,60.0/50.0/40.0fps,10.00Mbps" ||
		s.balanced.summary("balanced") != " balanced=0.10s,60.0/60.0/60.0fps,6.00Mbps" || s.fast.summary("fast") != "" {
		t.Fatal("summary did not separate presets or counted cumulative bytes twice")
	}
}
