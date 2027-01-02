package main

import (
	"bytes"
	"io"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

type videoWire struct{ bytes.Buffer }

func TestAudioPair(t *testing.T) {
	var pair audioPair
	a := bytes.Repeat([]byte{1}, 100)
	b := bytes.Repeat([]byte{2}, 400)
	c := bytes.Repeat([]byte{3}, 300)
	// Overlapping copies in the scratch buffer must preserve both units.
	for _, step := range []struct{ input, want []byte }{
		{a, a}, {b, bytes.Join([][]byte{a, b}, nil)}, {c, bytes.Join([][]byte{b, c}, nil)},
		{bytes.Repeat([]byte{4}, audioDatagram), bytes.Repeat([]byte{4}, audioDatagram)},
		{a, a}, {[]byte{configFlag}, nil}, {b, b},
		{make([]byte, audioDatagram+1), nil}, {c, c},
	} {
		got := pair.pack(step.input)
		if !bytes.Equal(got, step.want) || (step.want == nil && got != nil) {
			t.Fatalf("unexpected packet for %d bytes: got %d, want %d", len(step.input), len(got), len(step.want))
		}
	}
}

func (wire *videoWire) record(a, b, c uint32, payload string) {
	var h [12]byte
	be.PutUint32(h[:], a)
	be.PutUint32(h[4:], b)
	be.PutUint32(h[8:], c)
	wire.Write(h[:])
	wire.WriteString(payload)
}

func TestScrcpy52FramesAndRotation(t *testing.T) {
	var wire videoWire
	record := wire.record
	record(0x80000000, 738, 1600, "")
	record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
	record(0x20000000, 123, 3, "idr")
	record(0, 130, 1, "p")
	record(0x80000001, 1600, 738, "")
	record(0x40000000, 0, 7, "\x00\x00\x01\x67\x64\x00\x2a")
	record(0x20000000, 156, 3, "idr")
	record(0, 161, maxPacket+1, "")
	r := iotest.OneByteReader(&wire)
	v := videoSource{codec: "h264"}
	for _, w := range []struct {
		width, height uint16
		key           bool
		pts           uint64
		payload       string
	}{{738, 1600, true, 123, "\x00\x00\x01\x67\x42\xe0\x28idr"}, {738, 1600, false, 130, "p"}, {1600, 738, true, 156, "\x00\x00\x01\x67\x64\x00\x2aidr"}} {
		if w.key {
			if record, key, err := v.next(r); err != nil || record != nil || key || v.width != w.width || v.height != w.height {
				t.Fatalf("missing session header for %d × %d", w.width, w.height)
			}
		}
		packet, key, err := v.next(r)
		if err != nil {
			t.Fatal(err)
		}
		if key {
			packet = packet[13+int(packet[12]):]
		}
		if v.width != w.width || v.height != w.height || key != w.key || be.Uint64(packet) != w.pts || int(be.Uint32(packet[8:])) != len(w.payload) || string(packet[12:]) != w.payload {
			t.Fatalf("got %x at %d x %d", packet, v.width, v.height)
		}
	}
	if _, _, err := v.next(r); err == nil {
		t.Fatal("accepted oversized packet")
	}
}

// Feed a single frame in pieces. A slow ADB tail cannot hold back the
// prefix, and an abandoned network writer cannot hold back the reader.
func TestVideoPipeline(t *testing.T) {
	for _, mode := range []string{"complete", "truncated", "abandoned"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				clock := &videoClock{start: time.Now()}
				q := make(chan videoFrame, 1)
				r, w := io.Pipe()
				defer w.Close()
				done := make(chan error, 1)
				go func() { done <- readVideo(t.Context(), r, "h264", q, clock) }()

				var wire videoWire
				config := "\x00\x00\x01\x67\x42\xe0\x28"
				data := bytes.Repeat([]byte{0, 13, 45}, videoChunk+1)
				wire.record(0x80000000, 1080, 2400, "")
				wire.record(0x40000000, 0, uint32(len(config)), config)
				wire.record(0x20000000, 1, uint32(len(data)), string(data[:videoChunk]))
				if _, err := wire.WriteTo(w); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if len(q) != 1 {
					t.Fatal("held the first chunk waiting for the rest of the frame")
				}
				first := <-q
				var out bytes.Buffer
				sent := make(chan error, 1)
				if mode != "abandoned" {
					go func() {
						var pacer burstPacer
						sent <- pacer.write(t.Context(), &out, first)
					}()
					synctest.Wait()
					header := 13 + int(first.data[12]) + 12
					if out.Len() != header+len(config)+videoChunk || !bytes.HasSuffix(out.Bytes(), data[:videoChunk]) {
						t.Fatalf("early write has %d bytes", out.Len())
					}
				}
				if mode == "truncated" {
					w.Close()
					if err := <-done; err == nil {
						t.Fatal("reader accepted a truncated frame")
					}
					if err := <-sent; err != io.ErrUnexpectedEOF {
						t.Fatalf("writer accepted a truncated frame: %v", err)
					}
					return
				}
				for rest := data[videoChunk:]; len(rest) > 0; {
					n := min(len(rest), videoChunk)
					if _, err := w.Write(rest[:n]); err != nil {
						t.Fatal(err)
					}
					rest = rest[n:]
				}
				w.Close()
				if err := <-done; err != io.EOF {
					t.Fatal(err)
				}
				if mode == "complete" {
					if err := <-sent; err != nil {
						t.Fatal(err)
					}
					body := out.Bytes()[13+int(first.data[12]):]
					if int(be.Uint32(body[8:])) != len(body)-12 || !bytes.Equal(body[12:], append([]byte(config), data...)) {
						t.Fatal("split key does not contain the exact configuration and payload")
					}
				}
			})
		})
	}
}

