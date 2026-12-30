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
)

type config struct {
	listen, origin, cert, key, tokenFile, serial, jar string
	connect, deviceKeyFile, caFile, udpListen         string
	exportDevice                                      string
	check, relay                                      bool
}

type mirrorStarter func(context.Context, profile, hello) (*mirror, error)

type gateway struct {
	startMirror                mirrorStarter
	relay                      *relay
	tokenHash                  [32]byte
	temporaryKey               string
	host, origin, pin, udpHost string
	transport                  *wt.Server
	operator                   atomic.Pointer[operator]
	pending                    chan struct{}
}

func main() {
	log.SetFlags(log.Ldate | log.Ltime | log.LUTC)
	var c config
	showVersion := flag.Bool("version", false, "print gateway and scrcpy versions and exit")
	generate := flag.String("generate-token", "", "create a new access key file without overwriting an existing file, then exit")
	flag.BoolVar(&c.check, "check", false, "check local settings, including ADB and the server checksum for USB modes, then exit")
	flag.StringVar(&c.listen, "listen", "127.0.0.1:8787", "TCP listen address, also used for UDP unless overridden")
	flag.StringVar(&c.udpListen, "udp-listen", "", "separate QUIC listen address, with the same port number exposed publicly")
	flag.StringVar(&c.origin, "origin", "", "public HTTPS origin, e.g. https://phone.example.com")
	flag.StringVar(&c.cert, "cert", "", "HTTPS certificate chain in PEM format")
	flag.StringVar(&c.key, "key", "", "HTTPS private key in PEM format")
	flag.StringVar(&c.tokenFile, "token-file", "", "browser key file with 32 to 256 printable ASCII characters and no spaces")
	flag.BoolVar(&c.relay, "relay", false, "accept an outbound device connection instead of using local ADB")
	flag.StringVar(&c.connect, "connect", "", "connect a USB host to the relay's HTTPS WebTransport origin, including its public UDP port")
	flag.StringVar(&c.deviceKeyFile, "device-key-file", "", "separate device key shared by the relay and the Android host")
	flag.StringVar(&c.exportDevice, "export-device", "", "write the relay endpoint and device key to a new private Android setup file, then exit")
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
		if err := generateToken(*generate); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Access key saved. Keep this file private.")
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, c); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, c config) error {
	if err := c.validateMode(); err != nil {
		return err
	}
	if c.connect != "" {
		key, err := readKey(c.deviceKeyFile)
		if err != nil {
			return err
		}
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
		start, err := c.localDevice(ctx)
		if err != nil {
			return err
		}
		if c.check {
			fmt.Printf("wt-scrcpy v%s: relay settings, device key format, ADB device and scrcpy %s checksum OK (offline check)\n", appVersion, scrcpyVersion)
			return nil
		}
		return runDevice(ctx, c.connect, key, start, roots, func(state string) { log.Print("device: ", state) })
	}
	g := &gateway{pending: make(chan struct{}, 12)}
	cert, err := g.configure(c)
	if err != nil {
		return err
	}
	if c.relay {
		key, err := readKey(c.deviceKeyFile)
		if err != nil {
			return err
		}
		g.relay = newRelay(key)
		if g.relay.keyHash == g.tokenHash {
			return errors.New("device and browser keys must be different")
		}
		if c.exportDevice != "" {
			if err := createPrivateFile(c.exportDevice, "https://"+g.udpHost+"\n"+key); err != nil {
				return err
			}
			fmt.Println("Device setup saved. Transfer it privately to Android and delete the transfer copy.")
			return nil
		}
		if c.check {
			fmt.Printf("wt-scrcpy v%s: relay origin, certificate and distinct keys OK\n", appVersion)
			return nil
		}
	} else {
		g.startMirror, err = c.localDevice(ctx)
		if err != nil {
			return err
		}
		if c.check {
			fmt.Printf("wt-scrcpy v%s: configuration, authorized ADB device and scrcpy %s checksum OK\n", appVersion, scrcpyVersion)
			return nil
		}
	}
	tcp, err := net.Listen("tcp", c.listen)
	if err != nil {
		return err
	}
	defer tcp.Close()
	if c.udpListen == "" {
		c.udpListen = c.listen
	}
	udp, err := net.ListenPacket("udp", c.udpListen)
	if err != nil {
		return err
	}
	defer udp.Close()
	if g.temporaryKey != "" {
		fmt.Println("Access key", g.temporaryKey)
		g.temporaryKey = ""
	}
	return g.serve(ctx, cert, tcp, udp)
}

func (c config) validateMode() error {
	if c.exportDevice != "" && !c.relay {
		return errors.New("-export-device requires -relay")
	}
	if c.udpListen != "" && c.origin == "" {
		return errors.New("-udp-listen requires an HTTPS -origin")
	}
	if c.caFile != "" && c.connect == "" {
		return errors.New("-ca-file requires -connect")
	}
	switch {
	case c.connect != "":
		if c.relay || c.origin != "" || c.cert != "" || c.key != "" || c.tokenFile != "" || c.listen != "127.0.0.1:8787" || c.deviceKeyFile == "" || !validOrigin(c.connect) {
			return errors.New("use -connect https://relay.example.com and -device-key-file without listener or browser settings")
		}
	case c.relay:
		if c.deviceKeyFile == "" || c.origin == "" || c.serial != "" || c.jar != "" {
			return errors.New("use -relay with HTTPS settings and -device-key-file, without -serial or -server")
		}
	case c.deviceKeyFile != "":
		return errors.New("-device-key-file requires -relay or -connect")
	}
	return nil
}

func (c config) localDevice(ctx context.Context) (mirrorStarter, error) {
	serial, err := selectDevice(ctx, c.serial)
	if err != nil {
		return nil, err
	}
	jar, err := loadServer(c.jar)
	if err != nil {
		return nil, fmt.Errorf("scrcpy server: %w", err)
	}
	return phone{serial, jar}.start, nil
}

func (g *gateway) serve(ctx context.Context, cert tls.Certificate, tcp net.Listener, udp net.PacketConn) error {
	var err error
	altPort := "443"
	if _, p, err := net.SplitHostPort(g.host); err == nil {
		altPort = p
	}
	mux := http.NewServeMux()
	if err := registerAssets(mux, g.udpHost); err != nil {
		return err
	}
	mux.HandleFunc("GET /config", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"pin": g.pin, "endpoint": "https://" + g.udpHost + "/control", "version": appVersion, "scrcpy": scrcpyVersion, "relay": g.relay != nil})
	})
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
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384, TLSConfig: tlsConf.Clone()}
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
		if !validOrigin(c.origin) || c.tokenFile == "" {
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
			g.udpHost = net.JoinHostPort(u.Hostname(), publicPort)
			if publicPort == "443" {
				g.udpHost = strings.TrimSuffix(g.udpHost, ":443")
			}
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
	if c.udpListen == "" {
		g.udpHost = g.host
	}
	return cert, nil
}

func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		origin == "https://"+u.Host && !strings.HasSuffix(u.Host, ":") && u.Host == strings.ToLower(u.Host) &&
		u.Port() != "443" && (u.Port() == "" || validPort(u.Port()))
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
