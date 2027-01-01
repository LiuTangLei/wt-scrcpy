package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	wt "github.com/quic-go/webtransport-go"
)

func localCertificate() (tls.Certificate, error) {
	leaf, err := (&pinnedTransport{host: "127.0.0.1"}).leaf(time.Now())
	if err != nil {
		return tls.Certificate{}, err
	}
	return *leaf, nil
}

func clientPrefix(t *testing.T, page []byte) string {
	t.Helper()
	_, src, ok := strings.Cut(string(page), `<script type="module" src="`)
	prefix, _, end := strings.Cut(src, `app.js"`)
	if !ok || !end || !strings.HasPrefix(prefix, "/ui/") || !strings.HasSuffix(prefix, "/") {
		t.Fatal("missing versioned entry point")
	}
	return prefix
}

func TestEmbeddedClient(t *testing.T) {
	client := func(endpoint string) (*http.ServeMux, string) {
		mux := http.NewServeMux()
		if err := (&gateway{udpHost: endpoint}).registerAssets(mux); err != nil {
			t.Fatal(err)
		}
		page := httptest.NewRecorder()
		mux.ServeHTTP(page, httptest.NewRequest("GET", "/", nil))
		return mux, clientPrefix(t, page.Body.Bytes())
	}
	mux, prefix := client("phone.example.com")
	if _, other := client("phone.example.com:8443"); prefix == other {
		t.Fatal("the media worker would retain the old connection policy")
	}
	for _, file := range []string{"index.html", "app.js", "remote.css", "coast.svg", "icon.png"} {
		want, err := assets.ReadFile("web/" + file)
		if err != nil {
			t.Fatal(err)
		}
		url := prefix + file
		if file == "index.html" {
			url = "/"
			want = bytes.Replace(want, []byte("<html "), []byte(`<html data-media="phone.example.com" `), 1)
			want = bytes.ReplaceAll(want, []byte(`="./`), []byte(`="`+prefix))
		} else if file == "icon.png" {
			url = "/icon.png"
		}
		for _, accept := range []string{"gzip, deflate, br", "gzip;q=0, identity"} {
			req := httptest.NewRequest("GET", url, nil)
			req.Header.Set("Accept-Encoding", accept)
			resp := httptest.NewRecorder()
			mux.ServeHTTP(resp, req)
			immutable := strings.Contains(resp.Header().Get("Cache-Control"), "immutable")
			if immutable != strings.HasPrefix(url, prefix) {
				t.Fatalf("wrong cache lifetime for %s", url)
			}
			body := io.Reader(resp.Body)
			gz := resp.Header().Get("Content-Encoding") == "gzip"
			if gz != (file != "icon.png" && strings.HasPrefix(accept, "gzip,")) {
				t.Fatalf("%s encoding for %s: %v", file, accept, resp.Header())
			}
			if gz {
				reader, err := gzip.NewReader(body)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				body = reader
			}
			got, err := io.ReadAll(body)
			if err != nil || !bytes.Equal(want, got) || resp.Code != 200 || resp.Header().Get("Content-Type") == "" {
				t.Fatalf("failed to serve %s: status %d, %v", file, resp.Code, err)
			}
		}
	}
}

func TestReloadWaitsForVacantDevice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := new(gateway)
		active := &operator{id: [32]byte{1}, done: make(chan struct{})}
		g.operator.Store(active)
		next := &operator{id: [32]byte{2}}
		if g.acquire(t.Context(), next, nil) {
			t.Fatal("another page took the device")
		}
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		var status bytes.Buffer
		if g.acquire(ctx, next, &status) || ctx.Err() != context.DeadlineExceeded || g.operator.Load() != active {
			t.Fatal("reload displaced an active page or ignored its deadline")
		}
		if status.String() != "{\"type\":\"releasing\"}\n" {
			t.Fatalf("missing wait status: %q", status.String())
		}

		// Two authenticated refreshes are waiting for the same cleanup.
		// The losing page must not wait for the winner to leave as well.
		result := make(chan bool, 2)
		for _, p := range []*operator{next, {id: [32]byte{3}}} {
			go func() { result <- g.acquire(t.Context(), p, io.Discard) }()
		}
		synctest.Wait()
		if len(result) != 0 || g.operator.Load() != active {
			t.Fatal("reload did not wait for release")
		}
		g.operator.Store(nil)
		close(active.done)
		synctest.Wait()
		if len(result) != 2 {
			t.Fatal("reload still waiting after cleanup")
		}
		first, second := <-result, <-result
		if first == second || g.operator.Load() == nil {
			t.Fatal("expected exactly one new operator")
		}
	})
}

func TestRejectUnprotectedListener(t *testing.T) {
	for _, c := range []config{
		{listen: "0.0.0.0:443"},
		{listen: "[::]:443", origin: "http://phone.example.org"},
		{listen: "127.0.0.1:8800", origin: "https://phone.example.org"},
		{listen: "127.0.0.1:0000"},
		{listen: "127.0.0.1:65536"},
		{listen: "localhost:8080"},
		{listen: "127.0.0.1:8080", cert: "cert.pem"},
	} {
		if _, err := new(gateway).configure(c); err == nil {
			t.Fatal("accepted incomplete public configuration")
		}
	}
}

