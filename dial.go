package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

// A network change or a tap in the Android app can cancel only the
// current handshake and its retry timer. A session uses the parent
// context and keeps running if the default network changes.
type deviceRetry struct {
	mu     sync.Mutex
	cancel context.CancelFunc
}

func (r *deviceRetry) replace(next context.CancelFunc) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		r.cancel()
	}
	r.cancel = next
}

func (r *deviceRetry) attempt(ctx context.Context) context.Context {
	if r == nil {
		return ctx
	}
	attempt, cancel := context.WithCancel(ctx)
	r.replace(cancel)
	return attempt
}

// Prefer the last working address only while the resolver still lists it.
// Give the other family the next turn if this path stalls.
func orderRoutes(addrs []netip.Addr, last netip.Addr) {
	for i, addr := range addrs {
		addrs[i] = addr.Unmap()
	}
	if i := slices.Index(addrs, last); i > 0 {
		addrs[0], addrs[i] = addrs[i], addrs[0]
	}
	for i := 1; i < len(addrs); i++ {
		if addrs[i].Is6() != addrs[0].Is6() {
			addrs[1], addrs[i] = addrs[i], addrs[1]
			break
		}
	}
}

// Race only QUIC handshakes. The TLS server name stays fixed. WebTransport
// receives one verified connection and sends the device key only on that one.
func dialRelay(ctx context.Context, addrs []netip.Addr, port string, tlsConfig *tls.Config, cfg *quic.Config) (*quic.Conn, error) {
	dial := func(ctx context.Context, addr netip.Addr) (*quic.Conn, error) {
		return quic.DialAddr(ctx, net.JoinHostPort(addr.String(), port), tlsConfig, cfg)
	}
	if len(addrs) == 0 {
		return nil, &net.DNSError{Err: "no addresses", Name: tlsConfig.ServerName, IsNotFound: true}
	}
	if len(addrs) == 1 {
		return dial(ctx, addrs[0])
	}
	type attempt struct {
		conn *quic.Conn
		err  error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan attempt)
	start := func(addr netip.Addr) {
		go func() {
			conn, err := dial(ctx, addr)
			select {
			case results <- attempt{conn, err}:
			case <-ctx.Done():
				if conn != nil {
					conn.CloseWithError(quic.ApplicationErrorCode(http3.ErrCodeNoError), "")
				}
			}
		}()
	}
	start(addrs[0])
	// Stagger by 250 ms. A hard failure releases its slot immediately.
	// At most two live dials share the existing handshake deadline.
	second := time.NewTimer(250 * time.Millisecond)
	defer second.Stop()
	next, active := 1, 1
	var failed error
	for active > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-second.C:
		case a := <-results:
			active--
			if a.err == nil {
				return a.conn, nil
			}
			failed = errors.Join(failed, a.err)
		}
		if next < len(addrs) {
			start(addrs[next])
			next++
			active++
		}
	}
	return nil, failed
}