func TestRelayPressureDoesNotWaitForWriter(t *testing.T) {
	v := &videoClock{pressure: make(chan uint32, 1)}
	v.relayPressure(0)
	v.group.Store(3)
	v.latest.Store(100_000)
	v.relayPressure(time.Second)
	if len(v.pressure) != 0 || v.relayed.Load() != 0 {
		t.Fatal("stale signal affected a still picture")
	}
	v.latest.Store(1_010_000)
	v.relayPressure(1040 * time.Millisecond)
	v.relayPressure(1050 * time.Millisecond)
	if len(v.pressure) != 1 || <-v.pressure != 3 || v.relayed.Load() != 3 {
		t.Fatal("live signal did not reach both controller and sender")
	}
}

func TestRecoveryBurstBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		pacer := newBurstPacer(start, 4_200_000)
		var out bytes.Buffer
		frame := videoFrame{captured: start, key: true, data: bytes.Repeat([]byte{0x55}, 80000)}
		if err := pacer.write(t.Context(), &out, frame); err != nil {
			t.Fatal(err)
		}
		if waited := time.Since(start); waited < 8*time.Millisecond || waited > 36*time.Millisecond || !bytes.Equal(out.Bytes(), frame.data) {
			t.Fatalf("key burst waited %v and wrote %d bytes", waited, out.Len())
		}
		// A queued delta has already used most of its pacing budget.
		frame.key = false
		frame.captured = start.Add(8 * time.Millisecond)
		if err := pacer.write(t.Context(), &out, frame); err != nil || time.Since(frame.captured) > 36*time.Millisecond {
			t.Fatalf("added a second full pacing budget to a queued delta: %v", err)
		}
		time.Sleep(150 * time.Millisecond)
		frame.captured = time.Now()
		if err := pacer.write(t.Context(), &out, frame); err != nil || time.Since(frame.captured) != 0 || out.Len() != 3*len(frame.data) {
			t.Fatalf("healthy video remained paced: %v", err)
		}
	})
}