func TestPrivateKeyFileAndServerPin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.key")
	if err := generateToken(path); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(path)
	if err != nil || len(strings.TrimSpace(string(first))) != 32 {
		t.Fatal("missing generated key")
	}
	if err = generateToken(path); !errors.Is(err, os.ErrExist) {
		t.Fatal("existing key was not protected")
	}
	again, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(first, again) {
		t.Fatal("key changed")
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("unsafe key permissions")
	}
	if _, err := loadServer(path); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatal("accepted unverified server")
	}
	if _, err := loadServer(path + ".missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("explicit path must not trigger downloads")
	}
	for _, bad := range []string{"weak", strings.Repeat("A", 257), strings.Repeat("1", 32) + " x", strings.Repeat("1", 32) + "\x00"} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := new(gateway).configure(config{listen: "127.0.0.1:8000", tokenFile: path}); err == nil {
			t.Fatal("accepted invalid key file")
		}
	}
}

func listenGateway(t *testing.T) (net.Listener, net.PacketConn) {
	t.Helper()
	tcp, udp, err := listenLoopbackPair()
	if err != nil {
		t.Fatal(err)
	}
	return tcp, udp
}

// Use a process-local trust pool. No system roots, ADB devices or external
// endpoints are touched. Reserve the device to check authentication ordering.
func TestHTTPSAndWebTransport(t *testing.T) {
	tcp, udp := listenGateway(t)
	defer tcp.Close()
	defer udp.Close()
	addr := tcp.Addr().String()
	leaf, err := localCertificate()
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(leaf.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	token := strings.Repeat("Z", 40)
	c := config{listen: addr, origin: "https://" + addr, media: "https://" + addr,
		cert:      write("server.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Certificate[0]})),
		key:       write("server.key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		tokenFile: write("access", []byte(token+"\n"))}
	t.Run("private relay check without a listener", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "relay")
		if err := run(t.Context(), config{initDir: dir, origin: c.origin, media: ":8443"}); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), config{relayDir: dir, cert: c.cert, key: c.key, check: true, listen: addr}); err != nil {
			t.Fatal(err)
		}
	})
	g := &gateway{pending: make(chan struct{}, 12)}
	cert, err := g.configure(c)
	if err != nil {
		t.Fatal(err)
	}
	current := newToken()
	g.operator.Store(&operator{id: sha256.Sum256([]byte(current))})
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	done := make(chan error, 1)
	go func() { done <- g.serve(ctx, cert, tcp, udp) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(2 * time.Second):
			t.Error("gateway did not stop")
		}
	}()
	roots := x509.NewCertPool()
	roots.AddCert(cert.Leaf)
	clientTLS := &tls.Config{RootCAs: roots}
	h := &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS}, Timeout: 3 * time.Second}
	defer h.CloseIdleConnections()
	resp, err := h.Get(c.origin + "/config")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || resp.StatusCode != 200 || bytes.Contains(b, []byte(token)) || !bytes.Contains(b, []byte(`"pins":null`)) || !bytes.Contains(b, []byte(c.origin+"/control")) || resp.Header.Get("Alt-Svc") == "" {
		t.Fatal("unexpected public configuration")
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("connection configuration must be fresh")
	}
	page, err := h.Get(c.origin + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(page.Body)
	page.Body.Close()
	if err != nil || page.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("the entry page must always provide the current revision")
	}
	worker := clientPrefix(t, body) + "transport.js"
	for _, test := range []struct {
		path, host string
		status     int
	}{
		{worker, addr, 200}, {"/app.js", addr, 404}, {"/config", "other.example.org", 421}, {"/control", addr, 403}, {"/local/access.key", addr, 404}, {"/.git/config", addr, 404},
	} {
		req, _ := http.NewRequest(http.MethodGet, c.origin+test.path, nil)
		req.Host = test.host
		r, err := h.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		if r.StatusCode != test.status {
			t.Fatalf("%s status %d", test.path, r.StatusCode)
		}
		if test.path == worker && (!strings.HasPrefix(r.Header.Get("Content-Type"), "text/javascript") || !strings.Contains(r.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") || !strings.Contains(r.Header.Get("Cache-Control"), "immutable")) {
			t.Fatal("invalid client resource headers")
		}
	}

	d := &wt.Transport{TLSClientConfig: clientTLS}
	defer d.Close()
	for _, origin := range []string{"https://another.example.org", ""} {
		_, s, err := d.Dial(ctx, c.origin+"/control", http.Header{"Origin": {origin}})
		if err == nil {
			s.CloseWithError(0, "")
			t.Fatalf("accepted origin %q", origin)
		}
	}
	for _, tc := range []struct {
		key, session string
		want         wt.SessionErrorCode
		touchBytes   int
	}{{"wrong", current, 401, moveSize}, {token, "", 400, moveSize}, {token, current, 426, 0}, {token, newToken(), 409, moveSize}} {
		_, s, err := d.Dial(ctx, c.origin+"/control", http.Header{"Origin": {c.origin}})
		if err != nil {
			t.Fatal(err)
		}
		stream, err := s.OpenStreamSync(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err = json.NewEncoder(stream).Encode(hello{Token: tc.key, Session: tc.session, Quality: "balanced", FPS: 120, TouchBytes: tc.touchBytes, Decoders: []decoderOffer{{Codec: "h265", PreferHardware: true}}}); err != nil {
			t.Fatal(err)
		}
		var rejection struct {
			Type string
			Code wt.SessionErrorCode
		}
		stream.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err = json.NewDecoder(stream).Decode(&rejection); err != nil || rejection.Type != "error" || rejection.Code != tc.want {
			t.Fatalf("missing control rejection %d, got %+v (%v)", tc.want, rejection, err)
		}
		select {
		case <-s.Context().Done():
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		_, closed := s.OpenStream()
		var se *wt.SessionError
		if !errors.As(closed, &se) || se.ErrorCode != tc.want {
			t.Fatalf("want close %d, got %v", tc.want, closed)
		}
	}
}
