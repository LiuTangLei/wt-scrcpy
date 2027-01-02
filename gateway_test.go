package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	wt "github.com/quic-go/webtransport-go"
)

// Only the three sockets at the Android boundary are synthetic. Authentication,
// control framing, TLS, HTTP/3, WebTransport and media framing are real.
func TestMirrorLifecycle(t *testing.T) {
	for _, end := range []string{"client disconnect", "gateway shutdown", "profile change"} {
		t.Run(end, func(t *testing.T) { checkMirrorLifecycle(t, end, false) })
		t.Run("relay/"+end, func(t *testing.T) { checkMirrorLifecycle(t, end, true) })
	}
	for _, end := range []string{"local stop", "stale confirmations", "input ended"} {
		t.Run("relay/"+end, func(t *testing.T) { checkMirrorLifecycle(t, end, true) })
	}
}

func checkMirrorLifecycle(t *testing.T, end string, reverse bool) {
	tcp, udp := listenGateway(t)
	defer tcp.Close()
	defer udp.Close()
	addr := tcp.Addr().String()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	g := &gateway{pending: make(chan struct{}, 4)}
	cert, err := g.configure(config{listen: addr})
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	dial := &wt.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer dial.Close()
	m := &mirror{name: "fixture", encoder: videoEncoder{"h265", "test.hevc", "hw"}, fps: 120, cancel: func() {}}
	if end == "profile change" {
		m.exited = make(chan struct{})
	}
	pair := func(dst *net.Conn) net.Conn {
		var peer net.Conn
		*dst, peer = net.Pipe()
		peer.SetDeadline(deadline)
		t.Cleanup(func() { peer.Close(); (*dst).Close() })
		return peer
	}
	control, video, audio := pair(&m.control), pair(&m.video), pair(&m.audio)
	g.startMirror = func(_ context.Context, q profile, h hello) (*mirror, error) {
		if h.Token != "" || h.Session != "" || h.Reload || !h.Audio || q != profiles["fast"] || h.frameRate(m.encoder) != 120 {
			t.Error("incorrect device request or token exposed to device layer")
		}
		return m, nil
	}
	var stopDevice context.CancelFunc
	var retry deviceRetry
	if reverse {
		var deviceCtx context.Context
		deviceCtx, stopDevice = context.WithCancel(ctx)
		defer stopDevice()
		key, start := newToken(), g.startMirror
		g.startMirror = nil
		g.origin, g.pinned, g.relay = "https://"+addr, nil, newRelay(key)
		done := make(chan error, 1)
		go func() {
			done <- runDevice(deviceCtx, access{origin: "https://" + addr, key: key}, start, roots, func(string) {}, &retry)
		}()
		defer func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(3 * time.Second):
				t.Error("device did not stop")
			}
		}()
	}
	stopped := make(chan error, 1)
	go func() { stopped <- g.serve(ctx, cert, tcp, udp) }()
	defer func() {
		cancel()
		select {
		case err := <-stopped:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("gateway shutdown timed out")
		}
	}()
	_, s, err := dial.Dial(ctx, "https://"+addr+"/control", http.Header{"Origin": {g.origin}})
	if err != nil {
		t.Fatal(err)
	}
	stream, err := s.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	stream.SetDeadline(deadline)
	in, err := s.OpenUniStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	inputs := json.NewEncoder(in)
	enc, dec := json.NewEncoder(stream), json.NewDecoder(stream)
	var order uint32
	send := func(v any) {
		t.Helper()
		writer := enc
		if e, ok := v.(input); ok && e.Type != "ping" {
			order++
			e.Order = order
			v = e
			writer = inputs
		}
		if err := writer.Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	send(hello{Token: g.temporaryKey, Session: newToken(), Reload: true, Quality: "fast", Audio: true, TouchBytes: moveSize, Decoders: []decoderOffer{{Codec: "h265", PreferHardware: true}}})
	var msg struct {
		Type, Codec, Kind, Encoder string
		FPS, ID, Code              int
		ClockUs, FrameUs           int64
		DeviceRTT                  *int64
		Accepted                   bool
		Text                       string
	}
	wantMsg := func(kind string) {
		t.Helper()
		err := dec.Decode(&msg)
		// The browser and device dial concurrently. The relay sends
		// one progress notice if the device takes more than 400 ms.
		if err == nil && reverse && kind == "starting" && msg.Type == "waiting" {
			err = dec.Decode(&msg)
		}
		if err != nil || msg.Type != kind {
			t.Fatalf("expected %q, got %q (%v)", kind, msg.Type, err)
		}
	}
	wantMsg("starting")
	wantMsg("ready")
	if reverse {
		// A notification that raced with a successful connection
		// must not tear down control or media for the operator.
		retry.replace(nil)
	}
	if msg.FPS != 120 || msg.Kind != "hw" || msg.Codec != "h265" || msg.Encoder != "test.hevc" {
		t.Fatalf("bad negotiation: %+v", msg)
	}
	write := func(w io.Writer, data []byte) {
		t.Helper()
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	read := func(r io.Reader, n int) []byte {
		t.Helper()
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	receive := func(kind byte) *wt.ReceiveStream {
		t.Helper()
		r, err := s.AcceptUniStream(ctx)
		if err != nil {
			t.Fatal(err)
		}
		r.SetReadDeadline(deadline)
		if got := read(r, 1)[0]; got != kind {
			t.Fatalf("unexpected stream %d", got)
		}
		return r
	}
	var sound videoWire
	sound.record(0x40000000, 0, 2, "\x11\x90")
	write(audio, append([]byte("\x00aac"), sound.Bytes()...))
	ar := receive(2)
	if got := read(ar, sound.Len()); !bytes.Equal(got, sound.Bytes()) {
		t.Error("AAC configuration changed")
	}
	// A single datagram loss must leave the following packet independently
	// usable, including across the second WebTransport hop.
	var units videoWire
	for i := range 2 {
		var unit videoWire
		unit.record(0x20000000, 532+uint32(i)*21333, 3, "aac")
		write(audio, unit.Bytes())
		units.Write(unit.Bytes())
		if got, err := s.ReceiveDatagram(ctx); err != nil || !bytes.Equal(got, units.Bytes()) {
			t.Fatalf("AAC packet %d: got %x, error %v", i, got, err)
		}
	}
	var large videoWire
	large.record(0, 43198, audioDatagram, strings.Repeat("a", audioDatagram))
	write(audio, large.Bytes())
	if got := read(ar, large.Len()); !bytes.Equal(got, large.Bytes()) {
		t.Error("oversized AAC unit was fragmented or lost")
	}
	audio.Close()
	if _, err := ar.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("audio should end independently: %v", err)
	}
	// Walk three groups, verifying that the third reuses the first lane.
	var lanes [2]*wt.ReceiveStream
	var stamp uint64
	const config = "\x00\x00\x00\x01\x42\x01\x01\x01\x40\x00\x00\x03\x00\xa0\x00\x00\x03\x00\x00\x03\x00\x78"
	for i := range 3 {
		w, h := uint32(480), uint32(1024)
		if i == 2 {
			w, h = h, w
		}
		var wire videoWire
		if i != 1 {
			wire.record(0x80000000, w, h, "")
			wire.record(0x40000000, 0, uint32(len(config)), config)
		}
		wire.record(0x20000000, 123+uint32(i), 3, "idr")
		write(video, wire.Bytes())
		if i < 2 {
			lanes[i] = receive(1)
		}
		r := lanes[i%2]
		hdr := read(r, 13)
		if be.Uint32(hdr) != 0x80000001+uint32(i) || be.Uint32(hdr[4:]) != w || be.Uint32(hdr[8:]) != h {
			t.Fatalf("bad group: %x", hdr)
		}
		if name := read(r, int(hdr[12])); string(name) != "hvc1.1.2.L120.A0" {
			t.Fatalf("HEVC %q", name)
		}
		frame := read(r, 12+len(config)+3)
		if be.Uint64(frame) <= stamp || string(frame[12:]) != config+"idr" {
			t.Fatal("bad HEVC frame")
		}
		stamp = be.Uint64(frame)
	}
	// Replies refer only to the submitted operation. Android clipboard
	// contents must never flow back to the browser.
	send(input{Type: "paste", Text: "note", ID: 7, UntilUS: int64(stamp) + 5_000_000})
	if packet := read(control, 18); packet[0] != 9 || string(packet[14:]) != "note" {
		t.Fatal("missing paste on Android control socket")
	}
	wantMsg("paste")
	if msg.ID != 7 || !msg.Accepted || msg.Text != "" {
		t.Fatal("bad paste receipt")
	}
	send(input{Type: "paste", Text: "old", ID: 8, UntilUS: 1})
	wantMsg("paste")
	if msg.ID != 8 || msg.Accepted || msg.Text != "" {
		t.Fatal("expired paste must be rejected without echoing text")
	}
	// Late operations may survive in reliable QUIC buffers. They must
	// never reach ADB ahead of the next current touch.
	send(input{Type: "key", Key: "Home", UntilUS: 1})
	send(input{Type: "down", ID: 29, W: 1024, H: 480, X: 5, Y: 10})
	touch := input{Type: "down", ID: 30, UntilUS: int64(stamp) + 5_000_000, W: 1024, H: 480, X: 20, Y: 80}
	send(touch)
	wantMsg("expired")
	if msg.ID != 29 {
		t.Fatalf("expected only the expired touch ID, got %d", msg.ID)
	}
	if packet := read(control, 32); packet[0] != 2 || packet[1] != 0 || be.Uint64(packet[2:]) != 30 {
		t.Fatal("missing down")
	}
	// One timed sample, the same layout as the browser's DataView.
	datagram := make([]byte, moveSize)
	copy(datagram, []byte{
		0, 0, 0, 30, 0, 0, 0, 1, // finger, sequence
		0, 27, 0, 80, 4, 0, 1, 224, // x, y, 1024 x 480
	})
	be.PutUint64(datagram[16:], uint64(touch.UntilUS))
	be.PutUint32(datagram[24:], 1234)
	if err := s.SendDatagram(datagram); err != nil {
		t.Fatal(err)
	}
	if packet := read(control, 32); packet[1] != 2 || be.Uint32(packet[10:]) != 27 || be.Uint32(packet[24:]) != 1234 {
		t.Fatal("missing move")
	}
	// A delayed copy, a truncated packet and an expired new position
	// cannot inject a second move before the next contact goes down.
	if err := s.SendDatagram(datagram); err != nil {
		t.Fatal(err)
	}
	datagram[7], datagram[9] = 2, 50
	if err := s.SendDatagram(datagram[:moveSize-1]); err != nil {
		t.Fatal(err)
	}
	be.PutUint64(datagram[16:], 1)
	if err := s.SendDatagram(datagram); err != nil {
		t.Fatal(err)
	}
	send(input{Type: "ping", ID: 97})
	wantMsg("pong")
	if msg.ID != 97 || uint64(msg.FrameUs) != stamp || msg.ClockUs < msg.FrameUs {
		t.Fatalf("heartbeat mismatch: %+v, rendered %d", msg, stamp)
	}
	if reverse != (msg.DeviceRTT != nil) {
		t.Fatal("per-leg QUIC measurements must be sent only on the relay")
	}
	if got := read(control, 1)[0]; got != 0x72 {
		t.Fatalf("expected foreground activity after first probe, got %x", got)
	}
	send(input{Type: "down", ID: 31, UntilUS: msg.ClockUs + 5_000_000, W: 1024, H: 480, X: 125, Y: 96})
	if packet := read(control, 32); packet[0] != 2 || packet[1] != 0 || be.Uint64(packet[2:]) != 31 {
		t.Fatal("missing second down")
	}
	// Without a pointerup, send one cancellation for both fingers before ADB closes.
	switch end {
	case "local stop":
		stopDevice()
	case "input ended":
		if err := in.Close(); err != nil {
			t.Fatal(err)
		}
	case "stale confirmations":
		// Keep the session open. None of these packets may renew a
		// contact after the first one, even if many more arrive.
		control.SetReadDeadline(time.Now().Add(1100 * time.Millisecond))
		go func() {
			var b [feedbackSize]byte
			for i := uint32(0); i < 25; i++ {
				id, seq, until := uint32(31), uint32(1), msg.ClockUs+2_000_000
				switch i % 3 {
				case 1:
					id, seq = 29, i+1 // another gesture
				case 2:
					seq, until = i+1, 1 // expired
				}
				be.PutUint32(b[40:], id)
				be.PutUint32(b[44:], seq)
				be.PutUint64(b[48:], uint64(until))
				if s.SendDatagram(b[:]) != nil {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		}()
	case "gateway shutdown":
		cancel()
	case "profile change":
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
	default:
		go s.CloseWithError(0, "")
	}
	held := map[uint64]uint32{30: 27, 31: 125}
	packet := read(control, 32)
	id := be.Uint64(packet[2:])
	if x, ok := held[id]; !ok || packet[0] != 2 || packet[1] != 3 || be.Uint32(packet[10:]) != x || be.Uint16(packet[22:]) != 0 {
		t.Fatalf("invalid gesture cancellation %x", packet)
	}
	if end == "stale confirmations" {
		control.SetReadDeadline(deadline)
		go s.CloseWithError(0, "")
	}
	if _, err := control.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("ADB control left open: %v", err)
	}
	if end == "local stop" {
		wantMsg("error")
		if msg.Code != 410 {
			t.Fatalf("expected a device stop, got %+v", msg)
		}
		s.CloseWithError(0, "")
	}
	if end == "profile change" {
		if g.operator.Load() == nil || s.Context().Err() != nil {
			t.Fatal("gateway acknowledged the switch before scrcpy exited")
		}
		close(m.exited)
		select {
		case <-s.Context().Done():
			if g.operator.Load() != nil {
				t.Fatal("gateway is still busy after acknowledging the switch")
			}
		case <-ctx.Done():
			t.Fatal("no acknowledgement for profile change")
		}
	}
}

func TestSelectAuthorizedDevice(t *testing.T) {
	const list = "List of devices attached\r\nfixture\tdevice\r\nsecond\tdevice\r\nbad\toffline\r\nusb\tunauthorized\r\nlinux\tno permissions (missing udev rules?)\r\n"
	if got, err := authorizedDevices(list, "fixture"); err != nil || len(got) != 1 || got[0] != "fixture" {
		t.Fatal(got, err)
	}
	for serial, reason := range map[string]string{"": "multiple", "usb": "unauthorized", "bad": "offline", "linux": "udev", "absent": "no matching"} {
		if _, err := authorizedDevices(list, serial); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("selection %q: %v", serial, err)
		}
	}
}
