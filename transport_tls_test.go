package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// A relay may be online for months. Simulate both sides of the leaf
// handover without changing the clock or waiting for a real rotation.
func TestTransportRotation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "relay")
	c := config{initDir: dir, proxy: true, origin: "Example.ORG:443/", media: "[2001:db8::1]:9443"}
	if err := run(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, transportKey)
	if info, err := os.Stat(secret); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("exposed relay signing key")
	}
	device, err := readAccess(filepath.Join(dir, deviceSetup), false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := device.roots([]byte("custom bundle")); err == nil {
		t.Fatal("a bundle could override relay trust")
	}
	pool, err := device.roots(nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Truncate(time.Second)
	verify := func(p *pinnedTransport, at time.Time, want int) []string {
		t.Helper()
		pins, err := p.hashes(at)
		if err != nil || len(pins) != want {
			t.Fatalf("unexpected pins %d, %v", len(pins), err)
		}
		current, next, err := p.pair(at)
		if err != nil {
			t.Fatal(err)
		}
		for _, cert := range []*tls.Certificate{current, next} {
			if cert == nil {
				continue
			}
			h := sha256.Sum256(cert.Certificate[0])
			if !slices.Contains(pins, base64.StdEncoding.EncodeToString(h[:])) || cert.Leaf.NotAfter.Sub(cert.Leaf.NotBefore) >= 14*24*time.Hour || cert.Leaf.PublicKeyAlgorithm != x509.ECDSA {
				t.Fatal("unsupported browser identity")
			}
			if _, err := cert.Leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "2001:db8::1", CurrentTime: at}); err != nil {
				t.Fatal(err)
			}
			if _, err := cert.Leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "example.org", CurrentTime: at}); err == nil {
				t.Fatal("transport key usable as a website certificate")
			}
		}
		return pins
	}
	launch := func() *pinnedTransport {
		t.Helper()
		g := new(gateway)
		cfg := config{relayDir: dir, listen: "127.0.0.1:8787"}
		if err := g.loadRelay(&cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := g.configure(cfg); err != nil {
			t.Fatal(err)
		}
		if g.host != "example.org" || g.udpHost != "[2001:db8::1]:9443" {
			t.Fatal("invalid endpoints")
		}
		return g.pinned
	}
	p := launch()
	first := verify(p, start, 1)
	rollover := p.current.Leaf.NotAfter.Add(-24 * time.Hour)
	overlap := verify(p, rollover.Add(-30*time.Second), 2)
	updated := verify(p, rollover, 1)
	if first[0] != overlap[0] || first[0] == updated[0] || updated[0] != overlap[1] {
		t.Fatal("a prepared page could lose trust during renewal")
	}
	verify(p, start.Add(120*24*time.Hour), 1)
	verify(p, start, 1)
	restarted := verify(launch(), start, 1)
	if first[0] == restarted[0] {
		t.Fatal("retained an ephemeral transport key")
	}
	_, other, err := newRelayIdentity(start)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secret, []byte(other), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), config{relayDir: dir, check: true}); err == nil {
		t.Fatal("mixed device and relay identities accepted")
	}
}

func TestProxyTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	tcp, udp := listenGateway(t)
	defer tcp.Close()
	defer udp.Close()
	dir := filepath.Join(t.TempDir(), "proxy")
	media := udp.LocalAddr().String()
	const site = "https://phone.example.org:7443"
	if err := run(ctx, config{initDir: dir, origin: site, proxy: true, media: media}); err != nil {
		t.Fatal(err)
	}
	cfg := config{relayDir: dir, listen: tcp.Addr().String(), udpListen: media}
	g := &gateway{pending: make(chan struct{}, 12)}
	if err := g.loadRelay(&cfg); err != nil {
		t.Fatal(err)
	}
	leaf, err := g.configure(cfg)
	if err != nil {
		t.Fatal(err)
	}
	browser, err := readAccess(filepath.Join(dir, browserSetup), true)
	if err != nil {
		t.Fatal(err)
	}
	device, err := readAccess(filepath.Join(dir, deviceSetup), false)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- g.serve(ctx, leaf, tcp, udp) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	client := &http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}
	defer client.CloseIdleConnections()
	for _, test := range []struct {
		host string
		code int
	}{{g.host, 200}, {tcp.Addr().String(), 421}, {"phone.example.org", 421}} {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+tcp.Addr().String()+"/config", nil)
		req.Host = test.host
		req.Header.Set("X-Forwarded-Host", g.host)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || res.StatusCode != test.code {
			t.Fatalf("proxy host %q got %d: %v", test.host, res.StatusCode, err)
		}
		if test.code != 200 {
			continue
		}
		var public struct {
			Endpoint string
			Pins     []string
		}
		digest := sha256.Sum256(leaf.Certificate[0])
		if err := json.Unmarshal(body, &public); err != nil || public.Endpoint != "https://"+media+"/control" || !slices.Equal(public.Pins, []string{base64.StdEncoding.EncodeToString(digest[:])}) ||
			bytes.Contains(body, []byte(device.key)) || bytes.Contains(body, []byte(browser.key)) || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Alt-Svc") != "" || !strings.Contains(res.Header.Get("Content-Security-Policy"), media) {
			t.Fatal("proxy returned unexpected public data or headers")
		}
	}
	roots, err := device.roots(nil)
	if err != nil {
		t.Fatal(err)
	}
	connected := false
	attempt, stop := context.WithCancel(ctx)
	defer stop()
	err = runDevice(attempt, device, nil, roots, func(s string) {
		if s == "online "+site {
			connected = true
			stop()
		}
	}, nil)
	if err != nil || !connected {
		t.Fatalf("paired device did not see configured page: %v", err)
	}
}

func TestProxyUSB(t *testing.T) {
	token := filepath.Join(t.TempDir(), "access.key")
	if err := generateToken(token); err != nil {
		t.Fatal(err)
	}
	for _, media := range []string{"", ":5432", "media.example.net:4443"} {
		c := config{listen: "[::1]:8787", tokenFile: token, origin: "192.0.2.1", proxy: true, media: media}
		if err := c.addresses(); err != nil {
			t.Fatal(err)
		}
		c.setUDPListener()
		g := new(gateway)
		leaf, err := g.configure(c)
		if err != nil || c.udpListen != ":8443" || g.pinned == nil || g.origin != "https://192.0.2.1" || g.temporaryKey != "" {
			t.Fatalf("proxy gateway initialization: %v", err)
		}
		if host, _, err := net.SplitHostPort(g.udpHost); err != nil || leaf.Leaf.VerifyHostname(host) != nil {
			t.Fatal("wrong transport identity")
		}
	}
}
