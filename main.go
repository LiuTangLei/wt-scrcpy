package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
	wt "github.com/quic-go/webtransport-go"
	"golang.org/x/crypto/acme/autocert"
)

type config struct {
	listen, origin, cert, key, tokenFile, serial, jar      string
	connect, relayDir, initDir, caFile, udpListen, udpPort string
	check, open, autoCert                                  bool
}

type mirrorStarter func(context.Context, profile, hello) (*mirror, error)

type gateway struct {
	startMirror                mirrorStarter
	desktop                    *approval
	relay                      *relay
	tokenHash                  [32]byte
	temporaryKey               string
	host, origin, pin, udpHost string
	transport                  *wt.Server
	manager                    *autocert.Manager
	operator                   atomic.Pointer[operator]
	pending                    chan struct{}
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	var c config
	showVersion := flag.Bool("version", false, "print gateway and scrcpy versions and exit")
	generate := flag.String("generate-token", "", "create a new access key file without overwriting an existing file, then exit")
	flag.BoolVar(&c.open, "open", false, "guided USB startup, with a relay choice if device.wt-device is next to the executable")
	flag.BoolVar(&c.check, "check", false, "check local settings, including ADB and the server checksum for USB modes, then exit")
	flag.StringVar(&c.listen, "listen", "", "TCP listen address (default 127.0.0.1:8787, 0.0.0.0:443 with -letsencrypt)")
	flag.StringVar(&c.udpListen, "udp-listen", "", "separate QUIC listen address, with the same port number exposed publicly")
	flag.StringVar(&c.origin, "origin", "", "public HTTPS origin, e.g. https://phone.example.com")
	flag.StringVar(&c.cert, "cert", "", "HTTPS certificate chain in PEM format")
	flag.StringVar(&c.key, "key", "", "HTTPS private key in PEM format")
	flag.StringVar(&c.tokenFile, "token-file", "", "browser key file with 32 to 256 printable ASCII characters and no spaces")
	flag.StringVar(&c.initDir, "init-relay", "", "create a new private relay directory for -origin, then exit")
	flag.StringVar(&c.udpPort, "udp-port", "", "public media port for -init-relay (8443 behind Nginx, otherwise the origin port)")
	flag.StringVar(&c.relayDir, "relay", "", "serve a private relay directory created with -init-relay")
	flag.BoolVar(&c.autoCert, "letsencrypt", false, "accept the Let's Encrypt subscriber agreement and obtain/renew the relay certificate using TCP 443")
	flag.StringVar(&c.connect, "connect", "", "connect this USB host using a private .wt-device file")
	flag.StringVar(&c.caFile, "ca-file", "", "use only this PEM CA bundle to validate a private relay with -connect")
	flag.StringVar(&c.serial, "serial", "", "ADB serial (required when multiple devices are connected)")
	flag.StringVar(&c.jar, "server", "", "path to the verified "+serverName+" (default: next to the executable)")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected positional arguments, see -help")
	}
	if *showVersion {
		fmt.Printf("wt-scrcpy v%s (scrcpy %s)\n", appVersion, scrcpyVersion)
		return
	}
	if *generate != "" {
		if flag.NFlag() != 1 {
			log.Fatal("use -generate-token on its own")
		}
		if err := generateToken(*generate); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Access key saved. Keep this file private.")
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, c); err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal(err)
	}
}

