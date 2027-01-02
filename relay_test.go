package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wt "github.com/quic-go/webtransport-go"
)

func TestDeviceModeFlags(t *testing.T) {
	const addr = "https://phone.example.com"
	good := config{connect: "device.wt-device"}
	if err := good.validateMode(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []config{
		{relayDir: "relay", origin: addr}, {relayDir: "relay", serial: "phone"},
		{initDir: "relay"}, {initDir: "relay", origin: addr, check: true}, {proxy: true},
		{relayDir: "relay", proxy: true, cert: "fullchain.pem", key: "privkey.pem"},
		{relayDir: "relay", key: "privkey.pem"}, {media: ":8443"},
		{udpListen: "127.0.0.1:9000"},
		func() config { c := good; c.tokenFile = "browser.key"; return c }(),
		func() config { c := good; c.relayDir = "relay"; return c }(),
		func() config { c := good; c.listen = "0.0.0.0:8787"; return c }(),
	} {
		if c.validateMode() == nil {
			t.Fatal("accepted conflicting roles")
		}
	}
	for _, u := range []string{"http://phone.test", addr + "/", addr + ":443", addr + ":65536", addr + "?key", "https://a@b", addr + devicePath, "https://", "https://[phone.example.com]", "https://sample..test", "https://phone;invalid.test", "https://phone.test:"} {
		if validOrigin(u) {
			t.Errorf("accepted %s", u)
		}
	}
}

func TestRelayRetiresOnlyTheNamedVideoWrite(t *testing.T) {
	var active, other relayVideo
	var stopped int
	active.writes.Store(uint64(10), func() { stopped++ })
	active.writes.Store(uint64(14), func() { t.Fatal("retired the replacement stream") })
	other.writes.Store(uint64(10), func() { t.Fatal("crossed session boundary") })
	packet := retirePacket(10)
	if string(packet) != "\x74\x00\x00\x00\x00\x00\x00\x00\x0a" {
		t.Fatalf("unexpected device packet %x", packet)
	}
	for _, p := range [][]byte{nil, packet[:8], append([]byte{0}, packet[1:]...), retirePacket(6)} {
		if active.fromDevice(p, true) || stopped != 0 {
			t.Fatal("invalid or unrelated packet reached the browser or sender")
		}
	}
	if active.fromDevice(packet, false) || active.fromDevice(packet, true) || stopped != 1 {
		t.Fatal("retirement must work without audio, remain local and act only once")
	}
	aac := make([]byte, audioDatagram)
	if active.fromDevice(aac, false) || !active.fromDevice(aac, true) || active.fromDevice(append(aac, 0), true) {
		t.Fatal("audio filtering changed")
	}
}

func TestRelayAccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	page := "https://" + tcp.Addr().String()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	addr := udp.LocalAddr().String()
	origin := "https://" + addr
	cert, err := localCertificate()
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	browser, device := newToken(), newToken()
	g := &gateway{host: tcp.Addr().String(), origin: page, udpHost: addr, tokenHash: sha256.Sum256([]byte(browser)), relay: newRelay(device), pending: make(chan struct{}, 12)}
	done := make(chan error, 1)
	go func() { done <- g.serve(ctx, cert, tcp, udp) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	d := &wt.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}
	defer d.Close()
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: d.TLSClientConfig.Clone()}, Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	config, err := client.Get(page + "/config")
	if err != nil {
		t.Fatal(err)
	}
	defer config.Body.Close()
	var public struct {
		Endpoint string
		Relay    bool
	}
	if err := json.NewDecoder(config.Body).Decode(&public); err != nil || public.Endpoint != origin+"/control" || !public.Relay || config.Header.Get("Alt-Svc") != "" || !strings.Contains(config.Header.Get("Content-Security-Policy"), origin) {
		t.Fatalf("invalid split-port configuration: %+v (%v)", public, err)
	}
	headers := func(key string) http.Header {
		return http.Header{"Origin": {origin}, "Authorization": {"Bearer " + key}}
	}
	for _, tc := range []struct {
		path string
		h    http.Header
		want int
	}{
		{"/device/v4", headers(device), http.StatusMisdirectedRequest},
		{devicePath, headers(browser), 401},
		{devicePath, http.Header{"Origin": {page}, "Authorization": {"Bearer " + device}}, 403},
		{"/control", headers(browser), 403},
		{devicePath + "?debug", headers(device), 403},
		{devicePath, http.Header{"Origin": {"https://another.example.org"}, "Authorization": {"Bearer " + device}}, 403},
	} {
		res, s, err := d.Dial(ctx, origin+tc.path, tc.h)
		if err == nil || s != nil || res == nil || res.StatusCode != tc.want || res.Header.Get(webPortHeader) != "" {
			t.Fatalf("expected status %d on %s, got %v", tc.want, tc.path, err)
		}
	}
	noop := func(string) {}
	if err := runDevice(ctx, access{origin: origin, key: device}, nil, x509.NewCertPool(), noop, nil); !errors.Is(err, errRelayCert) {
		t.Fatalf("untrusted certificate: %v", err)
	}
	if err := runDevice(ctx, access{origin: origin, key: browser}, nil, roots, noop, nil); !errors.Is(err, errDeviceKey) {
		t.Fatalf("wrong role: %v", err)
	}
	rejection := func(token string, want int) {
		t.Helper()
		_, s, err := d.Dial(ctx, origin+"/control", http.Header{"Origin": {page}})
		if err != nil {
			t.Fatal(err)
		}
		defer s.CloseWithError(0, "")
		control, err := s.OpenStreamSync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		control.SetDeadline(time.Now().Add(16 * time.Second))
		if err := json.NewEncoder(control).Encode(hello{Token: token, Session: newToken(), Quality: "fast", TouchBytes: moveSize, Decoders: []decoderOffer{{Codec: "h264"}}}); err != nil {
			t.Fatal(err)
		}
		var reply struct {
			Type string
			Code int
		}
		decoder := json.NewDecoder(control)
		if want == 504 {
			if err := decoder.Decode(&reply); err != nil || reply.Type != "waiting" {
				t.Fatalf("missing device wait notice: %+v, %v", reply, err)
			}
		}
		if err := decoder.Decode(&reply); err != nil || reply.Type != "error" || reply.Code != want {
			t.Fatalf("expected %v, got %+v, %v", want, reply, err)
		}
	}
	rejection(browser, 504)
	answer, first, err := d.Dial(ctx, origin+devicePath, headers(device))
	if err != nil {
		t.Fatal(err)
	}
	defer first.CloseWithError(0, "")
	if got := browserPage("127.0.0.1", answer.Header); got != page {
		t.Fatalf("announced browser URL %q, want %q", got, page)
	}
	res, _, err := d.Dial(ctx, origin+devicePath, headers(device))
	if err == nil || res == nil || res.StatusCode != 409 {
		t.Fatal("replaced a connected device")
	}
	rejection(device, 401)
	probe, stop := context.WithTimeout(ctx, 80*time.Millisecond)
	defer stop()
	if _, err := first.AcceptStream(probe); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unauthorized capture started: %v", err)
	}
}

