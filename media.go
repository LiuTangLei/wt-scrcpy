package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	wt "github.com/quic-go/webtransport-go"
)

// scrcpy 5.2 uses three high bits in the first byte of a 12-byte BE
// record. A session record carries two dimensions instead of PTS/length.
const (
	sessionFlag byte = 0x80
	configFlag  byte = 0x40
	keyFlag     byte = 0x20
	maxPacket        = 8 << 20
	videoChunk       = 12 << 10
)

type videoSource struct {
	codec         string
	width, height uint16
	config        []byte
	queue         captureQueue
	tail          motionTail
	unread        int
}

// A nil record with no error begins a new capture session. Surface
// creation and the first usable picture can be far apart. On a split
// packet the caller fills the unread suffix before advancing the stream.
func (v *videoSource) next(r io.Reader) ([]byte, bool, error) {
	var h [12]byte
	for {
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, false, err
		}
		if h[0]&sessionFlag != 0 {
			w, height := be.Uint32(h[4:]), be.Uint32(h[8:])
			if w == 0 || height == 0 || w > 8192 || height > 8192 {
				return nil, false, errors.New("invalid video dimensions")
			}
			v.width, v.height = uint16(w), uint16(height)
			v.config = nil
			v.queue = captureQueue{}
			v.tail = motionTail{}
			return nil, false, nil
		}
		n := int(be.Uint32(h[8:]))
		if n <= 0 || n > maxPacket || v.width == 0 {
			return nil, false, errors.New("invalid video packet")
		}
		if h[0]&configFlag != 0 {
			if n > 64<<10 {
				return nil, false, errors.New("oversized video configuration")
			}
			v.config = make([]byte, n)
			if _, err := io.ReadFull(r, v.config); err != nil {
				return nil, false, err
			}
			continue
		}
		key := h[0]&keyFlag != 0
		// Reserve space in front of the payload so even large IDRs only need
		// one allocation. Both lanes must be independently decodable.
		const maxName = 48
		var prefix []byte
		reserve := 12
		if key {
			if v.codec != "av1" {
				prefix = v.config
			}
			reserve += 13 + maxName + len(prefix)
		}
		buf := make([]byte, reserve+n)
		payload := buf[reserve:]
		// Start the network write with the first useful part from ADB.
		// An in-band parameter set may require searching the entire key.
		first := min(n, max(videoChunk, len(prefix)))
		if key && v.codec != "av1" && len(prefix) == 0 {
			first = n
		}
		read, err := io.ReadAtLeast(r, payload, first)
		if err != nil {
			return nil, false, err
		}
		v.unread = n - read
		var name string
		if key {
			params := v.config
			if v.codec != "av1" {
				if len(params) == 0 {
					params = payload
				}
				if bytes.HasPrefix(payload, prefix) {
					prefix = nil
				}
			}
			var err error
			name, err = codecString(v.codec, params)
			if err != nil {
				return nil, false, err
			}
			if len(name) > maxName {
				return nil, false, errors.New("codec identifier too long")
			}
		}
		start := reserve - 12 - len(prefix)
		frame := buf[start:]
		copy(frame, h[:])
		frame[0] &= 0x1f
		be.PutUint32(frame[8:], uint32(n+len(prefix)))
		copy(frame[12:], prefix)
		if key {
			start -= 13 + len(name)
			buf[start+12] = byte(len(name))
			copy(buf[start+13:], name)
		}
		return buf[start:], key, nil
	}
}

// scrcpy asks MediaCodec to repeat a still picture every 100 ms. Look for
// two such intervals after a run of motion, using Android presentation
// timestamps so that a delayed network read cannot look like a stop.
type motionTail struct {
	fast     int
	repeated bool
}

func (m *motionTail) ended(deltaUS int64, key bool) bool {
	const motion = 12
	if deltaUS > 0 && deltaUS <= 50_000 {
		m.fast = min(m.fast+1, motion)
		m.repeated = false
	} else if !key && deltaUS == 100_000 {
		second := m.repeated
		*m = motionTail{repeated: m.fast == motion}
		return second
	} else {
		*m = motionTail{}
	}
	return false
}

type videoFrame struct {
	group    uint32
	key      bool
	data     []byte
	captured time.Time
	ready    <-chan int // published ends of the immutable prefix, nil for a complete packet
}