func run(ctx context.Context, c config) error {
	if err := c.validateMode(); err != nil {
		return err
	}
	if c.initDir != "" {
		return c.initRelay()
	}
	var device access
	var term console
	var err error
	if c.open {
		term = startConsole()
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		device, err = term.relayChoice(ctx, exe)
	} else if c.connect != "" {
		device, err = readAccess(c.connect, false)
	}
	if err != nil {
		return err
	}
	if device.origin != "" {
		var roots *x509.CertPool
		if c.caFile != "" {
			b, err := os.ReadFile(c.caFile)
			if err != nil {
				return err
			}
			roots = x509.NewCertPool()
			if !roots.AppendCertsFromPEM(b) {
				return errors.New("could not load the relay CA bundle")
			}
		}
		start, err := c.localDevice(ctx, term)
		if err != nil {
			return err
		}
		if c.check {
			fmt.Printf("wt-scrcpy v%s: relay %s, device key format, ADB device and scrcpy %s checksum OK (offline check)\n", appVersion, device.origin, scrcpyVersion)
			return nil
		}
		state := func(state string) { log.Print("device: ", state) }
		if c.open {
			var previous string
			state = func(next string) {
				if next != previous {
					term.showRelay(next)
					previous = next
				}
			}
			fmt.Fprintln(term.out, "Ctrl+C to stop sharing / 按 Ctrl+C 停止共享")
		}
		return runDevice(ctx, device.origin, device.key, start, roots, state, nil)
	}
	g := &gateway{pending: make(chan struct{}, 12)}
	autoPort := c.open && c.listen == ""
	if c.listen == "" {
		c.listen = "127.0.0.1:8787"
		if c.autoCert {
			c.listen = "0.0.0.0:443"
		}
	}
	if c.relayDir != "" {
		if err := g.loadRelay(&c); err != nil {
			return err
		}
	}
	cert, err := g.configure(c)
	if err != nil {
		return err
	}
	if g.relay != nil {
		if c.check {
			if g.manager != nil {
				fmt.Printf("wt-scrcpy v%s: %s and distinct keys OK. Offline check only. No certificate requested.\n", appVersion, g.origin)
			} else {
				fmt.Printf("wt-scrcpy v%s: relay origin, certificate and distinct keys OK\n", appVersion)
			}
			return nil
		}
	} else {
		g.startMirror, err = c.localDevice(ctx, term)
		if err != nil {
			return err
		}
		if c.check {
			fmt.Printf("wt-scrcpy v%s: configuration, authorized ADB device and scrcpy %s checksum OK\n", appVersion, scrcpyVersion)
			return nil
		}
	}
	tcp, udp, err := g.listen(c.listen, c.udpListen, autoPort)
	if err != nil {
		return err
	}
	defer tcp.Close()
	defer udp.Close()
	if c.open {
		g.desktop = term.approvals()
		fmt.Fprintln(term.out, "Click Connect in the browser, then return here to confirm. Ctrl+C to stop.")
		fmt.Fprintln(term.out, "在浏览器点连接，回到本窗口核对数字。按 Ctrl+C 停止共享。")
		fmt.Fprintln(term.out, g.origin)
		go openBrowser(g.origin)
	} else if g.temporaryKey != "" {
		fmt.Println("Access key", g.temporaryKey)
		g.temporaryKey = ""
	}
	return g.serve(ctx, cert, tcp, udp)
}

// The desktop shortcut normally reuses the previous origin and its UI
// preferences. If either socket is busy, ask the OS for another loopback
// port. A configured listener must always use its requested address.
func (g *gateway) listen(address, media string, autoPort bool) (net.Listener, net.PacketConn, error) {
	tcp, udp, err := listenPair(address, media)
	if err != nil && autoPort {
		tcp, udp, err = listenPair("127.0.0.1:0", "")
		if err == nil {
			g.host = tcp.Addr().String()
			g.origin, g.udpHost = "http://"+g.host, g.host
		}
	}
	return tcp, udp, err
}

func listenPair(address, media string) (net.Listener, net.PacketConn, error) {
	tcp, err := net.Listen("tcp", address)
	if err != nil {
		return nil, nil, err
	}
	if media == "" {
		media = address
		if strings.HasSuffix(address, ":0") {
			media = tcp.Addr().String()
		}
	}
	udp, err := net.ListenPacket("udp", media)
	if err != nil {
		tcp.Close()
		return nil, nil, err
	}
	return tcp, udp, nil
}

