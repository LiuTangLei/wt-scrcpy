package main

import (
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/acme/autocert"
)

const (
	browserSetup  = "browser.wt-browser"
	deviceSetup   = "device.wt-device"
	browserHeader = "wt-scrcpy browser"
)

//go:embed deploy/nginx-https.conf
var nginxTemplate string

type access struct {
	origin, key string
}

func validDNS(name string) bool {
	if len(name) > 253 || name == "" {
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

// Each peer gets just its own endpoint and key. The distinct file shapes
// are intentional even when the two public ports happen to be the same.
func readAccess(path string, browser bool) (access, error) {
	f, err := os.Open(path)
	if err != nil {
		return access{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 1025))
	if err != nil {
		return access{}, err
	}
	data := strings.TrimSuffix(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	invalid := errors.New("invalid device setup, use the private .wt-device file from -init-relay")
	if browser {
		invalid = errors.New("invalid browser setup, use the private .wt-browser file from -init-relay")
		var ok bool
		data, ok = strings.CutPrefix(data, browserHeader+"\n")
		if !ok {
			return access{}, invalid
		}
	}
	origin, key, ok := strings.Cut(data, "\n")
	if len(b) > 1024 || !ok || !validOrigin(origin) || !validKey(key) {
		return access{}, invalid
	}
	return access{origin, key}, nil
}

func (c config) initRelay() error {
	if !validOrigin(c.origin) || c.udpPort != "" && !validPort(c.udpPort) {
		return errors.New("use -init-relay DIR -origin https://phone.example.com with optional -udp-port 8443")
	}
	u, _ := url.Parse(c.origin)
	media := c.origin
	if c.udpPort != "" {
		media = httpsOrigin(u.Hostname(), c.udpPort)
	}
	// Refuse existing directories, including partially configured servers.
	if err := os.Mkdir(c.initDir, 0700); err != nil {
		return err
	}
	var created []string
	save := func(name, content string) error {
		path := filepath.Join(c.initDir, name)
		if err := createPrivateFile(path, content); err != nil {
			for _, f := range created {
				os.Remove(f)
			}
			os.Remove(c.initDir)
			return err
		}
		created = append(created, path)
		return nil
	}
	if err := save(browserSetup, browserHeader+"\n"+c.origin+"\n"+newToken()); err != nil {
		return err
	}
	if err := save(deviceSetup, media+"\n"+newToken()); err != nil {
		return err
	}
	if media != c.origin && u.Port() == "" && validDNS(u.Hostname()) {
		body := strings.ReplaceAll(nginxTemplate, "phone.example.com", u.Hostname())
		body = strings.ReplaceAll(body, "UDP 8443", "UDP "+c.udpPort)
		if err := save("nginx.conf", strings.TrimSuffix(body, "\n")); err != nil {
			return err
		}
	}
	fmt.Println("Browser / 浏览器", c.origin, browserSetup)
	fmt.Println("USB or Android / 电脑或安卓", media, deviceSetup)
	fmt.Println("Private files in", c.initDir, "— transfer each only to its intended device. 请分开保管两份配置。")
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
	u, _ := url.Parse(browser.origin)
	v, _ := url.Parse(device.origin)
	if u.Hostname() != v.Hostname() {
		return errors.New("relay setup files must name the same host")
	}
	if browser.key == device.key {
		return errors.New("device and browser keys must be different")
	}
	c.origin = browser.origin
	if c.udpListen == "" && u.Host != v.Host {
		port := v.Port()
		if port == "" {
			port = "443"
		}
		c.udpListen = net.JoinHostPort("0.0.0.0", port)
	}
	if c.udpListen != "" {
		_, port, err := net.SplitHostPort(c.udpListen)
		if err != nil || !validPort(port) || httpsOrigin(u.Hostname(), port) != device.origin {
			return errors.New("UDP port must match the device setup")
		}
	}
	if c.autoCert {
		if u.Host != v.Host || u.Port() != "" || !strings.Contains(u.Host, ".") || net.ParseIP(u.Hostname()) != nil || !validDNS(u.Host) {
			return errors.New("-letsencrypt requires one public DNS name on both TCP and UDP 443")
		}
		// systemd credentials are read-only. StateDirectory= supplies
		// writable persistent storage owned by the service's dynamic UID.
		state := os.Getenv("STATE_DIRECTORY")
		if state == "" {
			state = c.relayDir
		} else if !filepath.IsAbs(state) || len(filepath.SplitList(state)) != 1 {
			return errors.New("use a single absolute STATE_DIRECTORY for the certificate cache")
		}
		cache := filepath.Join(state, "acme")
		if !c.check {
			if err := os.MkdirAll(cache, 0700); err != nil {
				return fmt.Errorf("prepare certificate cache: %w", err)
			}
			// autocert keeps serving even if it cannot persist a new key.
			// Report a broken mount before requesting a public certificate.
			f, err := os.CreateTemp(cache, ".write-check-*")
			if err != nil {
				return fmt.Errorf("write certificate cache: %w", err)
			}
			f.Close()
			if err := os.Remove(f.Name()); err != nil {
				return err
			}
		}
		g.manager = &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(u.Hostname()),
			Cache:      autocert.DirCache(cache),
		}
	} else if c.cert == "" && c.key == "" {
		c.cert = filepath.Join(c.relayDir, "fullchain.pem")
		c.key = filepath.Join(c.relayDir, "privkey.pem")
	}
	g.tokenHash = sha256.Sum256([]byte(browser.key))
	g.relay = newRelay(device.key)
	return nil
}
