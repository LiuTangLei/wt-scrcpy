package main

import (
	"bytes"
	"testing"
	"testing/synctest"
	"time"

	"github.com/quic-go/quic-go"
)

func TestFeedbackWire(t *testing.T) {
	// The byte offsets match the browser's DataView, including counters
	// large enough to outlive a 32-bit byte total.
	packet := []byte{
		0, 0, 0, 0, 0, 1, 0, 7,
		0, 0, 0, 3, 0, 0, 0, 2,
		0, 0, 0, 0, 0, 0, 0, 125,
		0, 0, 0, 0, 0, 0, 0, 122,
		1, 2, 0, 56, 0, 16, 0, 0,
		0, 0, 0, 12, 0, 0, 0, 9,
		0, 0, 0, 0, 0, 16, 0, 6,
	}
	want := feedback{
		delivery: delivery{Mark: 65543, Bytes: 3<<32 + 2, Received: 125, Drawn: 122, HeldMS: 258, RTT: 56, TransferBps: 1 << 20},
		contact:  12, sequence: 9, untilUS: 1<<20 + 6,
	}
	if len(packet) != feedbackSize || readFeedback(packet) != want {
		t.Fatalf("unexpected feedback %x", packet)
	}
}

func TestVideoLimitsWire(t *testing.T) {
	var wire bytes.Buffer
	p := profiles["balanced"].forFPS(120)
	if p.bitrate != 6_000_000 {
		t.Fatalf("initial rate %d", p.bitrate)
	}
	for _, resize := range []bool{false, true} {
		wire.Reset()
		c := controller{out: &wire}
		if err := c.setVideoLimits(p, resize); err != nil {
			t.Fatal(err)
		}
		expected := []byte{0x70, 0x00, 0x5b, 0x8d, 0x80, 0, 0}
		if resize {
			expected[5], expected[6] = 6, 64
		}
		if !bytes.Equal(wire.Bytes(), expected) {
			t.Fatalf("encoder command %x", wire.Bytes())
		}
	}
}

func TestResizeCoalescesPendingRepair(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var wire bytes.Buffer
		c := controller{out: &wire}
		request := func(resize bool, expected []byte) {
			t.Helper()
			if err := c.setVideoLimits(profiles["fast"], resize); err != nil {
				t.Fatal(err)
			}
			wire.Reset()
			for _, kind := range []string{"sync", "refresh"} {
				if err := c.handle(input{Type: kind}); err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(wire.Bytes(), expected) {
				t.Fatalf("resize=%v sent %x, want %x", resize, wire.Bytes(), expected)
			}
		}
		request(true, nil)
		time.Sleep(300 * time.Millisecond)
		request(false, []byte{0x71})
		time.Sleep(150 * time.Millisecond)
		request(false, []byte{17})
		time.Sleep(100 * time.Millisecond)
		request(true, nil)
		time.Sleep(500 * time.Millisecond)
		request(false, []byte{0x71})
		time.Sleep(400 * time.Millisecond)
		request(false, []byte{0x71, 17})
	})
}

type motionSample struct {
	clock  videoClock
	now    time.Duration
	report delivery
}

func (s *motionSample) step(r *rateControl, delay time.Duration, output int64, handsFree bool) (bool, bool) {
	s.now += 250 * time.Millisecond
	s.clock.latest.Store(s.now.Microseconds())
	s.clock.frames.Add(15)
	s.report.Mark = (s.now - delay).Microseconds()
	s.report.Received += 15
	s.report.Drawn += output
	s.report.Bytes += 90000
	s.report.RTT = 18
	return r.observe(s.now, &s.clock, s.report, handsFree)
}

func TestRateControlKeepsFPSAndDefersResize(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	for i := 0; i < 10; i++ {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("clean path changed")
		}
	}
	for i := 0; i < 16; i++ {
		if _, resize := s.step(r, 210*time.Millisecond, 15, false); resize {
			t.Fatal("resized with active touches")
		}
	}
	if r.target.bitrate != minVideoRate || r.target.size != r.limit.size {
		t.Fatalf("expected rate-only reduction: %+v", r.target)
	}
	if _, resize := s.step(r, 210*time.Millisecond, 15, true); !resize || r.target.size != 640 || !s.clock.flush.Load() {
		t.Fatalf("no reduction after persistent queue: %+v", r.target)
	}
	var sizes []int
	for i := 0; i < 80; i++ {
		if _, resized := s.step(r, 20*time.Millisecond, 15, true); resized {
			sizes = append(sizes, r.target.size)
		}
		if r.target.bitrate > r.limit.bitrate || r.target.size > r.limit.size {
			t.Fatal("exceeded profile")
		}
	}
	if r.target != r.limit {
		t.Fatalf("did not recover: %+v", r)
	}
	if len(sizes) != 2 || sizes[0] != 1024 || sizes[1] != 1600 {
		t.Fatalf("expected gradual surface recovery, got %v", sizes)
	}
}

func TestOldPicturesCannotCompoundAWindowCut(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	for range 6 {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	s.clock.recordWindow(3_000_000)
	changed, resize := s.step(r, 20*time.Millisecond, 15, true)
	if !changed || resize || r.target != (profile{3200, 2_700_000}) {
		t.Fatalf("unexpected first cut: %+v", r.target)
	}
	// A blocked lane releases a few more pictures from before that cut.
	// They are late enough to trip emergency rate and resize thresholds.
	for i := 1; i <= 8; i++ {
		s.now += 50 * time.Millisecond
		s.clock.frames.Add(3)
		s.clock.latest.Store(s.now.Microseconds())
		s.report.Mark += 1_000
		s.report.Bytes += 2400
		s.report.Received++
		s.report.Drawn++
		if changed, _ := r.observe(s.now, &s.clock, s.report, true); changed {
			t.Fatalf("old queue caused another cut after %d ms: %+v", i*50, r.target)
		}
	}
	if changed, _ := s.step(r, 620*time.Millisecond, 15, true); !changed || r.target.bitrate >= 2_700_000 {
		t.Fatalf("persistent stall was ignored: %+v", r.target)
	}
}

func TestRecoverPixelsWithoutFullDetailBandwidth(t *testing.T) {
	for _, still := range []bool{false, true} {
		r := newRateControl(profiles["detail"], 120)
		r.target, r.resized = profile{640, 5_000_000}, time.Second
		var s motionSample
		s.clock.longEdge.Store(640)
		if still {
			s.clock.latest.Store(4_000_000)
			r.previous = delivery{Mark: 4_000_000, HeldMS: 1000}
			if !r.recoverStill(8*time.Second, &s.clock, 4_000_000) {
				t.Fatal("confirmed reading did not recover")
			}
		} else {
			s.step(r, 20*time.Millisecond, 15, true)
			r.resumeProbing = 10 * time.Second
			for range 28 {
				s.step(r, 20*time.Millisecond, 15, true)
			}
		}
		if r.target != (profile{1024, 5_000_000}) || r.fps != 120 || r.changes != 1 {
			t.Fatalf("still=%t recovery %+v", still, r)
		}
	}
}

func TestConfirmedFreezeCanRetireABlockedKey(t *testing.T) {
	for _, tc := range []struct {
		name             string
		held, want       int
		pending, partial bool
	}{
		{"idle", 0, 5, false, false},
		{"pending key", 0, 6, true, false},
		{"partial key", 0, 6, false, true},
		{"fling", 4, 6, false, false},
		{"drag", 7, 8, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRateControl(profiles["detail"], 120)
			var s motionSample
			for range 6 {
				s.step(r, 20*time.Millisecond, 15, true)
			}
			s.clock.longEdge.Store(2400)
			r.target.bitrate = 10_120_000
			if !r.early(s.now, &videoClock{audio: true}) {
				t.Fatal("missing initial rate cut")
			}
			reduced := r.target.bitrate
			s.clock.flush.Store(tc.pending)
			s.clock.group.Store(4)
			s.clock.keyAt.Store(s.now.Microseconds() + 15_000)
			if tc.partial {
				s.report.TransferBps = 800_000
			}
			// Input is live but no new picture has completed. An active
			// drag always defers a resize. A fling only gets a brief grace.
			for i := 1; i <= tc.want; i++ {
				s.now += 50 * time.Millisecond
				s.clock.frames.Add(3)
				s.clock.latest.Store(s.now.Microseconds())
				s.report.HeldMS = i * 50
				if tc.held > 0 && i == tc.held+1 {
					r.scrollUntil = s.now + 750*time.Millisecond
				}
				_, resize := r.observe(s.now, &s.clock, s.report, i > tc.held)
				if resize != (i == tc.want) {
					t.Fatalf("resize at %d ms = %t", i*50, resize)
				}
			}
			if drain := s.clock.drainGroup.Load(); (drain == 4) != tc.partial {
				t.Fatalf("draining group %d, partial=%v", drain, tc.partial)
			}
			if r.target != (profile{1024, reduced}) {
				t.Fatalf("frozen receiver needs a key within the reduced budget, got %+v", r.target)
			}
		})
	}
}

func TestDragRequiresHeadroomAboveInitialBudget(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	for range 16 {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, false); changed {
			t.Fatalf("speculative probe while dragging: %+v", r.target)
		}
	}
	r.scrollUntil = s.now + 750*time.Millisecond
	if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
		t.Fatal("speculative probe during fling")
	}
	s.report.TransferBps = 20_000_000
	if changed, resize := s.step(r, 20*time.Millisecond, 15, true); !changed || resize || r.target.bitrate != 12_000_000 {
		t.Fatalf("measured bandwidth did not improve the picture: %+v", r.target)
	}
}

func TestUltraNativeReserveRequiresCurrentHeadroom(t *testing.T) {
	const now, rate, measured = 8 * time.Second, 10_000_000, 14_400_000
	r := newRateControl(profiles["detail"], 120)
	r.target.bitrate, r.stable = rate, time.Second
	r.transferRate, r.transferRateAt = measured, now-100*time.Millisecond
	if r.increase(now, 0, true, false) != rate || r.increase(now, measured, true, true) != rate ||
		r.increase(now, 14_000_000, true, false) != rate {
		t.Fatal("probed on stale data, during contact or without audio headroom")
	}
	r.lastCut = now - 2*time.Second
	if r.increase(now, measured, true, false) != rate {
		t.Fatal("probed too soon after a cut")
	}
	r.lastCut, r.target.size = 0, 1024
	if r.increase(now, measured, true, false) != rate {
		t.Fatal("spent the native reserve at reduced size")
	}
	r.target.size = r.limit.size
	if got := r.increase(now, measured, true, false); got != 10_500_000 || r.probeFrom != rate || r.probeLimit != rate {
		t.Fatalf("wanted a reversible 5%% step with audio, got %d from %d limit %d", got, r.probeFrom, r.probeLimit)
	}
}