func TestBrowserPage(t *testing.T) {
	for host, want := range map[string]string{"phone.example": "443", "phone.example:9443": "9443", "[2001:db8::1]": "443"} {
		if got := httpsPort(host); got != want {
			t.Errorf("public web port for %q = %q, want %q", host, got, want)
		}
	}
	for _, ports := range [][]string{nil, {""}, {"0"}, {"65536"}, {"443", "443"}, {"8443/path"}, {"443@example.com"}, {"https://example.com"}} {
		if page := browserPage("phone.example", http.Header{webPortHeader: ports}); page != "" {
			t.Errorf("accepted %q as %q", ports, page)
		}
	}
	if got := browserPage("phone.example", http.Header{webPortHeader: {"443"}}); got != "https://phone.example" {
		t.Fatal(got)
	}
	if got := browserPage("2001:db8::1", http.Header{webPortHeader: {"9443"}}); got != "https://[2001:db8::1]:9443" {
		t.Fatal(got)
	}
}

func TestReadDeviceKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "device")
	key := newToken()
	if err := os.WriteFile(p, []byte(key+"\r\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := readKey(p); got != key || err != nil {
		t.Fatal("valid device key refused")
	}
	for _, bad := range []string{"short", key + "\n" + key, strings.Repeat("x", 257)} {
		if validKey(bad) {
			t.Error("accepted malformed device key")
		}
	}
}
