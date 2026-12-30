package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/quic-go/quic-go"
	wt "github.com/quic-go/webtransport-go"
)

var (
	errDeviceKey = errors.New("relay rejected the device key")
	errRelayCert = errors.New("relay certificate verification failed")
	errEndpoint  = errors.New("invalid relay endpoint or unsupported relay version")
)

// No device-side listener. QUIC keepalives maintain the NAT binding even
// while idle, and no capture starts until an authenticated operator arrives.
func runDevice(ctx context.Context, origin, key string, start mirrorStarter, roots *x509.CertPool, state func(string)) error {
	if !validOrigin(origin) || !validKey(key) {
		return errEndpoint
	}
	u, _ := url.Parse(origin)
	port := u.Port()
	if port == "" {
		port = "443"
	}
	addr := net.JoinHostPort(u.Hostname(), port)
	// The dialer is used serially, once per waiting session.
	var conn *quic.Conn
	d := &wt.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, ServerName: u.Hostname(), RootCAs: roots},
		QUICConfig: &quic.Config{
			EnableDatagrams: true, EnableStreamResetPartialDelivery: true,
			KeepAlivePeriod: 5 * time.Second, MaxIdleTimeout: 15 * time.Second,
		},
		Config: &wt.Config{MaxIncomingStreams: 1, MaxIncomingUniStreams: 1, MaxIncomingData: 128 << 10},
		DialAddr: func(ctx context.Context, _ string, cfg *tls.Config, q *quic.Config) (*quic.Conn, error) {
			var err error
			conn, err = quic.DialAddr(ctx, addr, cfg, q)
			return conn, err
		},
	}
	headers := http.Header{"Origin": {origin}, "Authorization": {"Bearer " + key}}
	defer d.Close()
	delay := time.Second
	state("connecting")
	for {
		setup, cancel := context.WithTimeout(ctx, 9*time.Second)
		resp, s, err := d.Dial(setup, origin+devicePath, headers.Clone())
		cancel()
		if err == nil {
			state("online")
			used := serveDevice(ctx, s, conn, start, state)
			s.CloseWithError(0, "finished")
			if used && ctx.Err() == nil {
				// Re-arm immediately for a profile change or a new operator.
				delay = time.Second
				continue
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		var verification *tls.CertificateVerificationError
		if errors.As(err, &verification) {
			return errRelayCert
		}
		if resp != nil {
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				return errDeviceKey
			case http.StatusForbidden, http.StatusNotFound, http.StatusBadRequest, http.StatusMisdirectedRequest:
				return errEndpoint
			case http.StatusConflict:
				state("occupied")
			default:
				state("reconnecting")
			}
		} else {
			state("reconnecting")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
			delay = min(delay*2, 10*time.Second)
		}
	}
}

func serveDevice(parent context.Context, s *wt.Session, conn *quic.Conn, start mirrorStarter, state func(string)) bool {
	ctx, cancel := context.WithCancel(withMediaPath(s.Context(), conn))
	defer cancel()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	stream, err := s.AcceptStream(ctx)
	if err != nil {
		return false
	}
	stream.SetReadDeadline(time.Now().Add(6 * time.Second))
	scanner := messages(stream)
	var h hello
	if !scanner.Scan() || json.Unmarshal(scanner.Bytes(), &h) != nil || h.Token != "" || h.Session != "" || !h.validVideo() {
		s.CloseWithError(400, "invalid request")
		return false
	}
	q, ok := profiles[h.Quality]
	if !ok {
		s.CloseWithError(400, "invalid quality")
		return false
	}
	stream.SetReadDeadline(time.Time{})
	state("active")
	graceful := runMirror(ctx, start, s, stream, scanner, q, h)
	if parent.Err() != nil && s.Context().Err() == nil {
		// A deliberate local stop ends authorization for this browser.
		// Send it after releasing contacts and before closing QUIC.
		reject(s, stream, 410, "device stopped")
	} else if graceful {
		// Deliver the FIN before closing the dedicated QUIC connection.
		stream.Close()
		select {
		case <-s.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}
	return true
}
