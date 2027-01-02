package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/quic-go/quic-go"
	wt "github.com/quic-go/webtransport-go"
)

type hello struct {
	Token      string `json:"token,omitempty"`
	Session    string `json:"session,omitempty"`
	Reload     bool   `json:"reload,omitempty"`
	Quality    string
	Audio      bool
	FPS        int // 0 selects the limit after encoder negotiation
	Decoders   []decoderOffer
	TouchBytes int `json:"touchBytes"`
}

func (h hello) validVideo() bool {
	if h.FPS != 0 && h.FPS != 60 && h.FPS != 120 || len(h.Decoders) < 1 || len(h.Decoders) > 3 {
		return false
	}
	seen := map[string]bool{}
	for _, d := range h.Decoders {
		if seen[d.Codec] || (d.Codec != "h264" && d.Codec != "h265" && d.Codec != "av1") {
			return false
		}
		seen[d.Codec] = true
	}
	return true
}

func (h hello) frameRate(enc videoEncoder) int {
	if h.FPS != 0 {
		return h.FPS
	}
	if enc.Kind == "hw" {
		for _, d := range h.Decoders {
			if d.Codec == enc.Codec && (d.PreferHardware || d.Efficient) {
				return 120
			}
		}
	}
	return 60
}

func (g *gateway) validOriginHeader(r *http.Request) bool {
	expected := g.origin
	if r.URL.Path == devicePath {
		expected = "https://" + g.udpHost
	}
	return len(r.Header.Values("Origin")) == 1 && r.Header.Get("Origin") == expected
}

func (g *gateway) validConnect(r *http.Request, path string) bool {
	return r.Method == "CONNECT" && r.ProtoMajor == 3 && r.URL.RequestURI() == path &&
		g.validOriginHeader(r) && r.TLS != nil && r.TLS.HandshakeComplete
}

func (g *gateway) connect(w http.ResponseWriter, r *http.Request) {
	if !g.validConnect(r, "/control") {
		http.Error(w, "Invalid WebTransport request", http.StatusForbidden)
		return
	}
	select {
	case g.pending <- struct{}{}:
		defer func() { <-g.pending }()
	default:
		http.Error(w, "Too many sessions", http.StatusTooManyRequests)
		return
	}
	s, err := g.transport.Upgrade(w, r)
	if err != nil {
		http.Error(w, "WebTransport required", http.StatusBadRequest)
		return
	}
	g.session(s)
}

func messages(stream io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(stream)
	scanner.Buffer(make([]byte, 1024), 32<<10)
	return scanner
}