// Compare intervals, never absolute clocks. If Android presentation times
// advance more slowly than encoded frames reach the host, their difference
// estimates added delay in capture, encoding and the local device connection.
type captureQueue struct {
	arrival    time.Time
	pts, extra int64
}

// A backlog by itself can be a persistently slow encoder. Identify a
// catch-up burst only when successive presentation times are advancing
// at least twice as fast as the local socket delivers their frames.
func (q *captureQueue) draining(now time.Time, pts int64) bool {
	step := pts - q.pts
	return q.extra >= 65_000 && step > 0 && step <= 50_000 && 2*now.Sub(q.arrival).Microseconds() <= step
}

func (q *captureQueue) sample(now time.Time, pts int64) int64 {
	elapsed := now.Sub(q.arrival).Microseconds()
	advance := pts - q.pts
	// A long wait followed by a small step in presentation time is
	// evidence of a stalled encoder. Preserve it during motion only.
	gap := elapsed > 1_000_000 || elapsed > 250_000 && advance > 50_000
	if q.pts <= 0 || advance <= 0 || advance > 250_000 || gap {
		q.extra = 0
	} else {
		// Let the baseline follow slow clock drift. A late burst that
		// catches up restores the baseline instead of counting twice.
		q.extra = max(0, q.extra+elapsed-advance-elapsed/1000)
	}
	q.arrival, q.pts = now, pts
	return q.extra
}

// Use a session-local WebCodecs timestamp independent of device clocks
// and encoder restarts. The browser uses its intervals to pace playback.
// Publish even a frame we skip: the last frame on an idle screen can be lost.
type videoClock struct {
	start         time.Time
	firstSource   atomic.Int64 // first encoded picture on the USB host, in µs
	latest        atomic.Int64
	hideAt        atomic.Int64 // 0 visible, >0 cutoff in µs, -1 skipped video
	refine        atomic.Int64
	captureUS     atomic.Int64
	deltaBytes    atomic.Uint64
	repeatBytes   atomic.Uint32 // smaller of two consecutive 100 ms repeats
	keyAt         atomic.Int64
	fastAt        atomic.Int64 // high-rate motion after a press, in host µs
	capturePeak   atomic.Int64
	queueStart    atomic.Int64 // earliest host marker that can still be queued
	burstDrops    atomic.Uint64
	longEdge      atomic.Uint32
	frames, drops atomic.Uint64
	flush         atomic.Bool
	drainGroup    atomic.Uint32 // allow already sent bytes until the next key
	pressure      chan uint32
	recoveryRate  atomic.Uint32
	relayed       atomic.Uint32
	audio         bool
	windowRate    atomic.Uint32
	broken        atomic.Uint32
	group         atomic.Uint32
}

// A loss on either outgoing media hop can constrain the same stream.
// Consume the smaller estimate once, at the next delivery report.
func (v *videoClock) recordWindow(rate uint32) {
	if rate == 0 || rate > maxWindowRate {
		return
	}
	for {
		old := v.windowRate.Load()
		if old != 0 && old <= rate || v.windowRate.CompareAndSwap(old, rate) {
			return
		}
	}
}

// Notify the controller even when the writer is blocked. A relay hint
// refers to a live video burst, never to the next change on a still screen.
func (v *videoClock) relayPressure(now time.Duration) {
	group := v.group.Load()
	if group == 0 || now.Microseconds()-v.latest.Load() > 150_000 {
		return
	}
	v.relayed.Store(group)
	v.signalPressure(group)
}

func (v *videoClock) signalPressure(group uint32) {
	select {
	case v.pressure <- group:
	default:
	}
}

func (v *videoClock) drop(group uint32) {
	v.drops.Add(1)
	v.breakGroup(group)
}

func (v *videoClock) breakGroup(group uint32) {
	// Capture and write deadlines can report drops out of order.
	// Keep the newest group until the next delivery report.
	for {
		old := v.broken.Load()
		if group <= old || v.broken.CompareAndSwap(old, group) {
			return
		}
	}
}

func (v *videoClock) needsKey() bool {
	group := v.broken.Swap(0)
	return group != 0 && group == v.group.Load()
}

func (v *videoClock) mark(record []byte, at time.Time, opening bool) int64 {
	us := max(at.Sub(v.start).Microseconds(), v.latest.Load()+1)
	be.PutUint64(record, uint64(us))
	// Publish the new queue boundary before a report can see the
	// new frame. Android may have spent hundreds of milliseconds
	// recreating the surface without anything to send.
	if opening {
		v.queueStart.Store(us)
	}
	if v.frames.Add(1) == 1 {
		v.firstSource.Store(us)
	}
	v.latest.Store(us)
	return us
}

