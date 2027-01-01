package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	wt "github.com/quic-go/webtransport-go"
)

var (
	errDeviceKey = errors.New("relay rejected the device key")
	errRelayCert = errors.New("relay certificate verification failed")
	errEndpoint  = errors.New("invalid relay endpoint or unsupported relay version")
)

// Never direct an operator to a URL supplied by a peer. Only the
// numeric HTTPS port may differ from the configured relay endpoint.
func browserPage(host string, headers http.Header) string {
	ports := headers.Values(webPortHeader)
	if len(ports) != 1 || !validPort(ports[0]) {
		return ""
	}
	return httpsOrigin(host, ports[0])
}

// No device-side listener. QUIC keepalives maintain the NAT binding even
// while idle, and no capture starts until an authenticated operator arrives.
func runDevice(ctx context.Context, device access, start mirrorStarter, roots *x509.CertPool, state func(string), retry *deviceRetry) error {
	origin, key := device.origin, device.key
	if !validOrigin(origin) || !validKey(key) {
		return errEndpoint
	}
	u, _ := url.Parse(origin)
	port := httpsPort(u.Host)
	pageHost := u.Hostname()
	if device.page != "" {
		web, _ := url.Parse(device.page)
		pageHost = web.Hostname()
	}
	var lastAddr netip.Addr
	// The dialer is used serially, once per waiting session.
	var conn *quic.Conn
	d := &wt.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, ServerName: u.Hostname(), RootCAs: roots},
		QUICConfig: &quic.Config{
			EnableDatagrams: true, EnableStreamResetPartialDelivery: true,
			// Leave room inside the relay's 12 s wait for a silent NAT
			// change, one lost keepalive, backoff and a new handshake.
			KeepAlivePeriod: 3 * time.Second, MaxIdleTimeout: 6 * time.Second,
		},
		Config: &wt.Config{MaxIncomingStreams: 1, MaxIncomingUniStreams: 1, MaxIncomingData: 128 << 10},
		DialAddr: func(ctx context.Context, _ string, cfg *tls.Config, q *quic.Config) (*quic.Conn, error) {
			addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
			if err != nil {
				return nil, err
			}
			orderRoutes(addrs, lastAddr)
			conn, err = dialRelay(ctx, addrs, port, cfg, q)
			return conn, err
		},
	}
	headers := http.Header{"Origin": {origin}, "Authorization": {"Bearer " + key}}
	defer d.Close()
	defer retry.replace(nil)
	delay := time.Second
	state("connecting")
	for {
		// A failed QUIC dial can consume five seconds or more. Count it
		// toward the retry interval so a new path has time to join a
		// browser already waiting at the relay.
		next := time.Now().Add(10 * time.Second)
		attempt := retry.attempt(ctx)
		setup, cancel := context.WithTimeout(attempt, 9*time.Second)
		resp, s, err := d.Dial(setup, origin+devicePath, headers.Clone())
		cancel()
		if err == nil {
			delay = time.Second
			lastAddr = conn.RemoteAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
			page := browserPage(pageHost, resp.Header)
			if page == "" || device.page != "" && device.page != page {
				s.CloseWithError(400, "invalid web port")
				return errEndpoint
			}
			state("online " + page)
			used := serveDevice(ctx, s, conn, start, state)
			s.CloseWithError(0, "finished")
			if ctx.Err() != nil {
				// Transport schedules the QUIC close asynchronously. Wait for
				// it before a CLI process exits, or the relay can still assign
				// a browser to the departed idle host until its path times out.
				conn.CloseWithError(quic.ApplicationErrorCode(http3.ErrCodeNoError), "")
				return nil
			}
			if used {
				// Re-arm immediately for a profile change or a new operator.
				continue
			}
			if _, idle := errors.AsType[*quic.IdleTimeoutError](context.Cause(conn.Context())); idle {
				// Silence has already cost several seconds. A fresh path
				// can join a waiting browser while this attempt is valid.
				state("reconnecting")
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
		} else if attempt.Err() != nil {
			// Retry requested during DNS or QUIC setup.
			delay = time.Second
			state("connecting")
			continue
		} else if _, dns := errors.AsType[*net.DNSError](err); dns {
			state("dns")
		} else {
			state("unreachable")
		}
		select {
		case <-attempt.Done():
			if ctx.Err() != nil {
				return nil
			}
			delay = time.Second
			state("connecting")
		case <-time.After(min(delay, max(time.Second, time.Until(next)))):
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
	if h.TouchBytes != moveSize {
		reject(s, stream, 426, "touch protocol")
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
