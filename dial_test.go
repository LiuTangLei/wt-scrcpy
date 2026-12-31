package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

func TestOrderRoutes(t *testing.T) {
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")
	v6 := netip.MustParseAddr("2001:db8::1")
	list := []netip.Addr{a, netip.MustParseAddr("::ffff:192.0.2.2"), v6}
	orderRoutes(list, b)
	if !slices.Equal(list, []netip.Addr{b, v6, a}) {
		t.Fatal(list)
	}
	list = []netip.Addr{a, v6}
	orderRoutes(list, b)
	if !slices.Equal(list, []netip.Addr{a, v6}) {
		t.Fatalf("kept stale address: %v", list)
	}
}

func TestRetryWhileDialing(t *testing.T) {
	sink, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	ctx, stop := context.WithTimeout(t.Context(), 4*time.Second)
	defer stop()
	retry := new(deviceRetry)
	done := make(chan error, 1)
	go func() {
		done <- runDevice(ctx, access{origin: "https://" + sink.LocalAddr().String(), key: newToken()}, nil, nil, func(string) {}, retry)
	}()
	deadline, _ := ctx.Deadline()
	if err := sink.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var first string
	for {
		_, source, err := sink.ReadFrom(make([]byte, 1600))
		if err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = source.String()
			retry.replace(nil)
		} else if source.String() != first {
			break
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRelayOtherFamily(t *testing.T) {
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
	protocols := []string{http3.NextProtoH3}
	live, err := quic.ListenAddr("127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: protocols}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	port := strconv.Itoa(live.Addr().(*net.UDPAddr).Port)
	// The first address silently drops every handshake. The alternate
	// must complete inside one dial, using the original TLS identity.
	silent, err := net.ListenPacket("udp6", "[::1]:"+port)
	if err != nil {
		t.Skip("no matching IPv6 loopback port:", err)
	}
	defer silent.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	addrs := []netip.Addr{netip.IPv6Loopback(), netip.MustParseAddr("127.0.0.1")}
	client := &tls.Config{RootCAs: roots, ServerName: "127.0.0.1", NextProtos: protocols}
	conn, err := dialRelay(ctx, addrs, port, client, &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseWithError(0, "done")
	server, err := live.Accept(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer server.CloseWithError(0, "done")
	if conn.RemoteAddr().String() != live.Addr().String() || len(conn.ConnectionState().TLS.VerifiedChains) == 0 {
		t.Fatal("unverified relay or wrong path")
	}
	if err := silent.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := silent.ReadFrom(make([]byte, 1600)); err != nil {
		t.Fatal("first path was never tried:", err)
	}
}
