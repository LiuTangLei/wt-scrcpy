package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wt "github.com/quic-go/webtransport-go"
)

const devicePath = "/device/v5"
const webPortHeader = "Wt-Scrcpy-Web-Port"

// Use the same control ping for both legs. The device round trip is timed
// entirely on the relay, with Go's monotonic clock. No clock synchronization,
// extra probes, or samples from a previous QUIC handshake are involved.
type relayTiming struct {
	mu      sync.Mutex
	pending map[uint32]time.Time
}

func (t *relayTiming) request(line []byte) []byte {
	var ping struct {
		Type string
		ID   uint32
	}
	if json.Unmarshal(line, &ping) == nil && ping.Type == "ping" {
		t.mu.Lock()
		// The browser probes once per second with an 8.5-second timeout.
		if len(t.pending) >= 12 {
			clear(t.pending)
		}
		t.pending[ping.ID] = time.Now()
		t.mu.Unlock()
	}
	return line
}

func (t *relayTiming) reply(line []byte) []byte {
	var pong heartbeat
	if json.Unmarshal(line, &pong) != nil || pong.Type != "pong" {
		return line
	}
	t.mu.Lock()
	start, ok := t.pending[pong.ID]
	delete(t.pending, pong.ID)
	t.mu.Unlock()
	if !ok {
		return line
	}
	rtt := time.Since(start).Round(time.Millisecond).Milliseconds()
	pong.DeviceRTT = &rtt
	reply, _ := json.Marshal(pong)
	return reply
}

// A device opens a waiting WebTransport session from behind NAT. It can
// serve exactly one operator, so no stream or touch ever spans operators.
type relay struct {
	keyHash  [32]byte
	occupied atomic.Bool
	waiting  chan *wt.Session
}

func newRelay(key string) *relay {
	return &relay{keyHash: sha256.Sum256([]byte(key)), waiting: make(chan *wt.Session)}
}