// Keep brief app switches warm. A visible probe only needs to repair
// the stream if the reader actually suppressed part of a prediction chain.
func (v *videoClock) visibility(hidden bool, now time.Duration) string {
	if hidden {
		v.hideAt.CompareAndSwap(0, (now + 1500*time.Millisecond).Microseconds())
		return ""
	}
	if v.hideAt.Swap(0) != -1 {
		return ""
	}
	// A sync request needs another input frame. Restart a still capture
	// instead if it changed in the background and has since gone quiet.
	if now.Microseconds()-v.latest.Load() > 150_000 {
		return "refresh"
	}
	return "sync"
}

// Always drain ADB. Otherwise a slow QUIC write makes stale frames accumulate
// inside the device and TCP buffers even if the browser decoder is idle.
func readVideo(ctx context.Context, r io.Reader, codec string, q chan videoFrame, clock *videoClock) error {
	v := videoSource{codec: codec}
	var group uint32
	var repeated, fast int
	var opening bool
	skip := true
	for {
		data, key, err := v.next(r)
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if data == nil {
			// Even a same-size reset invalidates the picture. Advance the
			// minimum marker by one tick without counting a captured frame.
			// The browser can now detect a missing first picture on a live
			// control connection, and the next key starts its own group.
			clock.latest.Add(1)
			clock.repeatBytes.Store(0)
			repeated = 0
			opening, skip = true, true
			continue
		}
		captured := time.Now()
		frame := data
		if key {
			frame = data[13+int(data[12]):]
			clock.longEdge.Store(uint32(max(v.width, v.height)))
			group++
			clock.group.Store(group)
			be.PutUint32(data, group|1<<31)
			be.PutUint32(data[4:], uint32(v.width))
			be.PutUint32(data[8:], uint32(v.height))
			skip = false
			// A queued frame from the previous GOP cannot improve freshness.
			for len(q) > 0 {
				select {
				case <-q:
				default:
				}
			}
		}
		pts := int64(be.Uint64(frame))
		deltaUS := pts - v.queue.pts
		refine := v.queue.pts > 0 && v.tail.ended(deltaUS, key)
		if !key && deltaUS == 100_000 {
			clock.repeatBytes.Store(uint32(min(len(frame), repeated)))
			repeated = len(frame)
		} else if repeated > 0 {
			clock.repeatBytes.Store(0)
			repeated = 0
		}
		draining := v.queue.draining(captured, pts)
		queued := v.queue.sample(captured, pts)
		clock.captureUS.Store(queued)
		if queued > clock.capturePeak.Load() {
			clock.capturePeak.Store(queued)
		}
		mark := clock.mark(frame, captured, opening)
		// A fixed 60 FPS source needs at most one press reservation. Only
		// Android timestamps can distinguish faster motion from an ADB burst.
		if !opening && deltaUS > 0 && deltaUS <= 1_000_000/90 {
			fast++
			if fast == 6 {
				clock.fastAt.Store(mark)
			}
		} else {
			fast = 0
		}
		if key {
			opening = false
			clock.keyAt.Store(mark)
		} else {
			clock.deltaBytes.Add(uint64(len(frame)))
		}
		// Mark even suppressed frames so a foreground heartbeat cannot
		// unlock input on the last image from before the app switch.
		if cutoff := clock.hideAt.Load(); cutoff < 0 || cutoff > 0 && mark >= cutoff && clock.hideAt.CompareAndSwap(cutoff, -1) {
			skip = true
		}
		filled := len(data) - v.unread
		if skip {
			if _, err := io.ReadFull(r, data[filled:]); err != nil {
				return err
			}
			continue
		}
		var ready chan int
		if v.unread > 0 {
			// A slow or retired writer must never block the ADB reader.
			// Each update publishes at least videoChunk except the last.
			ready = make(chan int, 1+(v.unread+videoChunk-1)/videoChunk)
			ready <- filled
		}
		select {
		case q <- videoFrame{group, key, data, captured, ready}:
			if refine {
				clock.refine.Store(mark)
			}
		default:
			if draining {
				// The socket just released a batch of already-old images.
				// Repair prediction without blaming the network for this gap.
				clock.queueStart.Store(mark)
				clock.burstDrops.Add(1)
				clock.flush.Store(true)
				clock.breakGroup(group)
			} else {
				clock.drop(group)
			}
			skip = true // do not deliver deltas after a dropped reference
		}
		for filled < len(data) {
			n, err := io.ReadAtLeast(r, data[filled:], min(videoChunk, len(data)-filled))
			if err != nil {
				close(ready)
				return err
			}
			filled += n
			ready <- filled
		}
	}
}