// Simulate a slow sender. The queue is full when the third frame reaches
// readVideo. A newer IDR must evict the stale group, with dimensions intact.
func TestVideoBackpressure(t *testing.T) {
	var wire videoWire
	wire.record(0x80000000, 738, 1600, "")
	wire.record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
	wire.record(0x20000000, 1, 3, "old")
	wire.record(0, 2, 1, "a")
	wire.record(0, 3, 1, "b")
	wire.record(0, 4, 1, "c")
	wire.record(0x20000000, 5, 3, "new")
	wire.record(0, 6, 1, "d")
	wire.record(0, 7, 1, "e")
	q := make(chan videoFrame, 2)
	clock := &videoClock{start: time.Now()}
	if err := readVideo(t.Context(), &wire, "h264", q, clock); err != io.EOF {
		t.Fatal(err)
	}
	if len(q) != 2 {
		t.Fatalf("got %d frames", len(q))
	}
	idr, delta := <-q, <-q
	if clock.longEdge.Load() != 1600 {
		t.Fatal("rate controller did not see the captured long edge")
	}
	if marker := be.Uint64(delta.data); marker >= uint64(clock.latest.Load()) {
		t.Fatalf("missing last-frame loss signal: %d >= %d", marker, clock.latest.Load())
	}
	if !idr.key || delta.key || idr.group != 2 || delta.group != 2 || be.Uint32(idr.data) != 0x80000002 || be.Uint32(idr.data[4:]) != 738 || be.Uint32(idr.data[8:]) != 1600 || string(idr.data[25+int(idr.data[12]):]) != "\x00\x00\x01\x67\x42\xe0\x28new" || string(delta.data[12:]) != "d" {
		t.Fatalf("stale or damaged frame pair: %x %x", idr.data, delta.data)
	}
}

// A new surface can hang before encoding any video. The old picture
// must no longer satisfy the browser's liveness check, even if the
// dimensions have not changed.
func TestWaitingForFirstPicture(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := &videoClock{start: time.Now()}
		q := make(chan videoFrame, 4)
		r, w := io.Pipe()
		defer w.Close()
		go readVideo(t.Context(), r, "h264", q, clock)
		var wire videoWire
		send := func() {
			t.Helper()
			if _, err := wire.WriteTo(w); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		start := func() {
			wire.record(0x80000000, 460, 1024, "")
			wire.record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
		}
		start()
		wire.record(0x20000000, 1, 3, "idr")
		send()
		if len(q) != 1 || !(<-q).key {
			t.Fatal("missing initial key frame")
		}
		last := clock.latest.Load()
		time.Sleep(time.Second)
		if clock.latest.Load() != last {
			t.Fatal("still screen invalidated")
		}
		start()
		send()
		goal := clock.latest.Load()
		if goal <= last || clock.frames.Load() != 1 || len(q) != 0 {
			t.Fatal("surface change must advance the marker without reporting a frame")
		}
		wire.record(0, 2, 1, "p")
		send()
		if len(q) != 0 {
			t.Fatal("delta escaped into the old prediction chain")
		}
		wire.record(0x20000000, 3, 3, "idr")
		send()
		if len(q) != 1 || !(<-q).key || clock.latest.Load() <= goal {
			t.Fatal("first picture did not satisfy the new marker")
		}
	})
}

// A report for the previous surface can arrive while the first key of
// the next one is in flight. Only time after that key can be queued.
func TestCaptureRestartExcludesEncoderTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := &videoClock{start: time.Now().Add(-1376 * time.Millisecond)}
		clock.latest.Store(1_000_001) // The previous picture plus the reset marker.
		clock.frames.Store(1)
		r := newRateControl(profiles["detail"], 120)
		d := delivery{Mark: 1_000_000, RTT: 34, HeldMS: 306, Received: 1, Drawn: 1, Bytes: 6000}
		r.observe(1340*time.Millisecond, clock, d, true)
		var wire videoWire
		wire.record(0x80000001, 972, 2160, "")
		wire.record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
		wire.record(0x20000000, 1, 3, "idr")
		if err := readVideo(t.Context(), &wire, "h264", make(chan videoFrame, 1), clock); err != io.EOF {
			t.Fatal(err)
		}
		d.HeldMS = 356
		if changed, _ := r.observe(1390*time.Millisecond, clock, d, true); changed || r.slow != 0 || clock.flush.Load() {
			t.Fatalf("retired the first key after just 14 ms: %+v", r.target)
		}
		// The same report with genuinely backed up frames must still cut.
		clock.frames.Add(30)
		clock.latest.Store(1_636_000)
		d.HeldMS += 260
		if changed, _ := r.observe(1650*time.Millisecond, clock, d, true); !changed || !clock.flush.Load() {
			t.Fatal("ignored backlog after the replacement key")
		}
	})
}