// Some user agents surface only a transport error if the CONNECT stream
// closes before the control stream is read. Deliver a structured rejection
// first, then bound the time spent waiting for the client to close.
func reject(s *wt.Session, stream *wt.Stream, code wt.SessionErrorCode, reason string, alternatives ...string) {
	stream.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	msg := map[string]any{"type": "error", "code": code}
	if len(alternatives) > 0 {
		msg["alternatives"] = alternatives
	}
	if json.NewEncoder(stream).Encode(msg) == nil {
		select {
		case <-s.Context().Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
	}
	s.CloseWithError(code, reason)
}

// A reconnect must authenticate again. Its random, in-memory identifier
// only lets the same page retire its previous path after a network change.
type operator struct {
	id   [32]byte
	conn *wt.Session
	done chan struct{}
}

func (g *gateway) acquire(ctx context.Context, next *operator, reload io.Writer) bool {
	if g.operator.CompareAndSwap(nil, next) {
		return true
	}
	if prior := g.operator.Load(); prior != nil {
		if subtle.ConstantTimeCompare(prior.id[:], next.id[:]) == 1 {
			prior.conn.CloseWithError(409, "reconnected")
		} else if reload == nil {
			return false
		} else if _, err := io.WriteString(reload, "{\"type\":\"releasing\"}\n"); err != nil {
			return false
		}
		// A refresh creates a new page ID. It may wait for a lost FIN or
		// pending cleanup within the handshake deadline, never evict the
		// current operator. All waiters still compete for one vacant slot.
		select {
		case <-prior.done:
		case <-ctx.Done():
			return false
		}
	}
	return ctx.Err() == nil && g.operator.CompareAndSwap(nil, next)
}

func (g *gateway) session(s *wt.Session) {
	ctx, cancel := context.WithTimeout(s.Context(), 6*time.Second)
	defer cancel()
	stream, err := s.AcceptStream(ctx)
	if err != nil {
		s.CloseWithError(401, "auth")
		return
	}
	scanner := messages(stream)
	deadline, _ := ctx.Deadline()
	stream.SetDeadline(deadline)
	var h hello
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &h) != nil {
		s.CloseWithError(401, "auth")
		return
	}
	hash := sha256.Sum256([]byte(h.Token))
	h.Token = ""
	expected := &g.tokenHash
	if g.desktop != nil {
		expected = g.desktop.approved.Load()
	}
	if expected == nil || subtle.ConstantTimeCompare(hash[:], expected[:]) != 1 {
		reject(s, stream, 401, "auth")
		return
	}
	q, ok := profiles[h.Quality]
	if !ok || !h.validVideo() || !validKey(h.Session) {
		reject(s, stream, 400, "video")
		return
	}
	// A suspended page can outlive a gateway upgrade. Do not open a
	// session where taps work but the relay discards movement packets.
	if h.TouchBytes != moveSize {
		reject(s, stream, 426, "touch protocol")
		return
	}
	owner := &operator{id: sha256.Sum256([]byte(h.Session)), conn: s, done: make(chan struct{})}
	h.Session = ""
	var reload io.Writer
	if h.Reload {
		reload = stream
		h.Reload = false
	}
	if !g.acquire(ctx, owner, reload) {
		reject(s, stream, 409, "busy")
		return
	}
	// A clean close acknowledges the control stream FIN. Only acknowledge
	// after mirror cleanup, so the browser can immediately change profiles.
	graceful := false
	defer func() {
		g.operator.Store(nil)
		close(owner.done)
		if graceful {
			s.CloseWithError(0, "closed")
		}
	}()
	cancel()
	stream.SetDeadline(time.Time{})
	if g.relay != nil {
		graceful = g.relay.forward(s, stream, scanner, h)
	} else {
		graceful = runMirror(s.Context(), g.startMirror, s, stream, scanner, q, h)
	}
}

func runMirror(ctx context.Context, start mirrorStarter, s *wt.Session, stream *wt.Stream, scanner *bufio.Scanner, q profile, h hello) bool {
	stream.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.WriteString(stream, "{\"type\":\"starting\"}\n"); err != nil {
		reject(s, stream, 500, "stream")
		return false
	}
	rejectCapture := func(err error, code wt.SessionErrorCode, reason string) {
		log.Printf("Android: %v", err)
		if problem, ok := err.(*encoderFailure); ok {
			reject(s, stream, 422, "video startup", problem.alternatives...)
		} else {
			reject(s, stream, code, reason)
		}
	}
	m, err := start(ctx, q, h)
	if err != nil {
		if ctx.Err() != nil {
			return false
		}
		if errors.Is(err, errNoEncoder) {
			reject(s, stream, 415, "encoder")
			return false
		}
		rejectCapture(err, 503, "device")
		return false
	}
	defer m.close()
	stream.SetWriteDeadline(time.Now().Add(3 * time.Second))
	if err = json.NewEncoder(stream).Encode(map[string]any{"type": "ready", "name": m.name, "codec": m.encoder.Codec, "encoder": m.encoder.Name, "kind": m.encoder.Kind, "fps": m.fps, "sessionStats": m.sessionStats, "alternatives": m.alternatives, "touchBytes": moveSize}); err != nil {
		s.CloseWithError(500, "stream")
		return false
	}
	err = serveMirror(ctx, s, m, stream, scanner, q)
	// A connection close (including Ctrl+C) can reach a stream before the
	// session context is cancelled. No channel remains to send a rejection.
	var ended *wt.SessionError
	var closed *quic.ApplicationError
	if ctx.Err() != nil || errors.As(err, &ended) || errors.As(err, &closed) {
		return false
	}
	var reset *wt.StreamError
	if err != nil && !(errors.As(err, &reset) && reset.ErrorCode == 0) {
		rejectCapture(err, 502, "interrupted")
		return false
	}
	return true
}

