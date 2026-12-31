package main

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	browserSetup  = "browser.wt-browser"
	deviceSetup   = "device.wt-device"
	browserHeader = "wt-scrcpy browser"
	proxyHeader   = "wt-scrcpy proxy"
)

type access struct {
	origin, key, page string
	issuer            *x509.Certificate
}

func validDNS(name string) bool {
	if len(name) > 253 || name == "" {
		return false
	}
	// Browsers interpret hosts ending in a number as IPv4, including
	// non-canonical spellings like 127.1. Require a canonical address.
	last := name[strings.LastIndexByte(name, '.')+1:]
	if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func httpsOrigin(host, port string) string {
	if port == "" || port == "443" {
		return "https://" + strings.TrimSuffix(net.JoinHostPort(host, ""), ":")
	}
	return "https://" + net.JoinHostPort(host, port)
}

// Normalize human input at the CLI only. Files, Host and Origin always
// use the exact spelling a browser sends, including brackets for IPv6.
func normalizeAddress(input string) (string, error) {
	invalid := errors.New("use an IP address or DNS name with optional HTTPS and port, e.g. phone.example.com or [2001:db8::1]:8443")
	s := strings.TrimSuffix(strings.TrimSpace(input), "/")
	if s == "" || strings.ContainsAny(s, "?#%@\\") {
		return "", invalid
	}
	if !strings.Contains(s, "://") {
		if ip, err := netip.ParseAddr(s); err == nil {
			if ip.Is4In6() {
				return "", invalid
			}
			return httpsOrigin(ip.String(), ""), nil
		}
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.Opaque != "" || strings.HasSuffix(u.Host, ":") || u.Port() != "" && !validPort(u.Port()) {
		return "", invalid
	}
	host := strings.ToLower(u.Hostname())
	if ip, err := netip.ParseAddr(host); err == nil {
		if ip.Is6() != strings.HasPrefix(u.Host, "[") || ip.Is4In6() {
			return "", invalid
		}
		host = ip.String()
	} else if strings.HasPrefix(u.Host, "[") || !validDNS(host) {
		return "", invalid
	}
	return httpsOrigin(host, u.Port()), nil
}

func validOrigin(origin string) bool {
	normalized, err := normalizeAddress(origin)
	return err == nil && normalized == origin
}

// The UDP socket is independent of the public address, e.g. forwarded
// from another machine, another port or a different network interface.
func (c *config) addresses() error {
	var err error
	c.origin, err = normalizeAddress(c.origin)
	if err != nil {
		return fmt.Errorf("-origin: %w", err)
	}
	web, _ := url.Parse(c.origin)
	switch {
	case c.media == "":
		c.media = c.origin
		if c.proxy {
			c.media = httpsOrigin(web.Hostname(), "8443")
		}
	case strings.HasPrefix(c.media, ":") && validPort(c.media[1:]):
		c.media = httpsOrigin(web.Hostname(), c.media[1:])
	default:
		c.media, err = normalizeAddress(c.media)
		if err != nil {
			return fmt.Errorf("-media: %w", err)
		}
	}
	media, _ := url.Parse(c.media)
	if !c.proxy && web.Hostname() != media.Hostname() {
		return errors.New("use -proxy for a separate WebTransport hostname or IP")
	}
	return nil
}

// A proxy setup carries a public trust anchor and the trusted page URL.
// They travel together from the administrator to the device, never via
// an unauthenticated network request or the website's reverse proxy.
func proxyTrust(trust string) (string, *x509.Certificate, error) {
	header, body, _ := strings.Cut(trust, "\n")
	page, der, ok := strings.Cut(body, "\n")
	if !ok || header != proxyHeader || !validOrigin(page) || strings.ContainsAny(der, "\r\n") {
		return "", nil, errors.New("invalid proxy setup, import the complete device.wt-device")
	}
	cert, err := relayIdentity(der)
	return page, cert, err
}

// A custom bundle applies only to a user-supplied TLS certificate. A
// proxy setup always uses its own relay identity as the only trust root.
func (a access) roots(ca []byte) (*x509.CertPool, error) {
	if a.issuer == nil && ca == nil {
		return nil, nil
	}
	roots := x509.NewCertPool()
	if a.issuer != nil {
		if ca != nil {
			return nil, errors.New("proxy setup already pins the relay, omit -ca-file")
		}
		roots.AddCert(a.issuer)
	} else if !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("could not load the relay CA bundle")
	}
	return roots, nil
}

func readAccess(path string, browser bool) (access, error) {
	f, err := os.Open(path)
	if err != nil {
		return access{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2049))
	if err != nil {
		return access{}, err
	}
	data := strings.TrimSuffix(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	var a access
	invalid := errors.New("invalid device setup, use the private .wt-device file from -init-relay")
	if browser {
		invalid = errors.New("invalid browser setup, use the private .wt-browser file from -init-relay")
		var ok bool
		data, ok = strings.CutPrefix(data, browserHeader+"\n")
		if !ok {
			return access{}, invalid
		}
	} else if strings.HasPrefix(data, proxyHeader+"\n") {
		parts := strings.SplitN(data, "\n", 4)
		if len(parts) != 4 {
			return access{}, invalid
		}
		a.page, a.issuer, err = proxyTrust(strings.Join(parts[:3], "\n"))
		if err != nil {
			return access{}, err
		}
		data = parts[3]
	}
	origin, key, ok := strings.Cut(data, "\n")
	if len(b) > 2048 || !ok || !validOrigin(origin) || !validKey(key) {
		return access{}, invalid
	}
	a.origin, a.key = origin, key
	return a, nil
}

func (c config) initRelay() error {
	if err := c.addresses(); err != nil {
		return err
	}
	type setupFile struct{ name, content string }
	files := []setupFile{
		{browserSetup, browserHeader + "\n" + c.origin + "\n" + newToken()},
		{deviceSetup, c.media + "\n" + newToken()},
	}
	if c.proxy {
		public, private, err := newRelayIdentity(time.Now())
		if err != nil {
			return err
		}
		files[1].content = proxyHeader + "\n" + c.origin + "\n" + public + "\n" + files[1].content
		files = append(files, setupFile{transportKey, strings.TrimSuffix(private, "\n")})
	}
	if err := os.Mkdir(c.initDir, 0700); err != nil {
		return err
	}
	for i, f := range files {
		if err := createPrivateFile(filepath.Join(c.initDir, f.name), f.content); err != nil {
			for _, created := range files[:i] {
				os.Remove(filepath.Join(c.initDir, created.name))
			}
			os.Remove(c.initDir)
			return err
		}
	}
	fmt.Println("Browser / 浏览器", c.origin, browserSetup)
	fmt.Println("USB or Android / 电脑或安卓", c.media, deviceSetup)
	fmt.Println("Private files in", c.initDir, "— transfer each only to its intended device. 请分开保管两份配置。")
	if c.proxy {
		fmt.Println(transportKey, "stays on this relay. 此文件只留在中继服务器。")
	}
	return nil
}

func (g *gateway) loadRelay(c *config) error {
	browser, err := readAccess(filepath.Join(c.relayDir, browserSetup), true)
	if err != nil {
		return err
	}
	device, err := readAccess(filepath.Join(c.relayDir, deviceSetup), false)
	if err != nil {
		return err
	}
	if browser.key == device.key {
		return errors.New("device and browser keys must be different")
	}
	c.origin, c.media = browser.origin, device.origin
	if device.issuer != nil {
		if c.cert != "" || c.key != "" {
			return errors.New("this relay uses an external HTTPS proxy, keep website certificates at the proxy")
		}
		if device.page != c.origin {
			return errors.New("use browser and device files for the same web address")
		}
		private, err := os.ReadFile(filepath.Join(c.relayDir, transportKey))
		if err != nil {
			return err
		}
		issuer, err := tls.X509KeyPair(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: device.issuer.Raw}), private)
		if err != nil {
			return errors.New("transport.key does not match device.wt-device")
		}
		issuer.Leaf = device.issuer
		c.proxy = true
		g.pinned = &pinnedTransport{issuer: &issuer}
	}
	if err := c.addresses(); err != nil {
		return err
	}
	g.tokenHash = sha256.Sum256([]byte(browser.key))
	g.relay = newRelay(device.key)
	return nil
}