func (c config) validateMode() error {
	if c.caFile != "" && c.connect == "" {
		return errors.New("-ca-file requires -connect")
	}
	if c.autoCert && (c.relayDir == "" || c.cert != "" || c.key != "") {
		return errors.New("use -letsencrypt with -relay, without manual certificate flags")
	}
	if c.udpPort != "" && c.initDir == "" {
		return errors.New("-udp-port requires -init-relay")
	}
	if c.open && (c.check || c.connect != "" || c.relayDir != "" || c.initDir != "" || c.origin != "" || c.tokenFile != "") {
		return errors.New("-open is for an interactive local USB gateway with a temporary key")
	}
	switch {
	case c.initDir != "":
		if c.origin == "" || c.relayDir != "" || c.connect != "" || c.serial != "" || c.jar != "" || c.listen != "" || c.udpListen != "" || c.cert != "" || c.key != "" || c.tokenFile != "" || c.check {
			return errors.New("use -init-relay with only -origin and an optional -udp-port")
		}
	case c.connect != "":
		if c.relayDir != "" || c.origin != "" || c.cert != "" || c.key != "" || c.tokenFile != "" || c.listen != "" || c.udpListen != "" {
			return errors.New("use -connect device.wt-device without listener or browser settings")
		}
	case c.relayDir != "":
		if c.origin != "" || c.tokenFile != "" || c.serial != "" || c.jar != "" || (c.cert == "") != (c.key == "") {
			return errors.New("-relay reads both access files from its directory. Use a matching -cert and -key or the default certificate files")
		}
	case c.udpListen != "" && c.origin == "":
		return errors.New("-udp-listen requires an HTTPS -origin")
	}
	return nil
}

// g.host is the public HTTP authority. Behind a reverse proxy neither
// the UDP port nor the local TCP listener identifies the web page.
func (g *gateway) webPort() string {
	if _, port, err := net.SplitHostPort(g.host); err == nil {
		return port
	}
	return "443"
}

func (g *gateway) serve(ctx context.Context, cert tls.Certificate, tcp net.Listener, udp net.PacketConn) error {
	var err error
	altPort := g.webPort()
	mux := http.NewServeMux()
	if err := registerAssets(mux, g.udpHost, g.desktop != nil); err != nil {
		return err
	}
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"pin": g.pin, "endpoint": "https://" + g.udpHost + "/control", "version": appVersion, "scrcpy": scrcpyVersion, "relay": g.relay != nil})
	})
	if g.desktop != nil {
		mux.HandleFunc("POST /approve", g.approve)
	}
	mux.HandleFunc("/control", g.connect)
	if g.relay != nil {
		mux.HandleFunc(devicePath, g.acceptDevice)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := g.host
		if r.ProtoMajor == 3 && (r.URL.Path == "/control" || r.URL.Path == devicePath) {
			host = g.udpHost
		}
		if !strings.EqualFold(r.Host, host) {
			http.Error(w, "Unexpected host", http.StatusMisdirectedRequest)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; manifest-src 'self'; connect-src 'self' https://"+g.udpHost+"; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if g.pin == "" && g.host == g.udpHost {
			h.Set("Alt-Svc", `h3=":`+altPort+`"; ma=86400`)
		}
		mux.ServeHTTP(w, r)
	})
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}
	if g.manager != nil {
		tlsConf = g.manager.TLSConfig()
		tlsConf.MinVersion = tls.VersionTLS13
	}
	const headerTimeout = 5 * time.Second
	tcpTLS := tlsConf.Clone()
	if g.manager != nil {
		tcpTLS.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, err := g.manager.GetCertificate(hello)
			if err == nil {
				// net/http starts the TCP handshake deadline before ACME.
				// Leave the client its normal time budget after issuance.
				err = hello.Conn.SetDeadline(time.Now().Add(headerTimeout))
			}
			return cert, err
		}
	}
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: headerTimeout, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384, TLSConfig: tcpTLS}
	tlsConf.NextProtos = []string{http3.NextProtoH3}
	g.transport = &wt.Server{
		// WebKit waits for explicit session credit before opening the control stream.
		Config: &wt.Config{MaxIncomingStreams: 4, MaxIncomingUniStreams: 4, MaxIncomingData: 1 << 20},
		H3: &http3.Server{ConnContext: withMediaPath, Handler: handler, TLSConfig: tlsConf, MaxHeaderBytes: 16384,
			QUICConfig: &quic.Config{MaxIdleTimeout: 15 * time.Second, MaxIncomingStreams: 12, MaxIncomingUniStreams: 6}},
		CheckOrigin: g.validOriginHeader,
	}
	errs := make(chan error, 2)
	go func() { errs <- g.transport.Serve(udp) }()
	go func() {
		if g.pin != "" {
			errs <- httpServer.Serve(tcp)
		} else {
			errs <- httpServer.ServeTLS(tcp, "", "")
		}
	}()
	log.Printf("wt-scrcpy v%s · scrcpy %s · %s", appVersion, scrcpyVersion, g.origin)
	if g.manager != nil {
		// Start issuance as soon as the validation listener is available.
		// A device may be the first visitor and QUIC has a short handshake.
		go func() {
			_, err := g.manager.GetCertificate(&tls.ClientHelloInfo{
				ServerName:   g.host,
				CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
			})
			if err != nil {
				log.Printf("certificate not ready, check DNS and public TCP 443: %v", err)
			} else {
				log.Printf("certificate ready for %s", g.host)
			}
		}()
	}
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	httpServer.Close()
	g.transport.Close()
	return err
}

