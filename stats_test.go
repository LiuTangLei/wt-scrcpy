package main

import (
	"io"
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

func TestStartupBeforeFirstDraw(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	s := &sessionStats{}
	r.stats = s
	v := &videoClock{start: time.Now()}
	var record [8]byte
	for _, ms := range []int{90, 100} {
		v.mark(record[:], v.start.Add(time.Duration(ms)*time.Millisecond), ms == 90)
	}
	if v.frames.Load() != 2 || v.firstSource.Load() != 90_000 || r.captured != 0 || observedMS(s.firstReport) != "-" {
		t.Fatal("source counters require no feedback")
	}
	d := delivery{Mark: 90_000, Received: 1}
	r.observe(120*time.Millisecond, v, d, true)
	if observedMS(s.firstReport) != "120" || observedMS(s.firstDraw) != "-" {
		t.Fatal("counted an arrival as a draw")
	}
	d.Mark, d.Received, d.Drawn = 100_000, 2, 1
	r.observe(170*time.Millisecond, v, d, true)
	if observedMS(s.firstReport) != "120" || observedMS(s.firstDraw) != "170" {
		t.Fatal("first arrival and draw reports must remain independent")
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
	s.sample(50*time.Millisecond, 0, b, b, 0, 0, 640)
	s.sample(40*time.Millisecond, 3, b, b, 0, 0, 1024)
	if s.edgeTime != [3]time.Duration{40 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond} {
		t.Fatalf("capture intervals by long edge %v", s.edgeTime)
	}
}

func TestDragStatsRequireConsecutiveAcceptedMovement(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	s := &sessionStats{quality: profiles["detail"]}
	r.stats = s
	c := controller{out: io.Discard, stats: s, fingers: make(map[uint32]input)}
	var clock videoClock
	report := func(ms, frames int64) {
		mark := ms*1000 - 15_000
		clock.latest.Store(mark)
		clock.frames.Store(uint64(frames))
		r.observe(time.Duration(ms)*time.Millisecond, &clock, delivery{Mark: mark, Received: frames, Drawn: frames}, len(c.fingers) == 0)
	}
	point := func(kind string, id, seq uint32) {
		if err := c.handle(input{Type: kind, ID: id, Seq: seq, W: 200, H: 200, X: int(seq)}); err != nil {
			t.Fatal(err)
		}
	}
	report(100, 2)
	point("down", 1, 0)
	point("move", 1, 1)
	report(150, 7)
	point("move", 1, 2)
	report(180, 6) // regressing report must not consume a move
	report(200, 13)
	point("move", 1, 2) // duplicate
	report(250, 14)
	point("move", 1, 3)
	report(300, 17)
	point("up", 1, 3)
	point("down", 2, 0)
	point("move", 2, 1)
	report(350, 20)
	point("move", 2, 2)
	report(550, 30) // delayed feedback breaks continuity
	point("move", 2, 3)
	report(600, 35)
	if s.firstDraw != 100*time.Millisecond || s.drag.active != 50*time.Millisecond || s.drag.captured != 6 || s.drag.fps() != "120.0/120.0/120.0" {
		t.Fatalf("unexpected drag stats %+v, first draw report %s", s.drag, s.firstDraw)
	}
}

func TestSessionStatsCountTargetChanges(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.stats = &sessionStats{}
	if r.stats.changes() != "-" {
		t.Fatal("unexpected trigger before any change")
	}
	r.preset(profiles["fast"], time.Second)
	r.preset(profiles["fast"], 2*time.Second)
	r.previous.Mark = 2_980_000
	r.checked = 3 * time.Second
	if !r.early(3*time.Second, &videoClock{}) {
		t.Fatal("expected a rate-only path cut")
	}
	if r.changes != 2 || r.lastAdjustment != "path" || r.stats.resizes != 1 || r.stats.changes() != "path:1,preset:1" {
		t.Fatalf("changes=%d triggers=%s resizes=%d", r.changes, r.stats.changes(), r.stats.resizes)
	}
}

func TestSessionStatsNear60And120(t *testing.T) {
	var w pacingWindow
	sample := pacingSample{DurationMS: 1000, Drawn: 60, Ticks: 60, Updated: 52, HostGaps: 1, ReceiveGaps: 3,
		DrawGaps: 2, TickGaps: 1, Over25MS: 6, Over42MS: 1, UpdateMaxMS: 49}
	for _, change := range []func(*pacingSample){
		func(p *pacingSample) { p.Drawn = 80 },
		func(p *pacingSample) { p.DurationMS = 4000 },
		func(p *pacingSample) { p.Updated = 500 },
		func(p *pacingSample) { p.HostGaps = -1 },
		func(p *pacingSample) { p.Over42MS = 7 },
		func(p *pacingSample) { p.Ticks = 0 },
	} {
		p := sample
		change(&p)
		w.add(p)
	}
	if w.summary() != "" {
		t.Fatal("invalid or unrelated windows included")
	}
	w.add(sample)
	w.add(pacingSample{DurationMS: 1000, Drawn: 60, Ticks: 60, Updated: 60, UpdateMaxMS: 17})
	w.add(pacingSample{DurationMS: 1200, Drawn: 120, Ticks: 72, Updated: 59, Over25MS: 1, UpdateMaxMS: 33})
	want := " near60=2.00s,60.0/60.0/56.0fps gaps60_25ms=1/3/2/1/6 gaps60_42ms=1 peak60_ms=49" +
		" near120=1.20s,120.0/60.0/59.0fps gaps120_25ms=0/0/0/0/1 gaps120_42ms=0 peak120_ms=33"
	if got := w.summary(); got != want {
		t.Fatal(got)
	}
}