type heartbeat struct {
	Type           string `json:"type"`
	ID             uint32 `json:"id"`
	FrameUS        int64  `json:"frameUs"`
	ClockUS        int64  `json:"clockUs"`
	Frames         uint64 `json:"frames"`
	Drops          uint64 `json:"drops"`
	CaptureQueueMS int64  `json:"captureQueueMs"`
	TargetRate     int    `json:"targetRate"`
	TargetSize     int    `json:"targetSize"`
	Changes        int    `json:"changes"`
	LastAdjustment string `json:"lastAdjustment,omitempty"`
	DeviceRTT      *int64 `json:"deviceRTT,omitempty"`
}

// Heartbeats and user actions are independently ordered. The probe stream
// owns session liveness and only its FIN signals a graceful disconnect.
func readProbes(ctx context.Context, stream *wt.Stream, scanner *bufio.Scanner, events chan<- input) error {
	// Allow time for codec startup or a suspended page.
	const grace = 12 * time.Second
	// The ready probe measures transfer time before decoding. Keep the
	// startup allowance until the first picture starts regular heartbeats.
	opening := true
	silence := grace
	for {
		stream.SetReadDeadline(time.Now().Add(silence))
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return fmt.Errorf("browser control: %w", err)
			}
			return nil
		}
		var e input
		if json.Unmarshal(scanner.Bytes(), &e) != nil || e.Type != "ping" {
			return errors.New("invalid probe")
		}
		silence = 2800 * time.Millisecond
		if opening || e.Hidden {
			silence = grace
		}
		opening = false
		select {
		case events <- e:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func readActions(ctx context.Context, s *wt.Session, events chan<- input) error {
	in, err := s.AcceptUniStream(ctx)
	if err != nil {
		return err
	}
	lines := messages(in)
	var order uint32
	for lines.Scan() {
		order++
		var e input
		if json.Unmarshal(lines.Bytes(), &e) != nil || e.Type == "move" || e.Type == "ping" || e.Order != order {
			return errors.New("invalid input")
		}
		select {
		case events <- e:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("browser input: %w", err)
	}
	return errors.New("input stream ended")
}

func readDatagrams(ctx context.Context, s *wt.Session, clock *videoClock, points chan<- input, reports chan<- feedback) {
	for {
		b, err := s.ReceiveDatagram(ctx)
		if err != nil {
			return
		}
		if len(b) == 1 && b[0] == queueHint {
			clock.relayPressure(time.Since(clock.start))
			continue
		}
		if len(b) == 5 && b[0] == windowHint {
			clock.recordWindow(be.Uint32(b[1:]))
			continue
		}
		if len(b) == feedbackSize {
			// Never make a finger wait for the adaptation loop.
			select {
			case reports <- readFeedback(b):
			default:
			}
			continue
		}
		point, ok := readPoint(b)
		if !ok {
			continue
		}
		select {
		case points <- point:
		case <-ctx.Done():
			return
		}
	}
}

func serveMirror(parent context.Context, s *wt.Session, m *mirror, stream *wt.Stream, scanner *bufio.Scanner, q profile) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	type result struct {
		source string
		err    error
	}
	done := make(chan result, 4)
	clock := &videoClock{start: time.Now(), pressure: make(chan uint32, 1), audio: m.audio != nil}
	// MediaCodec may open the control socket and send its stream header
	// before the first dequeue fails. Either Android socket can close first.
	sourceEnded := func(source string, err error) {
		if clock.frames.Load() == 0 && ctx.Err() == nil {
			err = &encoderFailure{err, m.alternatives}
		}
		done <- result{source, err}
	}
	go func() {
		err := sendVideo(ctx, s, m.video, m.encoder.Codec, m.fps, clock)
		sourceEnded("video", fmt.Errorf("video: %w", err))
	}()
	if m.audio != nil {
		go sendAudio(ctx, s, m.audio)
	}
	go func() {
		// Clipboard autosync is off. Drain device messages, never forward
		// clipboard contents or use them as control input.
		_, err := io.Copy(io.Discard, m.control)
		if err == nil {
			err = io.EOF
		}
		sourceEnded("device_control", fmt.Errorf("device control: %w", err))
	}()
	events := make(chan input, 8)
	go func() { done <- result{"heartbeat", readProbes(ctx, stream, scanner, events)} }()
	go func() { done <- result{"input", readActions(ctx, s, events)} }()
	points := make(chan input, 4)
	reports := make(chan feedback, 1)
	go readDatagrams(ctx, s, clock, points, reports)
	rates := newRateControl(m.captureProfile(q), m.fps)
	end := "control_write"
	if m.sessionStats {
		rates.stats = &sessionStats{quality: q, conn: mediaConn(ctx)}
		defer func() { rates.stats.report(m, clock, rates, end) }()
	}
	c := controller{out: m.control, stats: rates.stats, fingers: make(map[uint32]input)}
	defer func() {
		m.control.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
		c.cancelAll()
	}()
	// A lost path must not leave a long press on Android. While a contact
	// is down the browser confirms it every 50 ms, even on a still screen.
	const holdLimit = 400 * time.Millisecond
	// After a deep cut, give the encoder two 60 Hz ticks to apply the
	// lower bitrate before requesting a large key. Keep input live.
	var syncDue <-chan time.Time
	var syncGroup uint32
	repairGroup := func() error {
		return c.requestSync(clock.start.Add(time.Duration(clock.keyAt.Load()) * time.Microsecond))
	}
	requestKey := func(repair bool) error {
		group := clock.group.Load()
		if repair && clock.recoveryRate.Load() != 0 {
			if syncDue == nil || syncGroup != group {
				syncGroup, syncDue = group, time.After(time.Second/30)
			}
			return nil
		}
		if repair {
			return repairGroup()
		}
		return c.handle(input{Type: "sync"})
	}
	var lastReport uint32
	var order actionOrder
	contact := time.NewTimer(0)
	contact.Stop()
	defer contact.Stop()
	reply := json.NewEncoder(stream)
	for {
		var e input
		select {
		case <-ctx.Done():
			end = "session"
			return nil
		case res := <-done:
			// A fixed label identifies the first signal seen on this host.
			// Peer errors may contain arbitrary text and never enter the summary.
			end = res.source
			if res.err == nil {
				end = "control_fin"
			} else if timeout, ok := errors.AsType[net.Error](res.err); ok && timeout.Timeout() {
				end += "_timeout"
			}
			return res.err
		case <-syncDue:
			syncDue = nil
			if syncGroup == clock.group.Load() {
				m.control.SetWriteDeadline(time.Now().Add(time.Second))
				if err := repairGroup(); err != nil {
					return fmt.Errorf("request video sync: %w", err)
				}
			}
			continue
		case group := <-clock.pressure:
			if !rates.early(time.Since(clock.start), clock) {
				continue
			}
			repair := rates.flushed && group == clock.group.Load()
			if repair {
				// Stop adding full-rate deltas while the requested key is
				// in flight. A small probe rollback keeps both lanes live.
				clock.recoveryRate.Store(uint32(rates.target.bitrate))
				clock.flush.Store(true)
			}
			m.control.SetWriteDeadline(time.Now().Add(time.Second))
			if err := c.setVideoLimits(rates.target, false); err != nil {
				return fmt.Errorf("video limits: %w", err)
			}
			// A small rollback keeps the current prediction chain. An extra
			// key at the same bottleneck can be larger than the entire cut.
			if repair {
				if err := requestKey(true); err != nil {
					return fmt.Errorf("request video sync: %w", err)
				}
			}
			continue
		case <-contact.C:
			m.control.SetWriteDeadline(time.Now().Add(300 * time.Millisecond))
			if err := c.cancelAll(); err != nil {
				return err
			}
			continue
		case e = <-events:
		case e = <-points:
		case sample := <-reports:
			if sample.sequence <= lastReport {
				continue
			}
			lastReport = sample.sequence
			now, idle := time.Since(clock.start), len(c.fingers) == 0
			if _, held := c.fingers[sample.contact]; held && sample.untilUS > now.Microseconds() {
				contact.Reset(holdLimit)
			}
			if sample.Mark == 0 {
				continue
			}
			wasFlushed := rates.flushed
			changed, resize := rates.observe(now, clock, sample.delivery, idle)
			if changed {
				m.control.SetWriteDeadline(time.Now().Add(time.Second))
				if err := c.setVideoLimits(rates.target, resize); err != nil {
					return fmt.Errorf("video limits: %w", err)
				}
			}
			// A rate-only cut and the end of motion can both use the
			// existing surface. A resize already produces a fresh key frame.
			cut := !resize && !wasFlushed && rates.flushed && clock.flush.Load()
			// A local drop breaks prediction even during the cooldown
			// after a bitrate change. A newer key supersedes it.
			missing := clock.needsKey() && !resize
			if cut {
				clock.recoveryRate.Store(uint32(rates.target.bitrate))
			}
			if rates.refineStill(now, clock, idle && !changed) || cut || missing {
				m.control.SetWriteDeadline(time.Now().Add(time.Second))
				if err := requestKey(cut || missing); err != nil {
					return fmt.Errorf("request video sync: %w", err)
				}
			}
			continue
		}
		if !order.accept(e) {
			continue
		}
		if e.Type == "quality" {
			requested, ok := profiles[e.Quality]
			if !ok || requested == q {
				continue
			}
			m.control.SetWriteDeadline(time.Now().Add(time.Second))
			if err := c.cancelAll(); err != nil {
				return err
			}
			q = requested
			if rates.stats != nil {
				rates.stats.quality = q
			}
			if changed, resize := rates.preset(m.captureProfile(q), time.Since(clock.start)); changed {
				if err := c.setVideoLimits(rates.target, resize); err != nil {
					return fmt.Errorf("video profile: %w", err)
				}
			}
			continue
		}
		if e.Type == "ping" {
			now := time.Since(clock.start)
			if s := rates.stats; s != nil {
				if s.firstProbe == 0 {
					s.firstProbe = now
				}
				if !e.Hidden && e.Pacing != nil {
					s.pacing.add(*e.Pacing)
				}
			}
			if !e.Hidden && len(c.fingers) == 0 && rates.recoverStill(now, clock, e.StillUS) {
				m.control.SetWriteDeadline(time.Now().Add(time.Second))
				if err := c.setVideoLimits(rates.target, true); err != nil {
					return fmt.Errorf("restore detail: %w", err)
				}
			}
			resume := clock.visibility(e.Hidden, now)
			stream.SetWriteDeadline(time.Now().Add(2 * time.Second))
			pong := heartbeat{Type: "pong", ID: e.ID, FrameUS: clock.latest.Load(), ClockUS: time.Since(clock.start).Microseconds(),
				Frames: clock.frames.Load(), Drops: clock.drops.Load() + clock.burstDrops.Load(), CaptureQueueMS: (clock.captureUS.Load() + 500) / 1000,
				TargetRate: rates.target.bitrate, TargetSize: rates.target.size, Changes: rates.changes, LastAdjustment: rates.lastAdjustment}
			if err := reply.Encode(pong); err != nil {
				return fmt.Errorf("heartbeat: %w", err)
			}
			m.control.SetWriteDeadline(time.Now().Add(time.Second))
			if err := c.keepActive(now, e.Hidden, resume != ""); err != nil {
				return fmt.Errorf("foreground activity: %w", err)
			}
			if resume != "" {
				if err := c.handle(input{Type: resume}); err != nil {
					return fmt.Errorf("resume video: %w", err)
				}
			}
			continue
		}
		current := e.current(time.Since(clock.start).Microseconds())
		if current {
			m.control.SetWriteDeadline(time.Now().Add(time.Second))
			if err := c.handle(e); err != nil {
				return fmt.Errorf("device input: %w", err)
			}
			if e.Type == "down" && len(c.fingers) == 1 && c.fingers[e.ID].ID != 0 && rates.startMotion(time.Since(clock.start), clock) {
				if err := c.setVideoLimits(rates.target, false); err != nil {
					return fmt.Errorf("video limits: %w", err)
				}
			}
			// A fling continues after lift. Keep upgrades out of that
			// motion without delaying rate changes or emergency cuts.
			if e.Type == "up" || e.Type == "scroll" {
				rates.scrollUntil = time.Since(clock.start) + 750*time.Millisecond
			}
		}
		if e.Type == "paste" {
			// Confirm the control socket write, never echo text or infer
			// that an Android app actually inserted it.
			stream.SetWriteDeadline(time.Now().Add(2 * time.Second))
			if err := reply.Encode(map[string]any{"type": "paste", "id": e.ID, "accepted": current && e.validPaste()}); err != nil {
				return err
			}
		}
		if !current {
			// Only an explicitly discarded press is safe to retry during
			// a touch test. A late picture alone cannot establish this.
			if e.Type == "down" {
				stream.SetWriteDeadline(time.Now().Add(2 * time.Second))
				if err := reply.Encode(map[string]any{"type": "expired", "id": e.ID}); err != nil {
					return err
				}
			}
			continue
		}
		if len(c.fingers) == 0 {
			contact.Stop()
		} else if e.Type == "down" {
			contact.Reset(holdLimit)
		}
	}
}