func TestBackgroundVideo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := &videoClock{start: time.Now()}
		q := make(chan videoFrame, 4)
		r, w := io.Pipe()
		defer w.Close()
		go readVideo(t.Context(), r, "h264", q, src)
		var wire videoWire
		wire.record(0x80000000, 460, 1024, "")
		wire.record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
		send := func(key uint32, want int) {
			t.Helper()
			wire.record(key, uint32(time.Since(src.start).Microseconds()+1), 1, "x")
			if _, err := wire.WriteTo(w); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if len(q) != want {
				t.Fatalf("queued %d frames, want %d", len(q), want)
			}
		}
		visible := func(on bool, command string) {
			t.Helper()
			if got := src.visibility(!on, time.Since(src.start)); got != command {
				t.Fatalf("visibility %t requested %q, want %q", on, got, command)
			}
		}
		send(1<<29, 1)
		visible(false, "")
		time.Sleep(time.Second)
		send(0, 2)
		visible(true, "") // Brief switch keeps the prediction chain.
		visible(false, "")
		time.Sleep(time.Second)
		visible(false, "") // Hidden heartbeats must not extend the grace period.
		time.Sleep(600 * time.Millisecond)
		send(0, 2)
		send(1<<29, 0)
		if src.latest.Load() < 2_600_000 || src.drops.Load() != 0 {
			t.Fatal("a hidden frame is fresh capture, not a network loss")
		}
		visible(true, "sync")
		send(0, 0) // No delta from a hidden group.
		send(1<<29, 1)
		send(0, 2)
		visible(false, "")
		time.Sleep(3 * time.Second)
		visible(true, "") // No picture changed.
		visible(false, "")
		time.Sleep(2 * time.Second)
		send(0, 2)
		time.Sleep(time.Second)
		visible(true, "refresh") // A changed screen went still while hidden.
		visible(true, "")
	})
}

func TestRepairOnlyTheCurrentPredictionChain(t *testing.T) {
	var clock videoClock
	clock.group.Store(1)
	clock.drop(1)
	clock.group.Store(2)
	if clock.needsKey() {
		t.Fatal("already reached another key frame")
	}
	clock.drop(2)
	// A write for an older group can time out after capture has
	// already overrun the newer one.
	clock.drop(1)
	if !clock.needsKey() || clock.needsKey() || clock.drops.Load() != 3 {
		t.Fatal("missing or repeated recovery request")
	}
}

func TestPressRearmUsesAndroidFrameIntervals(t *testing.T) {
	for _, step := range []uint32{16667, 8333} {
		var wire videoWire
		wire.record(0x80000000, 460, 1024, "")
		wire.record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
		wire.record(0x20000000, 1, 3, "idr")
		for i := uint32(1); i <= 6; i++ {
			wire.record(0, 1+i*step, 1, "p")
		}
		src := &videoClock{start: time.Now()}
		if err := readVideo(t.Context(), &wire, "h264", make(chan videoFrame, 8), src); err != io.EOF {
			t.Fatal(err)
		}
		if (src.fastAt.Load() > 0) != (step == 8333) {
			t.Errorf("interval %d µs, marker %d", step, src.fastAt.Load())
		}
	}
}