func TestFirstKeyTiming(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	for _, tc := range []struct {
		name          string
		ms, rtt       int
		frames, bytes int64
		want          int
	}{
		{"narrow", 270, 20, 1, 47000, 1_200_000},
		{"moderate", 100, 20, 1, 47500, 3_500_000},
		{"extra ACK", 228, 113, 1, 47500, initialVideoRate},
		{"quick key", 55, 20, 1, 16000, initialVideoRate},
		{"small key", 270, 20, 1, 8000, initialVideoRate},
		{"missing probe", 270, 0, 1, 47000, initialVideoRate},
		{"missed key", 270, 20, 2, 47000, initialVideoRate},
		{"large key", 270, 20, 1, 9 << 20, initialVideoRate},
	} {
		d := delivery{Received: tc.frames, Bytes: tc.bytes, RTT: tc.rtt}
		if got := r.firstRate(d, time.Duration(tc.ms)*time.Millisecond, true); got != tc.want {
			t.Errorf("%s got %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestSlowOpeningWaitsForRepeatsAndAnIdleDisplay(t *testing.T) {
	for _, mode := range []string{"still", "small", "touch", "fling", "late"} {
		r := newRateControl(profiles["detail"], 120)
		v := videoClock{audio: true}
		v.group.Store(1)
		v.longEdge.Store(2400)
		v.frames.Store(1)
		v.latest.Store(1_000_000)
		d := delivery{Mark: 1_000_000, RTT: 20, Bytes: 47000, Received: 1}
		now := 1270 * time.Millisecond
		if changed, resize := r.observe(now, &v, d, true); !changed || resize || r.target.bitrate != 1_200_000 || v.flush.Load() {
			t.Fatal("first report must preserve the picture")
		}
		v.repeatBytes.Store(1600)
		switch mode {
		case "small":
			v.repeatBytes.Store(900)
		case "fling":
			r.scrollUntil = now + 750*time.Millisecond
		case "late":
			now += time.Second
		}
		now += 150 * time.Millisecond
		d.Mark = now.Microseconds() - 23_000
		v.frames.Add(3)
		v.latest.Store(d.Mark)
		d.Received, d.Drawn, d.Bytes = 4, 4, 53000
		_, resize := r.observe(now, &v, d, mode != "touch")
		if resize != (mode == "still") || resize && (r.target.size != 800 || r.limit.size != 2400) {
			t.Errorf("%s got %+v at ceiling %+v", mode, r.target, r.limit)
		}
	}
}

func TestFirstSwipeCanSignalPressureAfterIdleReservation(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	for range 6 {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	r.changed, r.lastAdjustment = s.now, "still"
	s.clock.repeatBytes.Store(2000)
	if r.early(s.now+20*time.Millisecond, &s.clock) {
		t.Fatal("double cut on idle repeats")
	}
	s.clock.repeatBytes.Store(0)
	if !r.early(s.now+40*time.Millisecond, &s.clock) || r.target.bitrate >= initialVideoRate {
		t.Fatal("idle reservation blocked pressure from a new swipe")
	}
	if r.early(s.now+60*time.Millisecond, &s.clock) {
		t.Fatal("second hop repeated the same cut")
	}
}

func TestOversizedMotionWaitsForRepeatsBeforeResize(t *testing.T) {
	for _, mode := range []string{"pause", "no-pressure", "no-repeat", "caught-up"} {
		r := newRateControl(profiles["detail"], 120)
		r.target.bitrate = 1_500_000
		var v videoClock
		v.longEdge.Store(2400)
		var d delivery
		now := time.Second
		step := func(lag int64, idle bool) bool {
			now += 50 * time.Millisecond
			v.frames.Add(6)
			v.deltaBytes.Add(25000) // 4 Mbps despite a 1.5 Mbps target.
			v.latest.Store(now.Microseconds())
			d.Mark = v.latest.Load() - lag*1000
			d.Bytes += 25000
			d.Received += 6
			d.Drawn += 6
			d.RTT = 16
			_, resize := r.observe(now, &v, d, idle)
			return resize
		}
		step(16, true)
		for i := 0; i < 3; i++ {
			lag := int64(55)
			if mode == "no-pressure" {
				lag = 16
			}
			if step(lag, false) {
				t.Fatal("reset during motion")
			}
		}
		if mode == "caught-up" {
			for range 6 {
				step(16, false)
			}
		}
		if mode != "no-repeat" {
			v.repeatBytes.Store(2000)
		}
		if resize := step(0, true); resize != (mode == "pause") || resize && (r.target.size != 1600 || r.limit.size != 2400) {
			t.Errorf("%s got %+v and ceiling %+v", mode, r.target, r.limit)
		}
	}
}

func TestUltraOverrunDuringBackToBackSwipes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		bytes   uint64
		advance int64
		reports int
		edge    int
		drain   uint32
	}{
		{"overshoot", 16000, 5000, 7, 1024, 0},
		{"oversized frames", 32000, 15000, 5, 800, 0},
		{"lighter frames can wait", 16000, 15000, 5, 0, 0},
		{"repair still in flight", 32000, 1000, 7, 800, 3},
		{"compliant encoder", 3000, 5000, 7, 0, 0},
		{"advancing at 80 percent", 32000, 40000, 22, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRateControl(profiles["detail"], 120)
			var s motionSample
			s.step(r, 20*time.Millisecond, 15, true)
			s.clock.longEdge.Store(2400)
			r.target.bitrate = minVideoRate
			r.lastCut, r.changed, r.flushed = s.now, s.now, true
			s.clock.group.Store(3)
			s.clock.keyAt.Store(s.now.Microseconds() + 15_000)
			// The screen never repeats. Keep the previous finger down
			// until the final report, then release into a fling.
			for i := 1; i <= tc.reports; i++ {
				s.now += 50 * time.Millisecond
				s.clock.frames.Add(6)
				s.clock.deltaBytes.Add(tc.bytes)
				s.clock.latest.Store(s.now.Microseconds())
				s.report.Mark += tc.advance
				released := i == tc.reports
				if released {
					r.scrollUntil = s.now + 750*time.Millisecond
				}
				s.report.Received++
				s.report.Drawn++
				s.report.Bytes += 5000
				_, resized := r.observe(s.now, &s.clock, s.report, released)
				if r.checked != s.now || resized != (released && tc.edge != 0) {
					t.Fatalf("report %d got %+v", i, r.target)
				}
			}
			if group := s.clock.drainGroup.Load(); group != tc.drain {
				t.Fatalf("draining group %d, want %d", group, tc.drain)
			}
			if tc.edge != 0 && (r.target.size != tc.edge || r.limit.size != 2400 || r.fps != 120 || !s.clock.flush.Load()) {
				t.Fatalf("wrong recovery target %+v ceiling %+v FPS %d", r.target, r.limit, r.fps)
			}
		})
	}
}

func TestSlowRepeatsKeepPredictionUntilLoss(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	for range 5 {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	s.clock.repeatBytes.Store(1800)
	if changed, resize := s.step(r, 170*time.Millisecond, 15, true); !changed || resize || s.clock.flush.Load() {
		t.Fatal("extra key or restart on a delayed repeat")
	}
	// Repair is independent of the rate cooldown. On a write failure
	// serveMirror asks for a key even without another rate change.
	s.clock.group.Store(1)
	s.clock.drop(1)
	s.step(r, 170*time.Millisecond, 15, false)
	if !s.clock.needsKey() {
		t.Fatal("dropped repeat did not schedule a repair")
	}
	s.clock.drop(1)
	s.step(r, 170*time.Millisecond, 15, false)
	if !s.clock.flush.Load() {
		t.Fatal("repeated loss did not retire the blocked group")
	}
}

func TestFirstRecoveryBetweenSwipeBursts(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	r.target = profile{640, 1_000_000}
	r.stable, r.changed, r.lastCut, r.resized = time.Second, time.Second, time.Second, time.Second
	r.transferRate, r.transferRateAt = 14_000_000, 1800*time.Millisecond
	if got := r.increase(2500*time.Millisecond, 0, true, false); got != 2_000_000 {
		t.Fatalf("missed a recent transfer during a short pause: %d", got)
	}
	r.target.bitrate = r.limit.bitrate
	if got := r.recoverySize(); got != 1600 {
		t.Fatalf("unnecessary intermediate resize to %d", got)
	}
	r.lastCut = 2 * time.Second
	if r.directRecovery() {
		t.Fatal("used a transfer from before a new cut")
	}
}

func TestLargeStartupFrameGetsARateCutBeforeLosingPixels(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	s.clock.longEdge.Store(2400)
	for range 4 {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	// A large key frame blocks the lane. Frames still arrive on every
	// report, and a rate-only update is enough to drain this burst.
	for _, lag := range []int64{55, 65, 154} {
		s.now += 90 * time.Millisecond
		s.clock.latest.Store(s.now.Microseconds())
		s.clock.frames.Add(6)
		s.report.Mark = s.now.Microseconds() - lag*1000
		s.report.Received += 2
		s.report.Drawn += 2
		s.report.Bytes += 12000
		r.observe(s.now, &s.clock, s.report, true)
	}
	if r.target.bitrate > 3_000_000 || r.target.size != r.limit.size || !s.clock.flush.Load() {
		t.Fatalf("did not give live bitrate control a chance: %+v", r.target)
	}
	for range 4 {
		if _, resize := s.step(r, 20*time.Millisecond, 15, true); resize {
			t.Fatal("resized after the path recovered")
		}
	}
}

func TestNativePixelsRecoverBeforePeakBitrate(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.limit.size = 2400 // Actual display, below the preset ceiling.
	r.target = profile{1024, 1_500_000}
	var s motionSample
	s.clock.longEdge.Store(1024)
	s.step(r, 20*time.Millisecond, 15, true)
	// Supply each established budget explicitly after the first report
	// has initialized the path and cleared any previous probe state.
	r.resized, r.resumeProbing = time.Second, time.Minute
	for range 28 {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("restarted capture for a small intermediate increase")
		}
	}
	r.target.bitrate = 2_915_000
	r.probeFrom, r.changed = 1_500_000, s.now-2*time.Second
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 1920 {
		t.Fatalf("expected a single large recovery step: %+v", r.target)
	}
	if r.probing(s.now) {
		t.Fatal("size change restarted an already proven bitrate probe")
	}
	s.clock.longEdge.Store(1920)
	r.target.bitrate = 4_400_000
	for range 22 {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("restarted capture to gain only 240 pixels")
		}
	}
	r.target.bitrate = 4_500_000
	if _, resize := s.step(r, 20*time.Millisecond, 15, false); resize {
		t.Fatal("changed size under a finger")
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target != (profile{2400, 4_500_000}) {
		t.Fatalf("full resolution should not require 30 Mbps: %+v", r.target)
	}
}

func TestUltraCombinesRecoveryDuringABandwidthClimb(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.limit.size = 2400
	r.target = profile{1024, 2_300_000}
	var s motionSample
	s.now = 8 * time.Second
	s.clock.longEdge.Store(1024)
	s.report.TransferBps = 8_000_000
	s.step(r, 20*time.Millisecond, 15, true)
	r.resized, r.stable = time.Second, 4*time.Second
	r.probeFrom, r.changed = 1_150_000, s.now-probeInterval

	// The last probe held and transfers support another step. Spend it on
	// a rate update without rebuilding a short-lived 1600px surface.
	if changed, resize := s.step(r, 20*time.Millisecond, 15, true); !changed || resize || r.target != (profile{1024, 4_600_000}) {
		t.Fatalf("expected rate-only probe, got %+v", r)
	}
	for range 3 {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("restarted before the rate proved sustainable")
		}
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target != (profile{2400, 4_600_000}) {
		t.Fatalf("expected one restart at native resolution, got %+v", r)
	}
}

func TestUltraRestoresTheDeliveredDisplayAfterADeepCut(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.limit.size = 2400
	r.target = profile{640, 900_000}
	var s motionSample
	s.now = 8 * time.Second
	s.clock.audio = true
	s.clock.longEdge.Store(640)
	s.report.TransferBps = 12_000_000
	s.step(r, 20*time.Millisecond, 15, false)
	r.resized, r.stable, r.changed = time.Second, 4*time.Second, 7*time.Second
	for _, rate := range []int{3_600_000, initialVideoRate} {
		if changed, resize := s.step(r, 20*time.Millisecond, 15, false); !changed || resize || r.target != (profile{640, rate}) {
			t.Fatalf("expected in-place probe to %d, got %+v", rate, r.target)
		}
		for range 3 {
			if changed, _ := s.step(r, 20*time.Millisecond, 15, false); changed {
				t.Fatal("did not wait for the probe to settle")
			}
		}
	}
	s.report.TransferBps = 24_000_000
	r.scrollUntil = s.now + 500*time.Millisecond
	if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
		t.Fatal("extra probe delayed the ready surface")
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 2400 {
		t.Fatalf("missed the window after the fling, got %+v", r.target)
	}
}

func TestUltraRecoveryNeedsCurrentCapacity(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.target = profile{800, 1_400_000}
	r.limit.size = 2400
	r.stable, r.resized, r.lastCut = time.Second, time.Second, time.Second
	r.transferRate, r.transferRateAt = 14_000_000, 1800*time.Millisecond
	now := 2 * time.Second
	if got := r.increase(now, 0, true, false); got != 4_500_000 {
		t.Fatalf("probe must stop at the native budget, got %d", got)
	}
	r.resumeProbing = now + time.Second
	if got := r.increase(now, 0, true, false); got != 2_800_000 {
		t.Fatalf("accelerated during cooldown to %d", got)
	}
	r.tryLarger = time.Minute
	if got := r.increase(now, 0, true, false); got != 2_800_000 || r.directRecovery() {
		t.Fatal("accelerated an encoder retry")
	}
	r.target = profile{2400, 4_620_000}
	r.changed, r.transferRate = time.Second, 5_735_000
	if got := r.increase(3*time.Second, 0, true, false); got != r.target.bitrate {
		t.Fatalf("blind probe near a measured bottleneck, got %d", got)
	}
}

func TestUltraCoalescesAnIdleStepDuringRecovery(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.limit.size = 2400
	r.target = profile{1024, 3_590_000}
	var s motionSample
	s.now = 8 * time.Second
	s.clock.longEdge.Store(1024)
	s.clock.repeatBytes.Store(720)
	s.step(r, 20*time.Millisecond, 15, true)
	r.resized, r.stable, r.changed = time.Second, 4*time.Second, 7*time.Second
	r.transferRateAt, r.transferRate = s.now, 8_596_000
	for range 3 {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("restarted capture on a repeat during a bandwidth climb")
		}
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 1920 {
		t.Fatalf("stale estimate blocked available detail, got %+v", r.target)
	}
}

func TestUltraKeepsPartialRecoveryWhenRateIsLimited(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.limit.size = 2400
	r.target = profile{1024, 2_300_000}
	var s motionSample
	s.now = 8 * time.Second
	s.clock.longEdge.Store(1024)
	s.report.TransferBps = 2_000_000
	s.step(r, 20*time.Millisecond, 15, true)
	r.resized, r.stable, r.changed = time.Second, 4*time.Second, s.now-probeInterval
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target != (profile{1600, 2_300_000}) {
		t.Fatalf("expected an immediate partial recovery, got %+v", r)
	}
}

func TestFlingDefersOnlyTheResolutionIncrease(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.limit.size = 2400
	r.target = profile{1024, 5_500_000}
	var s motionSample
	s.now = 8 * time.Second
	s.clock.longEdge.Store(1024)
	s.step(r, 20*time.Millisecond, 15, true)
	r.resized, r.stable = time.Second, 4*time.Second
	r.scrollUntil = s.now + 750*time.Millisecond
	s.clock.recordWindow(5_000_000)
	if changed, resize := s.step(r, 20*time.Millisecond, 15, true); !changed || resize || r.target.bitrate != 4_500_000 {
		t.Fatalf("rate cut during fling failed: %+v", r)
	}
	r.stable, r.resumeProbing = 4*time.Second, time.Minute
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); resize {
		t.Fatal("resized during fling")
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 2400 {
		t.Fatal("failed to restore after fling")
	}
}

func TestRecoveryBudgetFollowsDeliveredDisplay(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	for _, sample := range []struct{ edge, current, rate, want int }{
		{3200, 2560, 4_500_000, 2560},
		{3200, 2560, 6_000_000, 3200},
		{2400, 1920, 4_500_000, 2400},
		{1600, 1280, 3_000_000, 1280},
	} {
		r.limit.size = sample.edge
		r.target = profile{sample.current, sample.rate}
		if size := r.recoverySize(); size != sample.want {
			t.Fatalf("display %d at %d bps restored %d, want %d", sample.edge, sample.rate, size, sample.want)
		}
	}
}

func TestKeyBurstAfterResizeNeedsDeliveryEvidence(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	for range 10 {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	r.resized, r.changed = s.now-time.Second, s.now-time.Second
	r.target, r.lastAdjustment = profile{2160, 4_900_000}, "recovery"
	if r.early(s.now+25*time.Millisecond, &videoClock{audio: true}) {
		t.Fatal("an isolated path hint collapsed a healthy new surface")
	}
	s.step(r, 70*time.Millisecond, 15, true)
	if !r.early(s.now+30*time.Millisecond, &videoClock{audio: true}) || r.target.bitrate >= 4_900_000 {
		t.Fatal("a growing queue after resize must still cut the rate")
	}
}

func TestDecoderNeedsSustainedPressureAfterNetworkRecovers(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	s.clock.longEdge.Store(2400)
	for range 6 {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	// Already backed up before a decoder discards queued frames. This
	// time cannot also count against the decoder's one-second window.
	for range 6 {
		s.step(r, 160*time.Millisecond, 6, false)
	}
	if _, resize := s.step(r, 20*time.Millisecond, 6, true); resize {
		t.Fatal("catch-up after a network stall was charged to the decoder")
	}
	s.step(r, 20*time.Millisecond, 15, true)
	for range 5 {
		s.step(r, 20*time.Millisecond, 6, true)
	}
	if r.lastAdjustment != "decoder" || r.target.size != 2160 {
		t.Fatalf("persistent decoder pressure not detected: %+v", r)
	}
}

func TestRateControlRejectsInvalidReportsAndIgnoresStillFrames(t *testing.T) {
	r := newRateControl(profiles["detail"], 60)
	var s motionSample
	s.step(r, 15*time.Millisecond, 15, true)
	for _, bad := range []delivery{{Mark: 1 << 55}, {Mark: 248000, Bytes: 1 << 58}, {Mark: 248000, TransferBps: 1 << 28}, {Mark: 248000, Drawn: 500, Received: 50}} {
		if changed, _ := r.observe(time.Second, &s.clock, bad, true); changed || r.previous != s.report {
			t.Fatal("invalid client sample changed state")
		}
	}
	for i := 1; i <= 8; i++ {
		s.now += 250 * time.Millisecond
		s.report.HeldMS = i * 250
		if changed, _ := r.observe(s.now, &s.clock, s.report, true); changed {
			t.Fatal("idle Android screen triggered congestion response")
		}
	}
}

// A 50 ms delivery report can legitimately arrive between two consecutive
// pictures. The same picture can also cross a report boundary in transit.
func TestRecoveryBetweenPictures(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		hz, rtt, tick, jitter int
	}{
		{"repeat", 10, 2, 50, 0},
		{"delayed repeat", 10, 64, 50, 0},
		{"slower feedback", 10, 4, 100, 0},
		{"motion", 15, 10, 50, 0},
		{"uneven feedback", 24, 4, 50, 15},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRateControl(profiles["fast"], 120)
			r.target.bitrate = minVideoRate
			var clock videoClock
			for i := 1; i*tc.tick <= 12000; i++ {
				ms := 1000 + i*tc.tick - i%2*tc.jitter
				captured := ms * tc.hz / 1000
				delivered := (ms - tc.rtt) * tc.hz / 1000
				clock.frames.Store(uint64(captured))
				clock.latest.Store(int64(captured * 1_000_000 / tc.hz))
				d := delivery{
					Mark: int64(delivered * 1_000_000 / tc.hz), HeldMS: ms - tc.rtt - delivered*1000/tc.hz,
					RTT: tc.rtt, Bytes: int64(delivered * 1000), Received: int64(delivered), Drawn: int64(delivered),
				}
				prev := r.target
				if _, resize := r.observe(time.Duration(ms)*time.Millisecond, &clock, d, true); resize || r.target.bitrate < prev.bitrate {
					t.Fatalf("healthy stream reduced at %d ms: %+v", ms, r.target)
				}
			}
			if r.target != r.limit {
				t.Fatalf("delivering %d FPS for 12 s did not restore %d bps, got %d", tc.hz, r.limit.bitrate, r.target.bitrate)
			}
		})
	}
}

// Short scheduling delays can cover a whole frame at 24 FPS. Even on a
// clean path, the probe then sees consecutive late delivery reports.
func TestRecoveryThroughLightPlaybackJitter(t *testing.T) {
	r := newRateControl(profiles["fast"], 120)
	r.target.bitrate = minVideoRate
	var clock videoClock
	for ms := 1050; ms <= 15000; ms += 50 {
		delay := 3
		// Once a second, delay the report immediately before a key
		// and the one that confirms its 2.5 kB payload arrived.
		if phase := ms % 1000; phase >= 900 || phase < 150 {
			delay = 38
		}
		captured := ms * 24 / 1000
		delivered := (ms - delay) * 24 / 1000
		clock.frames.Store(uint64(captured))
		clock.latest.Store(int64(captured * 1_000_000 / 24))
		clock.keyAt.Store(int64(captured / 24 * 1_000_000))
		clock.deltaBytes.Store(uint64(captured * 40))
		d := delivery{
			Mark: int64(delivered * 1_000_000 / 24), HeldMS: ms - delay - delivered*1000/24,
			RTT: 3, Bytes: int64(delivered*40 + delivered/24*2500), Received: int64(delivered), Drawn: int64(delivered),
		}
		if d.Mark == r.previous.Mark {
			d.HeldMS = r.previous.HeldMS + 50
		}
		prev := r.target
		if _, resize := r.observe(time.Duration(ms)*time.Millisecond, &clock, d, true); resize || r.target.bitrate < prev.bitrate {
			t.Fatalf("small updates rolled back at %d ms: %+v to %+v", ms, prev, r.target)
		}
		if delay == 38 && r.target != prev {
			t.Fatal("late reports should not increase the bitrate")
		}
	}
	if r.target != r.limit {
		t.Fatalf("24 FPS stream still limited after 14s: %+v", r.target)
	}
}

func TestLightPlaybackDoesNotMaskPressure(t *testing.T) {
	for _, cause := range []string{"delta burst", "large completion", "pending key", "loss", "backlog"} {
		t.Run(cause, func(t *testing.T) {
			r := newRateControl(profiles["fast"], 120)
			r.target.bitrate = 1_000_000
			var s motionSample
			for range 10 {
				s.step(r, 3*time.Millisecond, 15, true)
			}
			if r.probeFrom == 0 {
				t.Fatal("expected an active probe")
			}
			for range 2 {
				s.now += 75 * time.Millisecond
				s.clock.latest.Store(s.now.Microseconds())
				s.clock.frames.Add(2)
				s.report.Mark = s.now.Microseconds() - 38_000
				s.report.Received += 2
				s.report.Drawn += 2
				s.report.Bytes += 80
				switch cause {
				case "delta burst":
					s.clock.deltaBytes.Add(12_000)
				case "large completion":
					s.report.Bytes += 12_000
				case "pending key":
					s.clock.keyAt.Store(s.clock.latest.Load())
				case "loss":
					s.clock.recordWindow(800_000)
				case "backlog":
					s.report.Mark -= 30_000
					s.report.HeldMS = 30
				}
				r.observe(s.now, &s.clock, s.report, true)
			}
			if r.target.bitrate >= 1_000_000 {
				t.Fatalf("small completions concealed %s: %+v", cause, r.target)
			}
		})
	}
}

func TestIdleFeedbackCannotEarnAProbe(t *testing.T) {
	r := newRateControl(profiles["fast"], 120)
	var s motionSample
	for range 10 {
		s.step(r, 10*time.Millisecond, 15, true)
	}
	r.target.bitrate = minVideoRate
	for i := 1; i <= 20; i++ {
		s.now += 50 * time.Millisecond
		s.report.HeldMS = i * 50
		if changed, _ := r.observe(s.now, &s.clock, s.report, true); changed {
			t.Fatal("a repeated report triggered a probe")
		}
	}
	s.report.HeldMS = 0
	if changed, _ := s.step(r, 10*time.Millisecond, 15, true); changed {
		t.Fatal("a long freeze counted as stable delivery")
	}
}

func TestDecoderOverloadReducesPixelsBeforeTouchingRate(t *testing.T) {
	r := newRateControl(profiles["fast"], 60)
	var s motionSample
	for i := 0; i < 12; i++ {
		s.step(r, 12*time.Millisecond, 6, true)
	}
	if r.target.bitrate != r.limit.bitrate || r.target.size != 800 || r.lastAdjustment != "decoder" {
		t.Fatalf("unexpected decoder pressure response %+v", r.target)
	}
}

func TestAdaptationUsesTheImageThatAndroidDelivered(t *testing.T) {
	r := newRateControl(profiles["balanced"], 60)
	var s motionSample
	s.clock.longEdge.Store(1024) // The encoder rejected 1600 and 1280.
	for i := 0; i < 12; i++ {
		s.step(r, 12*time.Millisecond, 6, true)
	}
	if r.target.size != 800 || r.limit.size != 1024 {
		t.Fatalf("unexpected reduction: %+v", r)
	}
	s.clock.longEdge.Store(800)
	for i := 0; i < 48; i++ {
		s.step(r, 12*time.Millisecond, 15, true)
	}
	if r.target.size != 1024 || r.changes != 2 {
		t.Fatalf("recovered past the actual encoder limit: %+v", r)
	}
}

func TestSmallDisplayDoesNotRestartOnCongestion(t *testing.T) {
	r := newRateControl(profiles["balanced"], 60)
	var s motionSample
	s.clock.longEdge.Store(600)
	s.step(r, 15*time.Millisecond, 15, true)
	for i := 0; i < 28; i++ {
		if _, resize := s.step(r, 240*time.Millisecond, 15, true); resize {
			t.Fatal("restarted a display already below the smallest target")
		}
	}
	if r.target.bitrate != minVideoRate {
		t.Fatal("small displays still need live rate control")
	}
}

func TestSevereQueueAfterMildCongestion(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	for i := 0; i < 4; i++ {
		s.step(r, 20*time.Millisecond, 15, false)
	}
	s.step(r, 80*time.Millisecond, 15, false)
	s.step(r, 95*time.Millisecond, 15, false)
	if s.clock.flush.Load() || r.target.bitrate >= r.limit.bitrate {
		t.Fatal("expected a live rate cut without replacing streams")
	}
	first := r.target
	_, resize := s.step(r, 205*time.Millisecond, 15, false)
	if !s.clock.flush.Swap(false) || r.target.bitrate >= first.bitrate || resize {
		t.Fatal("did not shed stale data while holding a finger down")
	}
	s.step(r, 210*time.Millisecond, 15, false)
	if s.clock.flush.Load() {
		t.Fatal("repeated the same emergency reset")
	}
}

func TestFailedRateProbeKeepsExistingReducedPicture(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	r.target = profile{size: 800, bitrate: 4_000_000}
	var s motionSample
	for i := 0; i < 4; i++ {
		s.step(r, 15*time.Millisecond, 15, true)
	}
	for i := 0; i < 3; i++ {
		s.step(r, 95*time.Millisecond, 15, true)
	}
	if r.target.bitrate > 3_000_000 || r.target.size != 800 {
		t.Fatalf("failed probe should cost bitrate only, got %+v", r.target)
	}
}

func TestConsecutiveDeliverySamplesInformResize(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var clock videoClock
	for i, lag := range []int{15, 15, 15, 40, 67, 95, 115} {
		now := time.Duration(i+1) * 125 * time.Millisecond
		clock.latest.Store(now.Microseconds())
		clock.frames.Add(8)
		total := int64(i+1) * 8
		changed, resize := r.observe(now, &clock, delivery{
			Mark: now.Microseconds() - int64(lag)*1000, RTT: 15,
			Bytes: int64(i+1) * 25000, Received: total, Drawn: total,
		}, true)
		if i < 5 && changed {
			t.Fatal("acted on one mild rise")
		}
		if i == 5 && (!changed || resize || r.target.bitrate != 1_500_000) {
			t.Fatalf("did not apply measured throughput before changing size: %+v", r.target)
		}
	}
	if r.target.size != 800 {
		t.Fatalf("new size does not reflect measured capacity: %+v", r.target)
	}
}

// A long pause advances media timestamps without delivering moving frames.
// Only count progress after the last report of an empty queue.
func TestSwipePressureAfterStillGap(t *testing.T) {
	for _, caughtUp := range []bool{false, true} {
		r := newRateControl(profiles["detail"], 120)
		r.target.bitrate = 15_000_000
		var src videoClock
		d := delivery{Mark: 1_000_000, Received: 1, Drawn: 1, Bytes: 15000, RTT: 18}
		src.latest.Store(d.Mark)
		src.frames.Store(1)
		r.observe(1018*time.Millisecond, &src, d, true)
		d.HeldMS = 400
		r.observe(1418*time.Millisecond, &src, d, true)
		step := func(now, mark, held, arrived int64) (bool, bool) {
			src.latest.Store(now*1000 - 1000)
			src.frames.Add(6)
			d.Mark, d.HeldMS = mark*1000, int(held)
			d.Received += arrived
			d.Drawn += arrived
			d.Bytes += arrived * 11000
			return r.observe(time.Duration(now)*time.Millisecond, &src, d, false)
		}
		if changed, _ := step(1468, 1000, 450, 0); changed {
			t.Fatal("a still picture triggered a cut")
		}
		if changed, _ := step(1518, 1440, 12, 1); changed {
			t.Fatal("a single late report triggered a cut")
		}
		if caughtUp {
			if changed, _ := step(1568, 1550, 0, 16); changed || src.flush.Load() {
				t.Fatal("a brief burst cost quality")
			}
		} else {
			changed, resize := step(1568, 1465, 0, 3)
			if !changed || resize || r.target.bitrate > 7_500_000 || !src.flush.Load() {
				t.Fatalf("missed resumed backlog: target=%+v delayed=%d", r.target, r.slow)
			}
		}
	}
}

// At 60 FPS, a 50 ms report may have drawn two frames or four as WebCodecs
// crosses the sampling boundary. Only a sustained deficit should cost pixels.
func TestDeliveryBurstAndAbruptCapacityDrop(t *testing.T) {
	r := newRateControl(profiles["balanced"], 60)
	var clock videoClock
	var d delivery
	step := func(lag int64, arrived int64, rendered int64) (bool, bool) {
		now := r.checked + 50*time.Millisecond
		clock.latest.Store(now.Microseconds())
		clock.frames.Add(3)
		d.Mark = now.Microseconds() - lag*1000
		d.RTT = 15
		d.Received += arrived
		d.Drawn += rendered
		d.Bytes += arrived * 8000
		return r.observe(now, &clock, d, false)
	}
	for i := 0; i < 60; i++ {
		if changed, _ := step(15, 3, 2+int64(i%2)*2); changed || r.decoderSince != 0 {
			t.Fatal("healthy decoder was penalized")
		}
	}
	if changed, _ := step(57, 1, 1); changed {
		t.Fatal("single noisy report caused a cut")
	}
	changed, resize := step(95, 1, 1)
	if !changed || resize || r.target.bitrate != 1_000_000 || !clock.flush.Load() {
		t.Fatalf("missed a sharp capacity drop: %+v", r.target)
	}
}

func TestFailedProbeHasCooldown(t *testing.T) {
	r := newRateControl(profiles["balanced"], 60)
	r.target.bitrate = 2_000_000
	var s motionSample
	for i := 0; i < 10; i++ {
		s.step(r, 15*time.Millisecond, 15, true)
	}
	if r.probeFrom != 2_000_000 || r.target.bitrate != 2_500_000 {
		t.Fatal("did not try available capacity")
	}
	for i := 0; i < 2; i++ {
		s.step(r, 60*time.Millisecond, 15, true)
	}
	if r.target.bitrate != 1_900_000 || s.clock.flush.Load() {
		t.Fatal("failed probe did not roll back smoothly")
	}
	for i := 0; i < 15; i++ {
		if changed, _ := s.step(r, 15*time.Millisecond, 15, true); changed {
			t.Fatal("repeated a failed probe during cooldown")
		}
	}
	if changed, _ := s.step(r, 15*time.Millisecond, 15, true); !changed || r.target.bitrate >= 2_500_000 {
		t.Fatal("did not resume with a smaller step")
	}
}

func TestFirstRateProbeAfterSharpCut(t *testing.T) {
	r := newRateControl(profiles["balanced"], 60)
	var s motionSample
	s.clock.audio = true
	for range 8 {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	if !r.early(s.now, &videoClock{audio: true}) || r.target.bitrate != 600_000 {
		t.Fatal("missing initial cut")
	}
	// Three payload windows suggest a 1.3 Mbps video budget on a
	// constrained link. Keep some headroom until sustained delivery.
	s.report.TransferBps = 2_000_000
	for range 5 {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	if r.target.bitrate != 950_000 {
		t.Fatalf("first recovery probe at %d", r.target.bitrate)
	}
}

func TestPayloadTransferRecoveryWithAudio(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	s.clock.audio = true
	for range 8 {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	if !r.early(s.now, &videoClock{audio: true}) || r.target.bitrate != 600_000 {
		t.Fatalf("missing room for audio: %+v", r.target)
	}
	s.report.TransferBps = 12_000_000
	for range 4 {
		if changed, _ := s.step(r, 15*time.Millisecond, 15, false); changed {
			t.Fatal("increased before a full second of healthy feedback")
		}
	}
	if changed, resize := s.step(r, 15*time.Millisecond, 15, false); !changed || resize || r.target.bitrate != 1_200_000 {
		t.Fatalf("expected one capped probe: %+v", r.target)
	}
	s.report.TransferBps = 3_000_000
	for range 4 {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	if r.target.bitrate != 2_100_000 || r.target.size != r.limit.size {
		t.Fatalf("probe did not account for audio: %+v", r.target)
	}
	for range 8 {
		if changed, _ := s.step(r, 15*time.Millisecond, 15, false); changed {
			t.Fatalf("probed too soon at estimated capacity: %+v", r.target)
		}
	}
	// An older successful transfer must not undo a new loss.
	s.report.TransferBps = 14_000_000
	s.clock.recordWindow(1_000_000)
	if changed, resize := s.step(r, 15*time.Millisecond, 15, false); !changed || resize || r.target.bitrate != 600_000 {
		t.Fatalf("loss did not win: %+v", r.target)
	}
	for range 6 {
		if changed, _ := s.step(r, 15*time.Millisecond, 15, false); changed {
			t.Fatal("a few quick transfers undid a window contraction")
		}
	}
	for range 8 {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	if r.target.bitrate < 1_200_000 {
		t.Fatal("stayed at the loss budget after recovery")
	}
}

func TestWindowContractionOnLoss(t *testing.T) {
	var path pathDelay
	now := time.Unix(10, 0)
	mark := func(dt time.Duration, window, lost uint64) uint32 {
		now = now.Add(dt)
		rate := path.afterLoss(now, quic.ConnectionStats{CongestionWindow: window, PacketsLost: lost, SmoothedRTT: 40 * time.Millisecond})
		path.last = now
		return rate
	}
	const tick = 10 * time.Millisecond
	if mark(tick, 40000, 2) != 0 || mark(tick, 40000, 3) != 0 || mark(tick, 28000, 2) != 0 {
		t.Fatal("startup, stable window or reclassified packet caused a cut")
	}
	if rate := mark(tick, 20000, 3); rate != 4_000_000 {
		t.Fatalf("estimate %d", rate)
	}
	if mark(200*time.Millisecond, 14000, 4) != 0 {
		t.Fatal("kept a stale window across an idle interval")
	}
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	s.step(r, 20*time.Millisecond, 15, true)
	s.clock.audio = true
	s.clock.recordWindow(6_000_000)
	s.clock.recordWindow(4_000_000)
	s.clock.recordWindow(5_000_000)
	changed, resize := s.step(r, 20*time.Millisecond, 15, false)
	if !changed || resize || r.target.bitrate != 3_300_000 || r.fps != 120 || r.target.size != 1600 || s.clock.flush.Load() || r.lastAdjustment != "loss" {
		t.Fatalf("must change only bitrate, got %+v", r)
	}
	if s.clock.windowRate.Load() != 0 {
		t.Fatal("window estimate survived the report")
	}
	s.clock.recordWindow(16_000_000)
	if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
		t.Fatal("a window estimate may not grant more bandwidth")
	}
	// A contraction can arrive just after the corresponding frame.
	s.clock.recordWindow(2_000_000)
	s.report.HeldMS = 50
	if changed, resize := r.observe(s.now+50*time.Millisecond, &s.clock, s.report, false); !changed || resize || r.target.bitrate != 1_100_000 {
		t.Fatalf("lost a second window cut between frames: %+v", r.target)
	}
}

func TestRepeatedWindowCutsLeaveRoomForRetransmission(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	s.clock.audio = true
	s.step(r, 20*time.Millisecond, 15, true)
	cut := func(rate uint32, want int) {
		t.Helper()
		s.clock.recordWindow(rate)
		changed, resize := s.step(r, 20*time.Millisecond, 15, false)
		if !changed || resize || r.target.bitrate != want || r.fps != 120 || s.clock.flush.Load() {
			t.Fatalf("window %d, want %d bps at 120 fps, got %+v", rate, want, r)
		}
	}
	cut(6_000_000, 5_100_000)
	cut(4_000_000, 2_500_000)
	for range 4 {
		s.step(r, 20*time.Millisecond, 15, false)
	}
	cut(2_000_000, 1_500_000)
}

func TestPathDelayDistinguishesBurstFromGrowingQueue(t *testing.T) {
	var p pathDelay
	now := time.Unix(1, 0)
	step := func(latest, smoothed int) bool {
		now = now.Add(16 * time.Millisecond)
		return p.sample(now, time.Duration(latest)*time.Millisecond, time.Duration(smoothed)*time.Millisecond)
	}
	for i := 0; i < 100; i++ {
		if step(48+i%8, 51) {
			t.Fatal("steady link raised an alert")
		}
	}
	if step(79, 52) || step(50, 51) || step(76, 55) {
		t.Fatal("isolated jitter or a repeated peak caused a cut")
	}
	if !step(94, 63) {
		t.Fatal("missed a rising queue")
	}
	if step(118, 76) {
		t.Fatal("one burst requested multiple key frames")
	}
	now = now.Add(time.Second)
	for i := 0; i < 40; i++ {
		if step(145, 140) {
			t.Fatal("the old path persisted after an idle period")
		}
	}
}

func TestPathRecheckAfterBrake(t *testing.T) {
	var p pathDelay
	now := time.Unix(1, 0)
	step := func(dt, latest, smooth int) bool {
		now = now.Add(time.Duration(dt) * time.Millisecond)
		return p.sample(now, time.Duration(latest)*time.Millisecond, time.Duration(smooth)*time.Millisecond)
	}
	for range 40 {
		step(16, 21, 22)
	}
	// While the writer paused, ACKs moved the average to within 10 ms
	// of the latest RTT. The second rise still needs a rate cut.
	if step(14, 33, 25) || !p.brake || !step(16, 46, 36) {
		t.Fatal("missed a queue that continued to grow while paused")
	}
	for range 100 {
		step(16, 21, 22)
	}
	if step(44, 60, 42) || step(16, 23, 31) {
		t.Fatal("a lone delayed write was treated as network congestion")
	}
}

func TestPathChecksForRecoveryWithinDrainBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			peak, next  int
			lost, later uint64
			cut         bool
			waitMS      int64
		}{
			{"delayed ACKs", 37, 11, 0, 0, false, 11},
			{"still growing", 37, 42, 0, 0, true, 11},
			{"brief large peak", 43, 13, 0, 0, false, 5},
			{"no new ACK", 37, 37, 0, 0, true, 11},
			{"loss during check", 37, 11, 0, 1, true, 11},
			{"new loss", 37, 11, 1, 1, true, 0},
			{"large queue", 52, 11, 0, 0, true, 0},
		} {
			var p pathDelay
			for range 70 {
				p.sample(time.Now(), 10*time.Millisecond, 10*time.Millisecond)
				time.Sleep(8 * time.Millisecond)
			}
			start := time.Now()
			p.stats = func() quic.ConnectionStats {
				latest, lost := tc.peak, tc.lost
				if time.Now().After(start) {
					latest, lost = tc.next, tc.later
				}
				return quic.ConnectionStats{LatestRTT: time.Duration(latest) * time.Millisecond, SmoothedRTT: 18 * time.Millisecond, PacketsLost: lost}
			}
			rising, _ := p.inspect(t.Context())
			wait := time.Since(start)
			if rising != tc.cut || p.quiet.After(time.Now()) != tc.cut || wait.Milliseconds() != tc.waitMS {
				t.Errorf("%s: cut=%v, waited %v, quiet until %v", tc.name, rising, wait, p.quiet)
			}
		}
	})
}

func TestLocalOverrunExcludesCaptureGapOnly(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	for range 6 {
		s.step(r, 18*time.Millisecond, 15, false)
	}
	s.now += 215 * time.Millisecond
	s.clock.frames.Add(26)
	s.clock.latest.Store(s.now.Microseconds())
	s.clock.queueStart.Store(s.now.Microseconds())
	s.clock.capturePeak.Store(210000)
	s.report.HeldMS = 215
	if changed, _ := r.observe(s.now, &s.clock, s.report, false); changed || !r.captureStall {
		t.Fatal("reduced bitrate due to the local gap")
	}
	s.clock.drop(1)
	if changed, _ := s.step(r, 18*time.Millisecond, 15, false); !changed {
		t.Fatal("a new loss still requires a rate cut")
	}
}

func TestLongerRouteDoesNotCollapseBitrate(t *testing.T) {
	// 60 fps on an unconstrained 4 Mbit/s stream. The frame path moves
	// before the independent 1 Hz control ping catches up.
	r := newRateControl(profiles["balanced"], 60)
	var clock videoClock
	var d delivery
	step := func(lag, rtt int) (bool, bool) {
		now := r.checked + 50*time.Millisecond
		clock.frames.Add(3)
		clock.latest.Store(now.Microseconds())
		d.Mark = now.Microseconds() - int64(lag)*1000
		d.RTT = rtt
		d.Bytes += 25000
		d.Received += 3
		d.Drawn += 3
		return r.observe(now, &clock, d, true)
	}
	for i := 0; i < 30; i++ {
		step(48, 48)
	}
	for _, lag := range []int{60, 74, 88, 101, 112} {
		step(lag, 48)
	}
	for i := 0; i < 14; i++ {
		step(112, 48)
	}
	for i := 0; i < 40; i++ {
		step(112, 112)
	}
	if r.target != r.limit || r.changes != 0 || r.base != 112*time.Millisecond {
		t.Fatalf("lost quality or missed route change: %+v", r)
	}
	clock.drops.Add(1)
	if changed, _ := step(140, 112); !changed || r.target.bitrate >= r.limit.bitrate {
		t.Fatal("a real loss after a route change must still cut the rate")
	}
}

func TestGradualLatencyChangeIsNotABurst(t *testing.T) {
	var path pathDelay
	now := time.Unix(1, 0)
	for i := 0; i < 60; i++ {
		now = now.Add(16 * time.Millisecond)
		path.sample(now, 48*time.Millisecond, 48*time.Millisecond)
	}
	for _, ms := range []int{52, 56, 60, 64, 68, 75, 78, 82, 86, 90, 94, 99, 104, 108, 112} {
		now = now.Add(16 * time.Millisecond)
		if path.sample(now, time.Duration(ms)*time.Millisecond, time.Duration(max(48, ms-16))*time.Millisecond) {
			t.Fatal("modest increase with jitter triggered the emergency path")
		}
	}
}

func TestPathPressureCutsOnlyRateAndCoalescesAcrossHops(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	if r.early(time.Second, &videoClock{}) {
		t.Fatal("no delivery history")
	}
	for i := 0; i < 6; i++ {
		s.step(r, 18*time.Millisecond, 15, false)
	}
	if !r.early(s.now, &videoClock{}) || r.target.bitrate != 1_000_000 || r.target.size != r.limit.size || s.clock.flush.Load() || r.lastAdjustment != "path" {
		t.Fatalf("expected a live rate cut: %+v", r.target)
	}
	if r.early(s.now+time.Millisecond, &videoClock{}) || r.changes != 1 {
		t.Fatal("same congestion reported from both hops")
	}
	for i := 0; i < 12; i++ {
		s.step(r, 18*time.Millisecond, 15, false)
	}
	if r.target.bitrate <= 1_000_000 {
		t.Fatal("clear link did not probe")
	}
	if !r.early(s.now+20*time.Millisecond, &videoClock{}) || r.target.bitrate != 950_000 || s.clock.flush.Load() {
		t.Fatalf("failed probe should return near the previous bitrate: %+v", r.target)
	}
	if r.early(s.now+time.Second, &videoClock{}) {
		t.Fatal("stale reading triggered a new cut")
	}
}

func TestSharpCutGetsTimeToReachTheBrowser(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	var s motionSample
	for range 8 {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	if !r.early(s.now, &videoClock{audio: true}) {
		t.Fatal("expected sharp cut")
	}
	// Reports for the old group keep arriving in a backed-up connection.
	// Restarting the surface would add another IDR to the same queue.
	for i := 1; i <= 11; i++ {
		s.now += 50 * time.Millisecond
		s.clock.frames.Add(6)
		s.clock.latest.Store(s.now.Microseconds())
		_, resize := r.observe(s.now, &s.clock, s.report, true)
		if resize != (i == 11) {
			t.Fatalf("resize at %d ms = %v", 50*i, resize)
		}
	}
}

// The iPhone changed orientation while MediaCodec was repeating a still
// picture at 10 Hz. The first report after the pause arrived just before
// the six queued pictures. No media, control or flight-window loss occurred.
func TestPausedReaderOnSparseFrames(t *testing.T) {
	for _, signal := range []string{"caught up", "still behind", "drop", "window", "motion"} {
		t.Run(signal, func(t *testing.T) {
			r := newRateControl(profiles["fast"], 120)
			var clock videoClock
			sample := delivery{Mark: 16_583_557, Received: 16, Drawn: 16, HeldMS: 43, RTT: 2}
			clock.frames.Store(16)
			clock.latest.Store(sample.Mark)
			r.observe(16_627_403*time.Microsecond, &clock, sample, true)
			clock.frames.Add(6)
			clock.latest.Store(17_191_179)
			sample.HeldMS = 753
			switch signal {
			case "drop":
				clock.drops.Add(1)
			case "window":
				clock.recordWindow(1_200_000)
			case "motion":
				clock.frames.Add(35)
			}
			changed, _ := r.observe(17_355_492*time.Microsecond, &clock, sample, true)
			if signal != "caught up" && signal != "still behind" {
				if !changed || r.target.bitrate >= r.limit.bitrate {
					t.Fatal("paused feedback masked a real constraint")
				}
				return
			}
			if changed || clock.flush.Load() {
				t.Fatal("cut the bitrate on a single stale report")
			}
			if signal == "caught up" {
				sample.Mark, sample.HeldMS, sample.Received, sample.Drawn = 17_191_179, 35, 22, 20
				sample.RTT = 227
			} else {
				clock.frames.Add(1)
				clock.latest.Store(17_381_000)
				sample.HeldMS += 50
			}
			changed, _ = r.observe(17_405_492*time.Microsecond, &clock, sample, true)
			if changed != (signal == "still behind") {
				t.Fatalf("wrong response to next delivery sample: %+v", r.target)
			}
		})
	}
}

func TestHealthyDeliveryDuringCaptureBacklog(t *testing.T) {
	r := newRateControl(profiles["fast"], 120)
	var s motionSample
	s.clock.audio = true
	for i := 0; i < 6; i++ {
		s.step(r, 18*time.Millisecond, 15, false)
	}
	s.clock.captureUS.Store(94_594)
	s.now += 45 * time.Millisecond
	s.clock.latest.Store(s.now.Microseconds())
	s.clock.frames.Add(1)
	s.report.Mark += 45_000
	s.report.Received += 3
	s.report.Drawn += 3
	s.report.Bytes += 9000
	r.observe(s.now, &s.clock, s.report, false)
	// A QUIC hint followed the last healthy report by 54 ms while
	// frames had already been delayed before their first media write.
	if r.early(s.now+54*time.Millisecond, &videoClock{audio: true}) || r.target != r.limit || r.flushed {
		t.Fatal("cut a healthy 3 Mbit/s path on a capture burst")
	}
	stale := *r
	if !stale.early(r.checked+150*time.Millisecond, &videoClock{audio: true}) {
		t.Fatal("stale delivery history suppressed a fresh signal")
	}
	s.step(r, 18*time.Millisecond, 15, false)
	steady := *r
	if !steady.early(s.now+20*time.Millisecond, &videoClock{audio: true}) {
		t.Fatal("a standing capture queue delayed an uplink response")
	}
	// While capture is still behind, a real bottleneck delivers just
	// 20 ms of media over two 50 ms reports. React during contact.
	for i := range 2 {
		s.now += 50 * time.Millisecond
		s.clock.latest.Store(s.now.Microseconds())
		s.clock.frames.Add(6)
		s.report.Mark += 10_000
		s.report.Received++
		s.report.Drawn++
		s.report.Bytes += 3000
		changed, resize := r.observe(s.now, &s.clock, s.report, false)
		if changed != (i == 1) || resize {
			t.Fatalf("wrong response to report %d: %+v", i, r.target)
		}
	}
	if !s.clock.flush.Load() || r.target.bitrate >= r.limit.bitrate || r.lastAdjustment != "delivery" {
		t.Fatal("capture delay masked a capacity drop")
	}
}

func TestCapturePressureSkipsTiersAfterRelease(t *testing.T) {
	r := newRateControl(profiles["fast"], 120)
	var s motionSample
	s.clock.longEdge.Store(1024)
	s.clock.captureUS.Store(220_000)
	for i := 0; i < 5; i++ {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, false); changed {
			t.Fatal("capture reset while dragging")
		}
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 640 {
		t.Fatalf("60 of 120 FPS should not require a stop at 800: %+v", r.target)
	}
	for i := 0; i < 10; i++ {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("sent another request before the first resize arrived")
		}
	}
	s.clock.longEdge.Store(640)
	for i := 0; i < 4; i++ {
		s.step(r, 20*time.Millisecond, 15, true)
	}
	if r.target.size != 512 || r.target.bitrate != r.limit.bitrate || s.clock.flush.Load() || r.lastAdjustment != "capture" {
		t.Fatalf("local encoder pressure looks like network loss: %+v", r)
	}
	s.clock.longEdge.Store(512)
	s.clock.captureUS.Store(5000)
	for s.now+250*time.Millisecond < r.tryLarger {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("grew before the codec had time to recover")
		}
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 640 || r.lastAdjustment != "recovery" {
		t.Fatalf("expected a single step on recovery: %+v", r.target)
	}
}

func TestUltraRecoversOneMildCaptureCutAfterNetworkReduction(t *testing.T) {
	r := newRateControl(profiles["detail"], 60)
	r.limit.size = 2400
	r.target = profile{1024, r.limit.bitrate}
	r.resized = time.Second
	s := motionSample{now: 2 * time.Second}
	pressure := func() time.Duration {
		t.Helper()
		s.clock.longEdge.Store(uint32(r.target.size))
		s.clock.captureUS.Store(90_000)
		for range 9 {
			if _, resize := s.step(r, 20*time.Millisecond, 15, true); resize {
				return r.tryLarger - s.now
			}
		}
		t.Fatal("no response to capture backlog")
		return 0
	}
	if wait := pressure(); wait != 5*time.Second || r.target != (profile{800, initialVideoRate}) {
		t.Fatalf("first mild cut: %v at %d", wait, r.target.size)
	}
	s.clock.longEdge.Store(800)
	s.clock.captureUS.Store(45_000)
	s.report.TransferBps = 36_000_000
	for s.now <= r.tryLarger {
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("spent native bitrate or retried while capture was still delayed")
		}
	}
	s.clock.captureUS.Store(8000)
	if _, resize := s.step(r, 20*time.Millisecond, 15, false); resize {
		t.Fatal("retried during a gesture")
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 1024 {
		t.Fatalf("wanted a single step up, got %+v", r.target)
	}
	if wait := pressure(); wait != 45*time.Second {
		t.Fatalf("repeated overload needs a longer cooldown, got %v", wait)
	}
}

func TestMildCaptureRetryCanBypassAnOverloadedTier(t *testing.T) {
	for _, tc := range []struct {
		initialFrames  uint64
		capacity, want int
	}{
		{30, 12_000_000, 2400},
		{15, 12_000_000, 1024},
		{30, 8_000_000, 1024},
	} {
		r := newRateControl(profiles["detail"], 120)
		var s motionSample
		step := func(frames uint64, idle bool) bool {
			s.clock.frames.Add(frames - 15)
			s.report.Received += int64(frames - 15)
			_, resize := s.step(r, 18*time.Millisecond, int64(frames), idle)
			return resize
		}
		s.clock.longEdge.Store(2400)
		for range 8 {
			step(tc.initialFrames, true)
		}
		// Reproduce a reduction from a full-size stream after a network
		// stall. The smaller surface queues despite maintaining 108 FPS.
		r.limit.size, r.target.size, r.target.bitrate, r.resized = 2400, 1024, initialVideoRate, s.now
		s.clock.longEdge.Store(1024)
		s.clock.captureUS.Store(168_000)
		for range 6 {
			if step(27, true) {
				break
			}
		}
		if r.target.size != 800 || r.tryLarger-s.now != 5*time.Second {
			t.Fatalf("expected mild retry, got %+v", r.target)
		}
		s.clock.longEdge.Store(800)
		s.clock.captureUS.Store(8_000)
		s.report.TransferBps = tc.capacity
		for range 22 {
			if step(30, false) {
				t.Fatal("resized under an active finger")
			}
		}
		if !step(30, true) || r.target.size != tc.want || r.provenEdge != 0 {
			t.Errorf("%+v: got %+v, evidence edge %d", tc, r.target, r.provenEdge)
		}
	}
}

func TestUltraReducedCaptureRetryNeedsThroughputAndBoundedQueue(t *testing.T) {
	for _, tc := range []struct {
		frames  uint64
		delayUS int64
		wait    time.Duration
	}{
		{27, 168_000, 5 * time.Second}, // 108 FPS with one transient queue
		{26, 168_000, 45 * time.Second},
		{27, 250_000, 45 * time.Second},
	} {
		r := newRateControl(profiles["detail"], 120)
		r.limit.size, r.target.size, r.resized = 2400, 1024, time.Second
		s := motionSample{now: 2 * time.Second}
		s.clock.longEdge.Store(1024)
		s.clock.captureUS.Store(tc.delayUS)
		for range 4 {
			s.clock.frames.Add(tc.frames - 15)
			s.report.Received += int64(tc.frames) - 15
			if _, resized := s.step(r, 20*time.Millisecond, int64(tc.frames), true); resized {
				break
			}
		}
		if r.tryLarger-s.now != tc.wait || r.target.size != 800 {
			t.Fatalf("%+v got wait %v at %d", tc, r.tryLarger-s.now, r.target.size)
		}
	}
}

func TestSevereCapturePressureSkipsOneMoreReset(t *testing.T) {
	for _, tc := range []struct {
		fps, frames, delayMS, edge int
	}{
		{120, 1, 400, 512}, // 20 FPS at 1024 cannot sustain 120 even at 512.
		{60, 1, 400, 640},  // A 60 FPS target leaves more room for detail.
		{120, 2, 400, 640}, // Enough throughput to try 640 first.
		{120, 1, 180, 640}, // Less urgent backlog.
	} {
		r := newRateControl(profiles["fast"], tc.fps)
		clock := &videoClock{}
		clock.longEdge.Store(1024)
		clock.captureUS.Store(int64(tc.delayMS * 1000))
		for i := 1; i <= 12; i++ {
			now := time.Duration(i) * 50 * time.Millisecond
			mark := now.Microseconds()
			clock.latest.Store(mark)
			frames := int64(clock.frames.Add(uint64(tc.frames)))
			d := delivery{Mark: mark - 15000, Received: frames, Drawn: frames, RTT: 15}
			_, resized := r.observe(now, clock, d, i == 12)
			if resized != (i == 12) {
				t.Fatalf("unexpected resize for %+v at sample %d", tc, i)
			}
		}
		if r.target.size != tc.edge || r.target.bitrate != r.limit.bitrate || r.lastAdjustment != "capture" {
			t.Fatalf("wrong response to %+v: %+v", tc, r.target)
		}
	}
}

func TestGrowingCaptureQueue(t *testing.T) {
	r := newRateControl(profiles["fast"], 120)
	r.target.size = 800
	var c videoClock
	c.longEdge.Store(800)
	// The encoder is producing 40 FPS and falling a quarter second
	// behind. Act at the first severe report after 300 ms of pressure.
	for i, delay := range []int64{40, 75, 90, 135, 165, 175, 200, 240, 285} {
		now := time.Duration(i+1) * 50 * time.Millisecond
		c.latest.Store(now.Microseconds())
		c.captureUS.Store(delay * 1000)
		frames := int64(c.frames.Add(2))
		d := delivery{Mark: now.Microseconds() - 2000, Received: frames, Drawn: frames, RTT: 2}
		_, resized := r.observe(now, &c, d, true)
		if resized != (delay == 285) {
			t.Fatalf("unexpected resize=%v at %d ms of delay", resized, delay)
		}
	}
	if r.target.size != 512 || r.target.bitrate != r.limit.bitrate || r.lastAdjustment != "capture" {
		t.Fatalf("unnecessary extra resize or bitrate cut: %+v", r.target)
	}
}

func TestUltraCaptureQueueDuringDrag(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.target = r.limit
	var s motionSample
	s.clock.longEdge.Store(2400)
	s.report.TransferBps = 48_000_000
	s.step(r, 18*time.Millisecond, 15, false)
	for i := range 32 {
		s.now += 50 * time.Millisecond
		s.clock.latest.Store(s.now.Microseconds())
		s.clock.frames.Add(6)
		s.clock.captureUS.Store(82_000)
		s.report.Mark = (s.now - 18*time.Millisecond).Microseconds()
		s.report.Received += 6
		s.report.Drawn += 6
		s.report.Bytes += 120_000
		changed, resize := r.observe(s.now, &s.clock, s.report, false)
		if changed != (i == 4) || resize || s.clock.flush.Load() {
			t.Fatalf("unexpected adjustment at %d: %+v", i, r.target)
		}
	}
	if r.lastAdjustment != "capture" || r.target.bitrate != 22_500_000 || r.fps != 120 {
		t.Fatalf("failed to shed capture work in place: %+v", r.target)
	}
	s.clock.captureUS.Store(12_000)
	if changed, resize := s.step(r, 18*time.Millisecond, 15, false); !changed || resize || r.target.bitrate <= 22_500_000 {
		t.Fatal("did not recover on a clear measured path")
	}
}

func TestCapturePressureWaitsOutShortQueues(t *testing.T) {
	r := newRateControl(profiles["fast"], 60)
	var s motionSample
	for _, wait := range []int64{90, 90, 110, 120, 95, 10, 100, 100, 100, 100, 100, 100} {
		s.clock.captureUS.Store(wait * 1000)
		if changed, _ := s.step(r, 20*time.Millisecond, 15, true); changed {
			t.Fatal("transient encoder delay reduced the picture")
		}
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 800 {
		t.Fatalf("ignored sustained delay: %+v", r.target)
	}
}

func TestPauseBeforeCommittingToALowerRate(t *testing.T) {
	var p pathDelay
	now := time.Unix(1, 0)
	sample := func(dt, rtt, smooth int) bool {
		now = now.Add(time.Duration(dt) * time.Millisecond)
		return p.sample(now, time.Duration(rtt)*time.Millisecond, time.Duration(smooth)*time.Millisecond)
	}
	for i := 0; i < 100; i++ {
		if sample(8, 18, 18) || p.brake {
			t.Fatal("steady path was throttled")
		}
	}
	if sample(8, 28, 21) || !p.brake {
		t.Fatal("one rise should only pause video briefly")
	}
	if sample(16, 19, 19) || p.brake {
		t.Fatal("a recovered spike changed the rate")
	}
	if sample(8, 33, 22) || !p.brake {
		t.Fatal("missed early rise")
	}
	if !sample(16, 45, 29) || p.brake {
		t.Fatal("continued growth should lower the rate")
	}
}

func TestAbruptDropDuringFullSpeedProbe(t *testing.T) {
	r := newRateControl(profiles["balanced"], 120)
	r.target.bitrate = 2_400_000
	var s motionSample
	for i := 0; i < 10; i++ {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	if r.target.bitrate != 3_000_000 || !r.early(s.now+40*time.Millisecond, &videoClock{}) || r.target.bitrate != minVideoRate {
		t.Fatalf("sharp drop during a full probe was ignored: %+v", r.target)
	}
}

func TestSecondDropAfterCeilingRecovery(t *testing.T) {
	r := newRateControl(profiles["balanced"], 60)
	r.target.bitrate = 3_600_000
	var s motionSample
	for i := 0; i < 15; i++ {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	// The last increase held for a complete probe interval. Returning
	// just below the old target now would still saturate the new link.
	if r.target.bitrate != 4_000_000 || !r.early(s.now, &videoClock{}) || r.target.bitrate != 1_000_000 {
		t.Fatalf("mistook a second bandwidth drop for a failed probe: %+v", r.target)
	}
	if s.clock.flush.Load() || r.target.size != r.limit.size {
		t.Fatal("an early hint alone should keep the picture")
	}
}

func TestStallDuringProbeRollback(t *testing.T) {
	r := newRateControl(profiles["balanced"], 60)
	r.target.bitrate = 3_600_000
	var s motionSample
	s.step(r, 15*time.Millisecond, 15, false)
	r.probeLimit = 4_000_000
	for i := 1; i < 10; i++ {
		s.step(r, 15*time.Millisecond, 15, false)
	}
	if !r.early(s.now, &videoClock{}) || r.target.bitrate != 3_420_000 {
		t.Fatal("expected one small rollback")
	}
	// Only one frame per report gets through even after the rollback.
	for i := 0; i < 2; i++ {
		s.now += 55 * time.Millisecond
		s.clock.latest.Store(s.now.Microseconds())
		s.clock.frames.Add(3)
		s.report.Mark += 16000
		s.report.Received++
		s.report.Drawn++
		s.report.Bytes += 2700
		r.observe(s.now, &s.clock, s.report, false)
	}
	if r.target.bitrate > 1_000_000 || !s.clock.flush.Load() || r.target.size != r.limit.size {
		t.Fatalf("cooldown hid a stalled link: %+v", r.target)
	}
}

func TestMissedWriteDuringRollbackReducesTheRepairKey(t *testing.T) {
	for _, test := range []struct {
		lost     bool
		received int64
		cut      bool
	}{
		{true, 1, true},
		{false, 1, false},
		{true, 5, false},
	} {
		r := newRateControl(profiles["detail"], 120)
		r.target.bitrate = 30_000_000
		var s motionSample
		s.clock.audio = true
		s.step(r, 16*time.Millisecond, 15, true)
		r.probeFrom, r.probeLimit, r.changed = 28_500_000, 30_000_000, s.now
		if !r.early(s.now, &s.clock) || r.flushed {
			t.Fatal("expected an in-place rollback")
		}
		prior := r.target.bitrate
		if test.lost {
			s.clock.drop(1)
		}
		s.now += 66 * time.Millisecond
		s.clock.latest.Store(s.now.Microseconds())
		s.clock.frames.Add(6)
		s.report.Mark += 8000
		s.report.Received += test.received
		s.report.Drawn += test.received
		s.report.Bytes += 34320 * test.received
		changed, resize := r.observe(s.now, &s.clock, s.report, false)
		want := prior
		if test.cut {
			want = 3_020_000 // 4.16 Mbps delivered, less 20% and the audio reserve.
		}
		if resize || changed != test.cut || s.clock.flush.Load() != test.cut || r.target.bitrate != want {
			t.Errorf("lost=%v received=%d: got %+v, flush=%v, want %d", test.lost, test.received, r.target, s.clock.flush.Load(), want)
		}
	}
}

func TestFreezeDuringProbeRollback(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.target.bitrate = 24_000_000
	var s motionSample
	s.step(r, 15*time.Millisecond, 15, false)
	r.probeFrom, r.probeLimit, r.changed = 22_000_000, 24_000_000, s.now
	if !r.early(s.now, &s.clock) || r.flushed {
		t.Fatal("expected a rate-only rollback")
	}
	// No frame completes after the rollback. A stationary picture
	// alone must not break prediction.
	for i := 1; i <= 3; i++ {
		s.now += 50 * time.Millisecond
		s.report.HeldMS += 50
		s.report.TransferBps = 2_500_000
		s.clock.audio = true
		if i > 1 {
			s.clock.latest.Store(s.now.Microseconds())
			s.clock.frames.Add(6)
		}
		r.observe(s.now, &s.clock, s.report, false)
		if i < 3 && s.clock.flush.Load() {
			t.Fatal("cut before two consecutive reports with new source frames")
		}
	}
	if r.target.bitrate != 1_700_000 || !s.clock.flush.Load() || r.target.size != r.limit.size {
		t.Fatalf("stuck on a pre-rollback picture: %+v", r.target)
	}
}

func TestPartialDeliveryDuringContinuedMotion(t *testing.T) {
	for _, partial := range []int{0, 1_500_000, 12_000_000} {
		r := newRateControl(profiles["detail"], 120)
		r.target.bitrate = 24_000_000
		var s motionSample
		s.step(r, 15*time.Millisecond, 15, true)
		s.clock.audio = true
		for i := 1; i <= 2; i++ {
			s.now += 55 * time.Millisecond
			s.clock.latest.Store(s.now.Microseconds())
			s.clock.frames.Add(6)
			s.report.HeldMS += 55
			s.report.TransferBps = partial
			r.observe(s.now, &s.clock, s.report, true)
			want := 24_000_000
			if i == 2 && partial == 1_500_000 {
				want = 900_000 // 80% of partial throughput less the audio reserve.
			}
			if r.target.bitrate != want || s.clock.flush.Load() != (want == 900_000) {
				t.Errorf("report %d, partial %d: got %d flush=%v, want %d", i, partial, r.target.bitrate, s.clock.flush.Load(), want)
			}
		}
	}
}

func TestRecoveryOnAConfirmedStillScreen(t *testing.T) {
	r := newRateControl(profiles["fast"], 120)
	r.target.size, r.resized, r.tryLarger = 512, 2*time.Second, 47*time.Second
	s := &videoClock{}
	s.longEdge.Store(512)
	s.latest.Store(4_000_000)
	r.previous = delivery{Mark: 4_000_000, HeldMS: 1000}
	now := 48 * time.Second
	if r.recoverStill(now-2*time.Second, s, 4_000_000) {
		t.Fatal("resized before encoder recovery deadline")
	}
	if r.recoverStill(now, s, 0) || r.recoverStill(now, s, 3_999_999) {
		t.Fatal("resized while the viewer was interacting or still waiting for a draw")
	}
	s.hideAt.Store(-1)
	if r.recoverStill(now, s, 4_000_000) {
		t.Fatal("resized in background")
	}
	s.hideAt.Store(0)
	r.previous.Mark--
	if r.recoverStill(now, s, 4_000_000) {
		t.Fatal("resized while a newer frame was in transit")
	}
	r.previous.Mark++
	r.target.bitrate /= 2
	if r.recoverStill(now, s, 4_000_000) {
		t.Fatal("increased surface on a rate-limited link")
	}
	r.target.bitrate = r.limit.bitrate
	if !r.recoverStill(now, s, 4_000_000) || r.target.size != 640 || r.lastAdjustment != "recovery" {
		t.Fatalf("did not increase one tier on a still page: %+v", r)
	}
	if r.recoverStill(now+6*time.Second, s, 4_000_000) {
		t.Fatal("retried a surface the encoder never delivered")
	}
}

// Switching the preset must not undo measured pressure on the same link
// or force a struggling encoder to retry a larger surface immediately.
func TestLowerPresetRetainsEncoderCooldown(t *testing.T) {
	for _, size := range []int{1024, 1280} {
		r := newRateControl(profiles["balanced"], 120)
		r.target.size, r.resized, r.tryLarger = size, 2*time.Second, 47*time.Second
		r.preset(profiles["fast"], 3*time.Second)
		if r.target.size != 1024 {
			t.Fatal("lower ceiling did not apply")
		}
		_, resize := r.preset(profiles["detail"], 4*time.Second)
		if resize || r.target.size != 1024 || r.tryLarger != 47*time.Second || r.resized == 0 {
			t.Fatalf("jumped back to a larger surface after %d → 1024: %+v", size, r)
		}
	}
}

func TestPresetRespectsPressure(t *testing.T) {
	r := newRateControl(profiles["fast"], 120)
	r.target.size, r.resized, r.tryLarger = 512, 2*time.Second, 47*time.Second
	if changed, resize := r.preset(profiles["balanced"], 4*time.Second); !changed || resize || r.target != (profile{512, 6_000_000}) || r.tryLarger != 47*time.Second {
		t.Fatalf("restarted a constrained encoder: %+v", r)
	}
	var s motionSample
	s.now = 4 * time.Second
	s.clock.longEdge.Store(512)
	for s.now+250*time.Millisecond < r.tryLarger {
		if _, resize := s.step(r, 20*time.Millisecond, 15, true); resize {
			t.Fatal("ignored capture hold")
		}
	}
	if _, resize := s.step(r, 20*time.Millisecond, 15, true); !resize || r.target.size != 640 || r.limit.size != 1600 {
		t.Fatalf("did not resume toward new preset: %+v", r)
	}

	r = newRateControl(profiles["balanced"], 60)
	r.target.bitrate = 900_000
	if changed, _ := r.preset(profiles["detail"], time.Second); changed || r.target != (profile{1600, 900_000}) || r.limit != profiles["detail"] {
		t.Fatalf("cleared a measured path limit: %+v", r)
	}
	if changed, resize := r.preset(profiles["fast"], 2*time.Second); !changed || !resize || r.target != (profile{1024, 900_000}) {
		t.Fatalf("missed a lower ceiling: %+v", r)
	}
	r = newRateControl(profiles["fast"], 120)
	if changed, resize := r.preset(profiles["detail"], time.Second); !changed || !resize || r.target != (profile{3200, 6_000_000}) || r.limit.bitrate != 30_000_000 || r.lastAdjustment != "preset" || r.changes != 1 {
		t.Fatalf("live upgrade bypassed the bounded start: %+v", r)
	}
}

func TestFirstFramesAfterStillPicture(t *testing.T) {
	// The device repeated the last picture, then produced no more frames
	// for 700 ms. The browser sends a report just before the swipe arrives.
	for _, blocked := range []bool{false, true} {
		r := newRateControl(profiles["detail"], 120)
		var clock videoClock
		clock.latest.Store(900_000)
		clock.frames.Store(11)
		d := delivery{Mark: 900_000, Received: 11, Drawn: 11, RTT: 18}
		for ms := 0; ms <= 650; ms += 50 {
			d.HeldMS = ms
			r.observe(time.Duration(918+ms)*time.Millisecond, &clock, d, true)
		}
		for ms := 700; ms <= 1000; ms += 50 {
			clock.frames.Add(6)
			clock.latest.Store(int64(900+ms) * 1000)
			d.HeldMS = ms
			if !blocked && ms > 700 {
				d.Mark = clock.latest.Load()
				d.HeldMS = 0
				d.Received = int64(clock.frames.Load())
				d.Drawn = d.Received
			}
			changed, resize := r.observe(time.Duration(918+ms)*time.Millisecond, &clock, d, false)
			if resize || (changed || clock.flush.Load()) && (ms <= 800 || !blocked) {
				t.Fatalf("charged time on the still screen to new frames at %d ms: %+v", ms, r.target)
			}
		}
		if blocked && r.target.bitrate >= 6_000_000 {
			t.Fatal("did not detect a real stall after resuming")
		}
	}
}

func TestLossReportsFromOneFlight(t *testing.T) {
	for _, progress := range []bool{true, false} {
		r := newRateControl(profiles["detail"], 120)
		var s motionSample
		s.step(r, 20*time.Millisecond, 15, true)
		s.clock.recordWindow(5_000_000)
		s.step(r, 20*time.Millisecond, 15, false)
		if r.target.bitrate != 4_500_000 {
			t.Fatalf("first loss was ignored: %+v", r.target)
		}
		for i := 1; i <= 3; i++ {
			s.now += 50 * time.Millisecond
			if progress {
				s.clock.latest.Store(s.now.Microseconds())
				s.clock.frames.Add(6)
				s.report.Mark += 50_000
				s.report.Received += 6
				s.report.Drawn += 6
			} else {
				s.report.HeldMS += 50
			}
			s.clock.recordWindow(2_000_000)
			changed, resize := r.observe(s.now, &s.clock, s.report, false)
			if resize || s.clock.flush.Load() {
				t.Fatal("a window update broke prediction")
			}
			if i == 1 || i == 2 && !progress {
				if changed || r.target.bitrate != 4_500_000 {
					t.Fatal("charged the same loss twice")
				}
				continue
			}
			if !changed || r.target.bitrate != 1_400_000 {
				t.Fatal("missed continued loss after a new frame or the bounded wait")
			}
			break
		}
	}
}

func TestMotionDemandNeedsDeliveryPressure(t *testing.T) {
	for _, tc := range []struct {
		preset       string
		delta        uint64
		lag, backlog int64
		transferBps  int
		want         int
	}{
		{"detail", 90000, 15, 15, 14_000_000, 4_200_000},
		{"detail", 90000, 15, 0, 14_000_000, 6_000_000},
		{"detail", 90000, 15, 7, 14_000_000, 6_000_000},
		{"detail", 90000, 15, 15, 16_000_000, 6_000_000},
		{"detail", 90000, 17, 17, 16_000_000, 4_200_000},
		{"detail", 90000, 0, 0, 14_000_000, 6_000_000},
		{"detail", 90000, 15, 15, 24_000_000, 6_000_000},
		{"detail", 0, 15, 15, 14_000_000, 6_000_000},
		{"balanced", 90000, 15, 15, 14_000_000, 6_000_000},
	} {
		r := newRateControl(profiles[tc.preset], 120)
		var src videoClock
		for i := int64(0); i <= 2; i++ {
			now := time.Duration(600+50*i) * time.Millisecond
			src.latest.Store(now.Microseconds())
			src.frames.Add(6)
			d := delivery{Mark: now.Microseconds() - 20_000, Received: 6 * (1 + i), Drawn: 6 * (1 + i), RTT: 20}
			if i == 0 {
				d.TransferBps = tc.transferBps
			} else {
				d.Mark -= tc.lag * 1000
				src.latest.Store(now.Microseconds() - (tc.lag-tc.backlog)*1000)
				src.deltaBytes.Add(tc.delta)
			}
			changed, resize := r.observe(now, &src, d, false)
			if resize || i < 2 && changed || src.flush.Load() {
				t.Fatalf("unexpected reset or early cut for %+v", tc)
			}
		}
		if r.target.bitrate != tc.want || tc.want < initialVideoRate && r.lastAdjustment != "burst" {
			t.Fatalf("%+v got %d", tc, r.target.bitrate)
		}
	}
}

func TestPressureAtNativeKeyKeepsPrediction(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var s motionSample
	for range 6 {
		s.step(r, 18*time.Millisecond, 15, false)
	}
	s.clock.keyAt.Store(s.now.Microseconds())
	if !r.early(s.now+25*time.Millisecond, &s.clock) || r.target.bitrate != 4_200_000 || r.flushed {
		t.Fatalf("isolated key caused a deep cut: %+v", r.target)
	}
	if r.early(s.now+50*time.Millisecond, &s.clock) {
		t.Fatal("duplicate pressure after a key")
	}
}

func TestLargeRepeatBeforeSwipe(t *testing.T) {
	for _, tc := range []struct {
		bytes       uint32
		transferBps int
		held        bool
		want        int
	}{
		{14000, 0, false, 3_000_000},
		{14000, 16_000_000, false, 4_000_000},
		{14000, 38_000_000, false, initialVideoRate},
		{5000, 16_000_000, false, initialVideoRate},
		{14000, 16_000_000, true, initialVideoRate},
	} {
		r := newRateControl(profiles["detail"], 120)
		var s motionSample
		s.now = 600 * time.Millisecond
		s.step(r, 20*time.Millisecond, 15, true)
		s.clock.repeatBytes.Store(tc.bytes)
		s.clock.latest.Store(900_000)
		s.clock.frames.Add(1)
		d := delivery{Mark: 900_000, Received: 16, Drawn: 16, Bytes: 110000, RTT: 20, TransferBps: tc.transferBps}
		_, resize := r.observe(920*time.Millisecond, &s.clock, d, !tc.held)
		if resize || r.target.bitrate != tc.want || s.clock.flush.Load() || tc.want < initialVideoRate && r.lastAdjustment != "still" {
			t.Fatalf("%+v got %+v", tc, r.target)
		}
	}
}

func TestUltraCanRecoverDuringLowFrameRateMotion(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	var src videoClock
	src.repeatBytes.Store(1500)
	step := func(ms int) {
		now := time.Duration(ms) * time.Millisecond
		src.latest.Store(now.Microseconds() - 18_000)
		frames := src.frames.Add(1)
		r.observe(now, &src, delivery{Mark: src.latest.Load(), RTT: 18, Received: int64(frames), Drawn: int64(frames), TransferBps: 18_000_000}, true)
	}
	for ms := 100; ms <= 3000; ms += 100 {
		step(ms)
	}
	if r.target.bitrate != initialVideoRate {
		t.Fatal("stationary repeats raised the bitrate")
	}
	src.repeatBytes.Store(0)
	for ms := 3050; ms <= 4550; ms += 50 {
		step(ms)
	}
	if r.target.bitrate <= initialVideoRate {
		t.Fatal("real 20 FPS motion mistaken for stationary repeats")
	}
}

func TestUltraRepeatHeadroom(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.target.bitrate = 10_000_000
	r.transferRate = 16_000_000
	// 8000 bytes takes exactly 4 ms. At 10 Mbps one 120 Hz frame
	// fits 10416 whole bytes. Only large repeats cut below startup.
	for _, tc := range []struct {
		bytes uint32
		want  int
	}{
		{0, 10_000_000},
		{8000, 10_000_000},
		{10416, 10_000_000},
		{10417, initialVideoRate},
		{18000, 4_000_000},
	} {
		if got := r.afterRepeats(time.Second, tc.bytes); got != tc.want {
			t.Fatalf("%d byte repeats: got %d, want %d", tc.bytes, got, tc.want)
		}
	}
	r.transferRate = 15_000_000
	if r.afterRepeats(time.Second, 10000) != r.target.bitrate {
		t.Fatal("a normal repeat should retain the boost with 50% headroom")
	}
	r.fps = 60
	if r.afterRepeats(time.Second, 10000) != initialVideoRate {
		t.Fatal("low cadence allowed a double frame budget")
	}
	r.fps, r.transferRate = 120, 14_999_999
	if r.afterRepeats(time.Second, 10000) != initialVideoRate {
		t.Fatal("compressed path kept a boost without enough headroom")
	}
	r.transferRate = 0
	if r.afterRepeats(time.Second, 10000) != r.target.bitrate {
		t.Fatal("ordinary repeats without a path estimate should leave a boost intact")
	}
}

func TestMotionReservationAtFirstContact(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.target.bitrate = 26_000_000
	var s motionSample
	s.clock.audio = true
	s.clock.longEdge.Store(2400)
	s.now = time.Second
	step := func(count uint64, bytes uint64, idle bool) {
		s.now += 50 * time.Millisecond
		s.clock.frames.Add(count)
		s.clock.deltaBytes.Add(bytes)
		s.clock.latest.Store(s.now.Microseconds())
		s.report.Mark = (s.now - 20*time.Millisecond).Microseconds()
		s.report.Bytes += int64(bytes)
		s.report.Received += int64(count)
		s.report.Drawn += int64(count)
		s.report.TransferBps = 32_000_000
		if _, resize := r.observe(s.now, &s.clock, s.report, idle); resize || s.clock.flush.Load() {
			t.Fatal("contact must keep the surface and prediction chain")
		}
	}
	for range 3 {
		step(3, 158000, true)
	}
	if !r.startMotion(s.now, &s.clock) || r.target.bitrate != 16_000_000 || r.lastAdjustment != "contact" {
		t.Fatalf("60 FPS above available 120 FPS budget: %+v", r.target)
	}
	for i := 1; i <= 4; i++ {
		step(3, 95000, false)
		if i < 4 && r.target.bitrate != 16_000_000 {
			t.Fatal("released the bitrate reserve during the initial burst")
		}
	}
	if r.target.bitrate != 23_700_000 || r.lastAdjustment != "recovery" {
		t.Fatalf("expected measured recovery with room for audio: %+v", r.target)
	}
	for range 12 {
		step(3, 145000, true)
	}
	if r.startMotion(s.now, &s.clock) {
		t.Fatal("kept cutting a constant 60 FPS video")
	}
	step(6, 145000, false)
	step(3, 145000, true)
	if r.startMotion(s.now, &s.clock) {
		t.Fatal("a batch of buffered frames must not rearm motion detection")
	}
	s.clock.fastAt.Store(s.now.Microseconds())
	r.changed = s.now // an upward probe must not block a fresh press
	if !r.startMotion(s.now, &s.clock) {
		t.Fatal("did not rearm after the source reached 120 FPS")
	}
	reserve := r.target
	s.clock.fastAt.Store(s.now.Microseconds() + 1)
	for range 4 {
		// 18.88 Mbps over 50 ms, but 28.32 Mbps at full cadence.
		step(4, 118000, false)
	}
	if r.target != reserve {
		t.Fatal("sparse feedback released the reserve while pictures were still too large")
	}
	step(6, 95000, false)
	if r.target.bitrate <= reserve.bitrate || r.lastAdjustment != "recovery" {
		t.Fatal("failed to restore quality once pictures fit at 120 FPS")
	}
}

func TestMotionReservationYieldsToPathWarning(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.target.bitrate = 24_000_000
	r.checked = time.Second
	r.previous = delivery{Mark: 980_000, TransferBps: 32_000_000}
	src := &videoClock{audio: true}
	r.trackMotion(50*time.Millisecond, 3, 150_000, true)
	if !r.startMotion(time.Second, src) || r.target.bitrate != 16_000_000 {
		t.Fatal("expected temporary headroom at first contact")
	}
	if !r.early(time.Second+50*time.Millisecond, src) {
		t.Fatal("temporary headroom masked the first path warning")
	}
	if r.lastAdjustment != "path" || !r.flushed || r.target.bitrate != 3_300_000 {
		t.Fatalf("expected one repair from the pre-contact budget, got %+v", r)
	}
	if r.early(time.Second+75*time.Millisecond, src) {
		t.Fatal("a duplicate warning cut the repair budget twice")
	}
}

func TestMotionReservationRequiresDemand(t *testing.T) {
	for _, tc := range []struct {
		name          string
		fps, capacity int
		frames, bytes uint64
		age           time.Duration
	}{
		{"60 FPS ceiling", 60, 32_000_000, 3, 150000, 0},
		{"already fast", 120, 32_000_000, 6, 150000, 0},
		{"spare bandwidth", 120, 44_000_000, 3, 120000, 0},
		{"measurement ceiling", 120, maxWindowRate, 3, 180000, 0},
		{"stale", 120, 32_000_000, 3, 150000, 150 * time.Millisecond},
	} {
		r := newRateControl(profiles["detail"], tc.fps)
		r.target.bitrate = 20_000_000
		r.checked = time.Second
		r.previous.TransferBps = tc.capacity
		r.trackMotion(50*time.Millisecond, tc.frames, tc.bytes, true)
		if r.startMotion(r.checked+tc.age, &videoClock{}) {
			t.Errorf("%s should retain the current quality", tc.name)
		}
	}
}

func TestUltraFirstQualityStep(t *testing.T) {
	r := newRateControl(profiles["detail"], 120)
	r.stable = time.Second
	now := r.stable + probeInterval/2
	const capacity = 2 * initialVideoRate
	if r.increase(now-time.Millisecond, capacity, false, false) != initialVideoRate ||
		r.increase(now, capacity-1, false, false) != initialVideoRate ||
		r.increase(now, capacity, false, true) != initialVideoRate {
		t.Fatal("unproven or held path spent the initial reserve")
	}
	if next := r.increase(now, capacity, false, false); next != 8_000_000 || r.probeFrom != initialVideoRate {
		t.Fatalf("first step did not retain rollback rate, got %d", next)
	}
	r.recordChange("recovery", false)
	if r.increase(now, capacity, false, false) != initialVideoRate {
		t.Fatal("shortened a subsequent observation window")
	}
}