// Alternate GOPs on two persistent unidirectional streams. WebKit can keep
// returning receive credit, while a delayed GOP cannot block the next one.
func sendVideo(ctx context.Context, s *wt.Session, r io.Reader, codec string, fps int, clock *videoClock) error {
	q := make(chan videoFrame, 6)
	done := make(chan error, 1)
	go func() { done <- readVideo(ctx, r, codec, q, clock) }()
	var lanes [2]*wt.SendStream
	var sending [2]atomic.Bool
	cancelLane := func(i int) {
		out := lanes[i]
		if out == nil {
			return
		}
		lanes[i] = nil
		out.CancelWrite(1)
		// Only a host dialling a relay opens client-initiated (even)
		// streams. A relay blocked writing to the browser cannot read
		// this reset yet. Let it interrupt that write immediately.
		id := uint64(out.StreamID())
		if id&1 == 0 && ctx.Err() == nil && sending[i].CompareAndSwap(false, true) {
			// A full QUIC datagram queue must not delay a new key.
			go func() {
				defer sending[i].Store(false)
				_ = s.SendDatagram(retirePacket(id))
			}()
		}
	}
	abandon := func() {
		for i := range lanes {
			cancelLane(i)
		}
	}
	defer abandon()
	var current, retiring uint32
	stopGroup := func() {
		if current != clock.drainGroup.Load() {
			abandon()
		}
		current = 0
	}
	path := mediaPath(ctx)
	var quiet time.Time
	var recovery burstPacer
	for {
		var f videoFrame
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-done:
			return err
		case f = <-q:
		}
		// Stop feeding a congested path as soon as either hop or the
		// receiver confirms a backlog. Retire old bytes before the key.
		if !f.key && current != 0 && clock.flush.Load() {
			stopGroup()
			continue
		}
		hint := clock.relayed.Swap(0)
		if hint != 0 {
			retiring = hint
		}
		if f.key && (clock.flush.Swap(false) || retiring != 0 && f.group != retiring) {
			abandon()
			retiring = 0
		}
		if !f.key && f.group != current {
			continue
		}
		// Let a short burst drain before admitting the next large
		// frame. If Android already supplied a replacement key, keep
		// its full prediction chain and skip the superseded picture.
		relayed := hint == f.group
		rising := relayed
		if !relayed {
			var rate uint32
			rising, rate = path.inspect(ctx)
			clock.recordWindow(rate)
		}
		if rising && f.captured.After(quiet) {
			quiet = f.captured.Add(time.Second)
			if relayed {
				// The relay is already draining the second hop. Give the
				// encoder one frame for a replacement, then retire buffered
				// data on the old stream as soon as the new key arrives.
				pauseVideo(ctx, time.Second/time.Duration(fps))
			} else {
				clock.signalPressure(f.group)
				// Include any early pause in the per-frame write budget.
				if wait := time.Until(f.captured.Add(burstPause)); wait > 0 {
					pauseVideo(ctx, wait)
				}
			}
			if !f.key && clock.flush.Load() {
				stopGroup()
				continue
			}
		}
		if f.group != clock.group.Load() {
			continue
		}
		i := f.group % 2
		out := lanes[i]
		if f.key {
			current = f.group
			if rate := clock.recoveryRate.Swap(0); rate != 0 {
				recovery = newBurstPacer(f.captured, rate)
			}
			if out == nil {
				open, stop := context.WithTimeout(ctx, 3*time.Second)
				str, err := s.OpenUniStreamSync(open)
				stop()
				if err != nil {
					return err
				}
				out = str
				lanes[i] = out
				out.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if _, err = out.Write([]byte{1}); err != nil {
					return err
				}
			}
		}
		budget := 85 * time.Millisecond
		if fps == 120 {
			budget = 50 * time.Millisecond
		}
		if f.key {
			budget = 240 * time.Millisecond
		}
		if f.group == 1 && f.key {
			budget = 600 * time.Millisecond
		}
		deadline := f.captured.Add(budget)
		if time.Now().After(deadline) {
			clock.drop(f.group)
			current = 0
			continue
		}
		out.SetWriteDeadline(deadline)
		if err := recovery.write(ctx, out, f); err != nil {
			clock.drop(f.group)
			cancelLane(int(i))
			current = 0
		}
	}
}