func TestSyncWhenMotionEnds(t *testing.T) {
	var wire videoWire
	wire.record(0x80000000, 460, 1024, "")
	wire.record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
	var pts uint32 = 1
	wire.record(0x20000000, pts, 3, "idr")
	for range 15 {
		pts += 8333
		wire.record(0, pts, 1, "p")
	}
	wire.record(0, pts+100_000, 1, "p")
	wire.record(0, pts+200_000, 1, "p")
	src := &videoClock{start: time.Now()}
	if err := readVideo(t.Context(), &wire, "h264", make(chan videoFrame, 32), src); err != io.EOF {
		t.Fatal(err)
	}
	if src.repeatBytes.Load() != 13 || src.deltaBytes.Load() != 17*13 {
		t.Fatal("did not separate the initial key from motion and repeats")
	}
	r := newRateControl(profiles["fast"], 120)
	mark := src.latest.Load()
	now := time.Duration(mark)*time.Microsecond + 30*time.Millisecond
	if !r.refineStill(now, src, true) || r.refineStill(now, src, true) {
		t.Fatal("expected one sync after repeated Android frames")
	}
	ultra := newRateControl(profiles["detail"], 120)
	ultra.target = ultra.limit
	src.refine.Store(mark)
	if ultra.refineStill(now, src, true) || src.refine.Load() != 0 {
		t.Fatal("Ultra should not replace the final picture just because motion stopped")
	}
	src.refine.Store(mark)
	if r.refineStill(now, src, false) || r.refineStill(now, src, true) {
		t.Fatal("a held contact must cancel, not defer, the request")
	}
	src.refine.Store(mark)
	if r.refineStill(now+70*time.Millisecond, src, true) {
		t.Fatal("expired request")
	}
	src.refine.Store(mark)
	src.latest.Add(1)
	if r.refineStill(now, src, true) {
		t.Fatal("new picture already received")
	}
	src.refine.Store(mark + 1)
	r.target.bitrate /= 2
	if r.refineStill(now, src, true) {
		t.Fatal("reduced bitrate cannot spare a key frame")
	}
}

func TestMotionTail(t *testing.T) {
	var m motionTail
	for range 20 {
		if m.ended(100_000, false) {
			t.Fatal("steady 10 FPS mistaken for end of motion")
		}
	}
	for _, test := range []struct {
		fast      int
		first     int64
		key, want bool
	}{{5, 100_000, false, false}, {15, 99_999, false, false}, {15, 100_000, true, false}, {15, 100_000, false, true}} {
		m = motionTail{}
		for range test.fast {
			m.ended(16_666, false)
		}
		if m.ended(test.first, test.key) || m.ended(100_000, false) != test.want || m.ended(100_000, false) {
			t.Fatalf("unexpected sync after %+v", test)
		}
	}
}

func TestLocalBurstRequestsKeyWithoutNetworkLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		clock := &videoClock{start: time.Now()}
		var wire videoWire
		q := make(chan videoFrame, 2)
		r, w := io.Pipe()
		defer w.Close()
		go readVideo(t.Context(), r, "h264", q, clock)
		send := func() {
			t.Helper()
			if _, err := wire.WriteTo(w); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		wire.record(0x80000000, 460, 1024, "")
		wire.record(0x40000000, 0, 7, "\x00\x00\x01\x67\x42\xe0\x28")
		wire.record(0x20000000, 1, 3, "idr")
		send()
		time.Sleep(215 * time.Millisecond)
		wire.record(0, 8334, 1, "a")
		wire.record(0, 16667, 1, "b")
		send()
		if !clock.needsKey() || clock.drops.Load() != 0 || clock.burstDrops.Load() != 1 || clock.capturePeak.Load() < 200_000 {
			t.Fatal("failed to distinguish a pair of buffered frames from a full network queue")
		}
	})
}

func TestCaptureQueueCountsOnlyAddedTime(t *testing.T) {
	var q captureQueue
	t0 := time.Unix(1700000000, 0)
	// An arbitrary offset between the two clocks must cancel out.
	sample := func(ms, pts int64) int64 {
		return q.sample(t0.Add(time.Duration(ms)*time.Millisecond), 123456789000+pts*1000)
	}
	if sample(0, 0) != 0 || sample(16, 16) != 0 {
		t.Fatal("steady stream reported capture backlog")
	}
	if got := sample(136, 36); got < 99_000 || got > 100_000 {
		t.Fatalf("missed burst: %d µs", got)
	}
	if sample(145, 145) != 0 {
		t.Fatal("a burst that caught up left a stale backlog")
	}
	sample(205, 160)
	if sample(506, 463) != 0 {
		t.Fatal("idle gap did not reset estimate")
	}
	sample(608, 473)
	if sample(620, 3) != 0 {
		t.Fatal("presentation clock restart did not reset estimate")
	}
	// A slow encoder can still be sending the same animation even if
	// the host waited over 250 ms for output.
	if got := sample(940, 23); got < 299_000 || got > 300_000 {
		t.Fatalf("lost a long capture stall: %d µs", got)
	}
	if sample(2010, 43) != 0 {
		t.Fatal("kept a discontinuity as encoder pressure")
	}
}