func (g *gateway) acceptDevice(w http.ResponseWriter, req *http.Request) {
	if !g.validConnect(req, devicePath) {
		http.Error(w, "Invalid device connection", http.StatusForbidden)
		return
	}
	r := g.relay
	key, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	hash := sha256.Sum256([]byte(key))
	if !ok || len(req.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare(hash[:], r.keyHash[:]) != 1 {
		http.Error(w, "Device key required", http.StatusUnauthorized)
		return
	}
	if !r.occupied.CompareAndSwap(false, true) {
		http.Error(w, "Device already attached", http.StatusConflict)
		return
	}
	defer r.occupied.Store(false)
	w.Header().Set(webPortHeader, httpsPort(g.host))
	s, err := g.transport.Upgrade(w, req)
	if err != nil {
		http.Error(w, "WebTransport required", http.StatusBadRequest)
		return
	}
	select {
	case r.waiting <- s:
		<-s.Context().Done()
	case <-s.Context().Done():
	}
}

// A NAT path can disappear without a close packet. Opening a stream or
// queueing a write does not prove the waiting phone is still reachable.
// The device sends its first line before launching capture. Read that line
// within the existing handshake, without adding another round trip.
func startDevice(ctx context.Context, device *wt.Session, h hello) (*wt.Stream, *bufio.Scanner) {
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	remote, err := device.OpenStreamSync(probe)
	if err != nil {
		return nil, nil
	}
	deadline, _ := probe.Deadline()
	remote.SetDeadline(deadline)
	if err := json.NewEncoder(remote).Encode(h); err != nil {
		return nil, nil
	}
	lines := messages(remote)
	stop := context.AfterFunc(ctx, func() { remote.CancelRead(0) })
	defer stop()
	if !lines.Scan() || ctx.Err() != nil {
		return nil, nil
	}
	remote.SetDeadline(time.Time{})
	return remote, lines
}

// A device retry can be ten seconds away. Keep the authenticated stream
// (and Cancel) alive through a full backoff interval.
func (r *relay) attach(ctx context.Context, control *wt.Stream, h hello) (*wt.Session, *wt.Stream, *bufio.Scanner) {
	wait, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	notice := time.After(400 * time.Millisecond)
	for {
		select {
		case <-wait.Done():
			return nil, nil, nil
		case <-notice:
			notice = nil
			if relayLine(control, []byte(`{"type":"waiting"}`)) != nil {
				return nil, nil, nil
			}
		case device := <-r.waiting:
			remote, lines := startDevice(wait, device, h)
			if lines == nil {
				device.CloseWithError(0, "unreachable")
				continue
			}
			// Forward even an explicit rejection. Never retry a refusal.
			if relayLine(control, lines.Bytes()) != nil {
				device.CloseWithError(0, "browser left")
				return nil, nil, nil
			}
			return device, remote, lines
		}
	}
}

// The relay terminates both encrypted connections. It never forwards the
// browser key, interprets codec payloads or accepts a target address.
func (r *relay) forward(browser *wt.Session, control *wt.Stream, input *bufio.Scanner, h hello) bool {
	ctx, cancel := context.WithCancel(browser.Context())
	defer cancel()
	device, remote, lines := r.attach(ctx, control, h)
	if device == nil {
		if ctx.Err() == nil {
			reject(browser, control, 504, "offline")
		}
		return false
	}
	defer device.CloseWithError(0, "detached")

	var video relayVideo
	go video.forward(ctx, device, browser)
	go relayDatagrams(ctx, browser, device, func(data []byte) bool {
		return len(data) == moveSize || len(data) == feedbackSize || len(data) == edgeSize
	})
	go relayDatagrams(ctx, device, browser, func(data []byte) bool {
		return video.fromDevice(data, h.Audio)
	})
	// Only the device responds to pings, so the displayed RTT includes
	// both network legs. A FIN reaches the operator after scrcpy cleanup.
	timing := relayTiming{pending: make(map[uint32]time.Time)}
	failed := make(chan error, 2)
	go func() { failed <- relayInput(ctx, browser, device) }()
	go func() {
		err := relayMessages(control, remote, input, 12*time.Second, timing.request)
		if err == nil {
			err = remote.Close()
		}
		if err != nil {
			failed <- err
		}
	}()
	replies := make(chan error, 1)
	go func() {
		replies <- relayMessages(remote, control, lines, 18*time.Second, timing.reply)
	}()
	select {
	case <-ctx.Done():
		return false
	case <-failed:
	case err := <-replies:
		if err == nil {
			return true
		}
	}
	if ctx.Err() == nil {
		browser.CloseWithError(502, "device disconnected")
	}
	return false
}

// The input stream is independent of heartbeat and media traffic.
// An unexpected EOF is a broken session even if probes are still flowing.
func relayInput(ctx context.Context, browser, device *wt.Session) error {
	in, err := browser.AcceptUniStream(ctx)
	if err != nil {
		return err
	}
	out, err := device.OpenUniStreamSync(ctx)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return err
}

func relayLine(to *wt.Stream, line []byte) error {
	to.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err := to.Write(append(line, '\n'))
	return err
}

func relayMessages(from, to *wt.Stream, lines *bufio.Scanner, timeout time.Duration, process func([]byte) []byte) error {
	// The browser cannot probe until Android sends ready. Device startup
	// alone can consume the 12 s heartbeat allowance. Give both directions
	// the page's opening deadline, then apply the normal per-line limit.
	silence := 18 * time.Second
	for {
		from.SetReadDeadline(time.Now().Add(silence))
		silence = timeout
		if !lines.Scan() {
			return lines.Err()
		}
		if err := relayLine(to, process(lines.Bytes())); err != nil {
			return err
		}
	}
}

func relayDatagrams(ctx context.Context, from, to *wt.Session, allowed func([]byte) bool) {
	for {
		data, err := from.ReceiveDatagram(ctx)
		if err != nil {
			return
		}
		if allowed(data) {
			_ = to.SendDatagram(data)
		}
	}
}

// Each relay session owns a small set of outgoing video writes. A
// retirement hint is consumed here and never reaches the browser.
type relayVideo struct {
	writes sync.Map // device stream ID → cancel browser write
}

const retireHint byte = 0x74

func retirePacket(id uint64) []byte {
	var packet [9]byte
	packet[0] = retireHint
	be.PutUint64(packet[1:], id)
	return packet[:]
}

func (v *relayVideo) fromDevice(data []byte, audio bool) bool {
	if len(data) == 9 && data[0] == retireHint {
		if stop, ok := v.writes.LoadAndDelete(be.Uint64(data[1:])); ok {
			stop.(func())()
		}
	}
	return audio && len(data) >= 13 && len(data) <= audioDatagram
}

func (v *relayVideo) forward(ctx context.Context, from, to *wt.Session) {
	// Two independent video lanes and AAC. Bound resets in flight too.
	slots := make(chan struct{}, 4)
	path := mediaPath(to.Context())
	signal := func() {
		start := time.Now()
		if rising, rate := path.inspect(ctx); rising {
			_ = from.SendDatagram([]byte{queueHint})
			pauseVideo(ctx, burstPause-time.Since(start))
		} else if rate != 0 {
			var b [5]byte
			b[0] = windowHint
			be.PutUint32(b[1:], rate)
			_ = from.SendDatagram(b[:])
		}
	}
	for {
		in, err := from.AcceptUniStream(ctx)
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				v.lane(ctx, in, to, signal)
			}()
		case <-ctx.Done():
			in.CancelRead(1)
			return
		}
	}
}

func (v *relayVideo) lane(ctx context.Context, in *wt.ReceiveStream, to *wt.Session, signal func()) {
	setup, stop := context.WithTimeout(ctx, time.Second)
	out, err := to.OpenUniStreamSync(setup)
	stop()
	if err != nil {
		in.CancelRead(1)
		return
	}
	// Backpressure must reach the source. Never queue whole frames at
	// the relay. If the reader stalls, abandon this lane at both hops.
	buf := make([]byte, 16<<10)
	var kind byte
	for {
		n, err := in.Read(buf)
		if n > 0 {
			if kind == 0 {
				kind = buf[0]
				if kind == 1 {
					id := uint64(in.StreamID())
					v.writes.Store(id, func() { out.CancelWrite(1) })
					defer v.writes.Delete(id)
				}
			}
			if kind == 1 { // A video burst must never pause the audio lane.
				signal()
			}
			out.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
			if _, writeErr := out.Write(buf[:n]); writeErr != nil {
				in.CancelRead(1)
				out.CancelWrite(1)
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				out.Close()
			} else {
				out.CancelWrite(1)
			}
			return
		}
	}
}
