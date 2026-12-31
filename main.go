package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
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
)

type config struct {
	listen, origin, cert, key, tokenFile, serial, jar    string
	connect, relayDir, initDir, caFile, udpListen, media string
	check, open, proxy                                   bool
}

type mirrorStarter func(context.Context, profile, hello) (*mirror, error)

type gateway struct {
	startMirror           mirrorStarter
	desktop               *approval
	relay                 *relay
	tokenHash             [32]byte
	temporaryKey          string
	host, origin, udpHost string
	transport             *wt.Server
	pinned                *pinnedTransport
	operator              atomic.Pointer[operator]
	pending               chan struct{}
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	var c config
	showVersion := flag.Bool("version", false, "print gateway and scrcpy versions and exit")
	generate := flag.String("generate-token", "", "create a new access key file without overwriting an existing file, then exit")
	flag.BoolVar(&c.open, "open", false, "guided USB startup, with a relay choice if device.wt-device is next to the executable")
	flag.BoolVar(&c.check, "check", false, "check local settings, including ADB and the server checksum for USB modes, then exit")
	flag.StringVar(&c.listen, "listen", "", "web listener (default 127.0.0.1:8787, private HTTP behind a proxy)")
	flag.StringVar(&c.udpListen, "udp-listen", "", "local UDP socket, independent of the public -media address")
	flag.StringVar(&c.origin, "origin", "", "public HTTPS site, e.g. phone.example.com, 192.0.2.10:9443 or [2001:db8::1]")
	flag.StringVar(&c.cert, "cert", "", "HTTPS certificate chain in PEM format")
	flag.StringVar(&c.key, "key", "", "HTTPS private key in PEM format")
	flag.StringVar(&c.tokenFile, "token-file", "", "browser key file with 32 to 256 printable ASCII characters and no spaces")
	flag.StringVar(&c.initDir, "init-relay", "", "create a new private relay directory for -origin, then exit")
	flag.StringVar(&c.media, "media", "", "public WebTransport address or :port for -init-relay or -origin (default :8443 with -proxy, otherwise same as site)")
	flag.StringVar(&c.relayDir, "relay", "", "serve a private relay directory created with -init-relay")
	flag.BoolVar(&c.proxy, "proxy", false, "use your own HTTPS proxy with -init-relay or a USB gateway -origin (serve private HTTP, pin WebTransport)")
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
		var ca []byte
		if c.caFile != "" {
			ca, err = os.ReadFile(c.caFile)
			if err != nil {
				return err
			}
		}
		roots, err := device.roots(ca)
		if err != nil {
			return err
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
		return runDevice(ctx, device, start, roots, state, nil)
	}
	g := &gateway{pending: make(chan struct{}, 12)}
	autoPort := c.open && c.listen == ""
	if c.listen == "" {
		c.listen = "127.0.0.1:8787"
	}
	if c.relayDir != "" {
		if err := g.loadRelay(&c); err != nil {
			return err
		}
	} else if c.origin != "" {
		if err := c.addresses(); err != nil {
			return err
		}
	}
	if c.origin != "" {
		c.setUDPListener()
	}
	cert, err := g.configure(c)
	if err != nil {
		return err
	}
	if g.relay != nil {
		if c.check {
			fmt.Printf("wt-scrcpy v%s: relay settings and keys OK (offline check)\n", appVersion)
			g.logListeners(c)
			return nil
		}
	} else {
		g.startMirror, err = c.localDevice(ctx, term)
		if err != nil {
			return err
		}
		if c.check {
			fmt.Printf("wt-scrcpy v%s: configuration, authorized ADB device and scrcpy %s checksum OK\n", appVersion, scrcpyVersion)
			if c.origin != "" {
				g.logListeners(c)
			}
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
	if c.origin != "" {
		g.logListeners(c)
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
	if (c.proxy || c.media != "" || c.udpListen != "" && c.relayDir == "") && c.origin == "" {
		return errors.New("use -proxy and -media when creating the relay or configuring a USB gateway with -origin")
	}
	if (c.cert == "") != (c.key == "") || c.proxy && c.cert != "" {
		return errors.New("choose a website reverse proxy or provide both -cert and -key")
	}
	if c.open && (c.check || c.connect != "" || c.relayDir != "" || c.initDir != "" || c.origin != "" || c.tokenFile != "" || c.cert != "") {
		return errors.New("-open is for an interactive local USB gateway with a temporary key")
	}
	switch {
	case c.initDir != "":
		if c.origin == "" || c.relayDir != "" || c.connect != "" || c.serial != "" || c.jar != "" || c.listen != "" || c.udpListen != "" || c.cert != "" || c.tokenFile != "" || c.check {
			return errors.New("use -init-relay DIR -origin HOST with optional -proxy and -media")
		}
	case c.connect != "":
		if c.relayDir != "" || c.origin != "" || c.cert != "" || c.tokenFile != "" || c.listen != "" || c.udpListen != "" {
			return errors.New("use -connect device.wt-device without listener or browser settings")
		}
	case c.relayDir != "":
		if c.origin != "" || c.tokenFile != "" || c.serial != "" || c.jar != "" {
			return errors.New("-relay reads public addresses and access keys from its directory")
		}
	}
	return nil
}

func (c *config) setUDPListener() {
	if c.udpListen != "" {
		return
	}
	if c.proxy {
		c.udpListen = ":8443"
	} else if c.media != c.origin {
		ip, _, _ := net.SplitHostPort(c.listen)
		media, _ := url.Parse(c.media)
		c.udpListen = net.JoinHostPort(ip, httpsPort(media.Host))
	} else {
		c.udpListen = c.listen
	}
}

func (g *gateway) logListeners(c config) {
	scheme := "HTTPS"
	if c.proxy {
		scheme = "private HTTP"
	}
	log.Printf("web %s -> %s %s · WebTransport %s -> UDP %s", g.origin, scheme, c.listen, g.udpHost, c.udpListen)
}

// g.host is the public HTTP authority. Behind a reverse proxy neither
// the UDP port nor the local TCP listener identifies the web page.
func httpsPort(host string) string {
	if _, port, err := net.SplitHostPort(host); err == nil {
		return port
	}
	return "443"
}

func (g *gateway) serve(ctx context.Context, cert tls.Certificate, tcp net.Listener, udp net.PacketConn) error {
	var err error
	altPort := httpsPort(g.host)
	mux := http.NewServeMux()
	if err := g.registerAssets(mux); err != nil {
		return err
	}
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, r *http.Request) {
		pins, err := g.pinned.hashes(time.Now())
		if err != nil {
			http.Error(w, "Transport identity unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"pins": pins, "endpoint": "https://" + g.udpHost + "/control", "version": appVersion, "scrcpy": scrcpyVersion, "relay": g.relay != nil})
	})
	if g.desktop != nil {
		mux.HandleFunc("POST /approve", g.approve)
	}
	mux.HandleFunc("/control", g.connect)
	if g.relay != nil {
		mux.HandleFunc(devicePath, g.acceptDevice)
	}
	sources := "'self'"
	// CSP host-source cannot express a bracketed IPv6 address. Limit
	// this case to the HTTPS port and path. The page also binds the
	// exact authority and trust mode before either thread can dial.
	if g.origin != "https://"+g.udpHost {
		host := g.udpHost
		if strings.HasPrefix(host, "[") {
			host = "*:" + httpsPort(host)
		}
		sources += " https://" + host + "/control"
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := g.host
		if r.ProtoMajor == 3 {
			if r.URL.Path == "/control" || r.URL.Path == devicePath {
				host = g.udpHost
			} else if g.pinned != nil || g.host != g.udpHost {
				http.Error(w, "WebTransport only", http.StatusMisdirectedRequest)
				return
			}
		}
		if !strings.EqualFold(r.Host, host) {
			http.Error(w, "Unexpected Host. Preserve the public host and port at the reverse proxy.\n请核对网站地址，并在反代保留原 Host 和端口。", http.StatusMisdirectedRequest)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; manifest-src 'self'; connect-src "+sources+"; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if g.pinned == nil && g.host == g.udpHost {
			h.Set("Alt-Svc", `h3=":`+altPort+`"; ma=86400`)
		}
		mux.ServeHTTP(w, r)
	})
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS13}
	if g.pinned != nil {
		tlsConf.GetCertificate = g.pinned.certificate
	} else {
		tlsConf.Certificates = []tls.Certificate{cert}
	}
	const headerTimeout = 5 * time.Second
	tcpTLS := tlsConf.Clone()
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
		if g.pinned != nil {
			errs <- httpServer.Serve(tcp)
		} else {
			errs <- httpServer.ServeTLS(tcp, "", "")
		}
	}()
	log.Printf("wt-scrcpy v%s · scrcpy %s · %s", appVersion, scrcpyVersion, g.origin)
	select {
	case <-ctx.Done():
	case err = <-errs:
	}
	httpServer.Close()
	g.transport.Close()
	return err
}

// A plain HTTP listener is restricted to desktop loopback unless the
// operator has explicitly chosen an external HTTPS proxy. QUIC always
// terminates here, independently of how the page is served.
func (g *gateway) configure(c config) (tls.Certificate, error) {
	var cert tls.Certificate
	ip, port, err := net.SplitHostPort(c.listen)
	if err != nil || !validPort(port) {
		return cert, errors.New("specify a fixed web listen port")
	}
	if c.udpListen != "" {
		if _, port, err := net.SplitHostPort(c.udpListen); err != nil || !validPort(port) {
			return cert, errors.New("specify a fixed local UDP port")
		}
	}
	if c.origin == "" {
		if ip != "127.0.0.1" || c.cert != "" || c.key != "" || c.proxy || c.media != "" || c.udpListen != "" {
			return cert, errors.New("for remote access set -origin and -token-file with -proxy or -cert and -key")
		}
		g.host, g.udpHost = c.listen, c.listen
		g.origin = "http://" + g.host
		g.pinned = &pinnedTransport{host: ip}
	} else {
		if !validOrigin(c.origin) || !validOrigin(c.media) || (g.relay == nil && c.tokenFile == "") {
			return cert, errors.New("specify the HTTPS website and -token-file")
		}
		web, _ := url.Parse(c.origin)
		media, _ := url.Parse(c.media)
		g.host, g.udpHost, g.origin = web.Host, media.Host, c.origin
		if c.proxy {
			if g.pinned == nil {
				if g.relay != nil {
					return cert, errors.New("use a relay directory created with -proxy")
				}
				g.pinned = &pinnedTransport{}
			}
			g.pinned.host = media.Hostname()
		} else {
			if c.cert == "" || c.key == "" {
				return cert, errors.New("supply your own -cert and -key or configure -proxy when setting up the server")
			}
			cert, err = tls.LoadX509KeyPair(c.cert, c.key)
			if err != nil {
				return cert, err
			}
			if err = cert.Leaf.VerifyHostname(web.Hostname()); err != nil {
				return cert, err
			}
			now := time.Now()
			if now.Before(cert.Leaf.NotBefore) || !now.Before(cert.Leaf.NotAfter) {
				return cert, errors.New("HTTPS certificate is expired or not yet valid")
			}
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
	if g.pinned != nil {
		leaf, err := g.pinned.certificate(nil)
		if err != nil {
			return cert, err
		}
		cert = *leaf
	}
	return cert, nil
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