// Only a numeric loopback address can use an HTTP page and an ephemeral
// WebTransport certificate. The browser pins this leaf without a new root CA.
func (g *gateway) configure(c config) (tls.Certificate, error) {
	var cert tls.Certificate
	ip, port, err := net.SplitHostPort(c.listen)
	if err != nil || !validPort(port) {
		return cert, errors.New("specify a fixed listen port")
	}
	if c.origin == "" {
		if ip != "127.0.0.1" || c.cert != "" || c.key != "" {
			return cert, errors.New("use -origin, -cert, -key and -token-file for HTTPS access")
		}
		g.host = c.listen
		g.origin = "http://" + g.host
		cert, err = localCertificate()
		if err != nil {
			return cert, err
		}
		hash := sha256.Sum256(cert.Certificate[0])
		g.pin = base64.StdEncoding.EncodeToString(hash[:])
	} else {
		if !validOrigin(c.origin) || (g.relay == nil && c.tokenFile == "") {
			return cert, errors.New("use an exact HTTPS origin (omit trailing slash and default port) and -token-file")
		}
		u, _ := url.Parse(c.origin)
		g.host = u.Host
		g.origin = c.origin
		if c.udpListen != "" {
			_, publicPort, err := net.SplitHostPort(c.udpListen)
			if err != nil || !validPort(publicPort) {
				return cert, errors.New("specify a fixed public UDP port")
			}
			g.udpHost = strings.TrimPrefix(httpsOrigin(u.Hostname(), publicPort), "https://")
		}
		if g.manager != nil {
			g.udpHost = g.host
			return cert, nil
		}
		cert, err = tls.LoadX509KeyPair(c.cert, c.key)
		if err != nil {
			return cert, err
		}
		if err = cert.Leaf.VerifyHostname(u.Hostname()); err != nil {
			return cert, err
		}
		now := time.Now()
		if now.Before(cert.Leaf.NotBefore) || now.After(cert.Leaf.NotAfter) {
			return cert, errors.New("HTTPS certificate is expired or not yet valid")
		}
	}
	if g.relay == nil && !c.open {
		var token string
		if c.tokenFile == "" {
			token = newToken()
			g.temporaryKey = token
		} else {
			token, err = readKey(c.tokenFile)
			if err != nil {
				return cert, err
			}
		}
		g.tokenHash = sha256.Sum256([]byte(token))
	}
	if c.udpListen == "" {
		g.udpHost = g.host
	}
	return cert, nil
}

func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "https" && (validDNS(u.Hostname()) || net.ParseIP(u.Hostname()) != nil) && u.User == nil &&
		origin == httpsOrigin(u.Hostname(), u.Port()) && (u.Port() == "" || validPort(u.Port()))
}

func validKey(key string) bool {
	return len(key) >= 32 && len(key) <= 256 && strings.IndexFunc(key, func(c rune) bool { return c < '!' || c > '~' }) == -1
}

func readKey(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(b))
	if !validKey(key) {
		return "", errors.New("expected 32 to 256 printable ASCII characters without spaces in key file")
	}
	return key, nil
}

func validPort(s string) bool {
	p, err := strconv.ParseUint(s, 10, 16)
	return err == nil && p > 0 && strconv.Itoa(int(p)) == s
}

func newToken() string {
	var key [24]byte
	rand.Read(key[:])
	return base64.RawURLEncoding.EncodeToString(key[:])
}

func generateToken(path string) error {
	return createPrivateFile(path, newToken())
}

func createPrivateFile(path, content string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, content)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

func localCertificate() (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(13 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}