// A hardware encoder can emit a full-size key and several large deltas
// before settling at the lower bitrate. Spread only that burst, leaving
// audio, input and healthy video alone. Cap the delay from capture so
// queued frames never accumulate a separate sleep for each write.
type burstPacer struct {
	until, next time.Time
	chunk       int
}

func newBurstPacer(at time.Time, bps uint32) burstPacer {
	// Eight milliseconds at 2.5 times the reduced video rate allows a
	// replacement key to lead the stream without another line-rate burst.
	return burstPacer{until: at.Add(130 * time.Millisecond), chunk: max(1600, int(bps)/400)}
}

func (p *burstPacer) write(ctx context.Context, out io.Writer, f videoFrame) error {
	if f.ready == nil {
		return p.writePart(ctx, out, f.captured, f.data)
	}
	for sent := 0; sent < len(f.data); {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case end, ok := <-f.ready:
			if !ok {
				return io.ErrUnexpectedEOF
			}
			if err := p.writePart(ctx, out, f.captured, f.data[sent:end:end]); err != nil {
				return err
			}
			sent = end
		}
	}
	return nil
}

func (p *burstPacer) writePart(ctx context.Context, out io.Writer, captured time.Time, data []byte) error {
	if captured.Before(p.until) {
		stop := captured.Add(36 * time.Millisecond)
		for p.next.Before(stop) && time.Now().Before(stop) {
			if wait := time.Until(p.next); wait > 0 {
				pauseVideo(ctx, wait)
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			n := min(len(data), p.chunk)
			p.next = time.Now().Add(8 * time.Millisecond * time.Duration(n) / time.Duration(p.chunk))
			if _, err := out.Write(data[:n]); err != nil || n == len(data) {
				return err
			}
			data = data[n:]
		}
	}
	_, err := out.Write(data)
	return err
}

// Leave room for the QUIC and HTTP/3 headers on a 1200-byte path.
const audioDatagram = 1100

// One previous AAC unit can hide a lost packet within the 24 ms playout lead.
// The returned slice remains valid until the next call. SendDatagram copies it.
type audioPair struct {
	buf  [audioDatagram]byte
	last []byte
}

func (p *audioPair) pack(record []byte) []byte {
	if record[0]&configFlag != 0 || len(record) > len(p.buf) {
		p.last = nil
		return nil // configuration and oversized units need reliable delivery
	}
	data := p.buf[:0]
	if len(p.last)+len(record) <= cap(data) {
		data = append(data, p.last...)
	}
	packet := append(data, record...)
	p.last = packet[len(data):]
	return packet
}

// Normal AAC frames should not wait for stale retransmissions. The reliable
// stream carries setup, oversized records and an end-of-audio signal.
func sendAudio(ctx context.Context, s *wt.Session, r io.Reader) {
	// Keep draining the device if the browser's audio channel closes early.
	// A blocked ADB audio socket must not stall the scrcpy server.
	defer func() {
		if ctx.Err() == nil {
			io.Copy(io.Discard, r)
		}
	}()
	var id [4]byte
	_, readErr := io.ReadFull(r, id[:])
	out, err := s.OpenUniStreamSync(ctx)
	if err != nil {
		return
	}
	defer out.Close()
	out.SetWriteDeadline(time.Now().Add(time.Second))
	if readErr != nil || string(id[:]) != "\x00aac" {
		out.Write([]byte{3})
		return
	}
	if _, err = out.Write([]byte{2}); err != nil {
		return
	}
	var pair audioPair
	buf := make([]byte, 65536)
	for {
		if _, err = io.ReadFull(r, buf[:12]); err != nil {
			return
		}
		n := int(be.Uint32(buf[8:12]))
		if n <= 0 || n > len(buf)-12 {
			return
		}
		if _, err = io.ReadFull(r, buf[12:12+n]); err != nil {
			return
		}
		record := buf[:12+n]
		if packet := pair.pack(record); packet != nil {
			if err = s.SendDatagram(packet); err != nil {
				return
			}
			continue
		}
		out.SetWriteDeadline(time.Now().Add(time.Second))
		if _, err = out.Write(record); err != nil {
			return
		}
	}
}
