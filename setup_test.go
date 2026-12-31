package main

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRelaySetup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private relay")
	const host = "phone.example.org"
	c := config{initDir: dir, origin: "https://" + host, udpPort: "9443"}
	if err := run(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), c); !errors.Is(err, os.ErrExist) {
		t.Fatalf("init replaced a directory: %v", err)
	}
	bfile, dfile := filepath.Join(dir, browserSetup), filepath.Join(dir, deviceSetup)
	browser, err := readAccess(bfile, true)
	if err != nil || browser.origin != c.origin {
		t.Fatal("invalid browser setup", err)
	}
	device, err := readAccess(dfile, false)
	if err != nil || device.origin != c.origin+":9443" || device.key == browser.key {
		t.Fatal("invalid device setup", err)
	}
	for _, p := range []string{dir, bfile, dfile} {
		i, err := os.Stat(p)
		if err != nil || runtime.GOOS != "windows" && i.Mode().Perm()&0077 != 0 {
			t.Error("insecure relay permissions")
		}
	}
	if _, err := readAccess(bfile, false); err == nil {
		t.Fatal("browser file accepted on a USB host")
	}
	if _, err := readAccess(dfile, true); err == nil {
		t.Fatal("device file accepted on browser path")
	}
	body, err := os.ReadFile(filepath.Join(dir, "nginx.conf"))
	if err != nil || !strings.Contains(string(body), "server_name "+host+";") || !strings.Contains(string(body), "proxy_ssl_name "+host+";") || strings.Contains(string(body), device.key) || strings.Contains(string(body), browser.key) {
		t.Fatal("incorrect Nginx setup")
	}
	var g gateway
	cfg := config{relayDir: dir}
	if err := g.loadRelay(&cfg); err != nil || cfg.origin != c.origin || cfg.udpListen != "0.0.0.0:9443" || g.tokenHash != sha256.Sum256([]byte(browser.key)) || g.relay.keyHash != sha256.Sum256([]byte(device.key)) {
		t.Fatal("failed to provision split relay", err)
	}
	if g.loadRelay(&config{relayDir: dir, autoCert: true}) == nil || g.loadRelay(&config{relayDir: dir, udpListen: "127.0.0.1:9543"}) == nil {
		t.Error("inconsistent listener ports")
	}
	for _, data := range []string{device.origin + "\n" + browser.key, "https://other.example.com\n" + device.key, device.key, device.origin + "\n" + device.key + "\nextra", strings.Repeat("x", 1025)} {
		if err := os.WriteFile(dfile, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		err := g.loadRelay(&config{relayDir: dir})
		if err == nil || strings.Contains(err.Error(), device.key) || strings.Contains(err.Error(), browser.key) {
			t.Fatal("invalid access file accepted or leaked")
		}
	}
}

func TestAutoCertificateOffline(t *testing.T) {
	t.Setenv("STATE_DIRECTORY", "")
	dir := filepath.Join(t.TempDir(), "relay")
	const host = "wt.example.org"
	if err := run(t.Context(), config{initDir: dir, origin: "https://" + host}); err != nil {
		t.Fatal(err)
	}
	c := config{relayDir: dir, check: true, autoCert: true}
	if err := run(t.Context(), c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "acme")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline check touched certificate cache")
	}
	var g gateway
	if err := g.loadRelay(&c); err != nil {
		t.Fatal(err)
	}
	if g.manager.HostPolicy(t.Context(), host) != nil || g.manager.HostPolicy(t.Context(), "other.example.org") == nil {
		t.Fatal("certificate request not restricted to selected host")
	}
}

func TestCertificateStateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "relay")
	if err := run(t.Context(), config{initDir: dir, origin: "https://wt.example.org"}); err != nil {
		t.Fatal(err)
	}
	state := t.TempDir()
	t.Setenv("STATE_DIRECTORY", state)
	var g gateway
	if err := g.loadRelay(&config{relayDir: dir, autoCert: true}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(state, "acme"))
	if err != nil || len(entries) != 0 {
		t.Fatalf("cache preparation: %v %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "acme")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote into the credentials instead of state directory")
	}
	t.Setenv("STATE_DIRECTORY", filepath.Join(dir, deviceSetup))
	if err := g.loadRelay(&config{relayDir: dir, autoCert: true}); err == nil {
		t.Fatal("accepted unusable cache")
	}
}

func TestAndroidRelaySetup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "relay")
	const host = "https://phone.example.org"
	if err := run(t.Context(), config{initDir: dir, origin: host, udpPort: "8443"}); err != nil {
		t.Fatal(err)
	}
	runAndroidCheck(t, "RelaySetup.java", `package dev.wt.scrcpy;
import java.nio.file.Files;
import java.nio.file.Path;

class Check {
    public static void main(String[] paths) throws Exception {
        String device = Files.readString(Path.of(paths[0]));
        String browser = Files.readString(Path.of(paths[1]));
        String[] parts = RelaySetup.device(device.replace("\n","\r\n"));
        if (!parts[0].equals("https://phone.example.org:8443")
                || !RelaySetup.endpoint("PHONE。Example.org：443/").equals("https://phone.example.org")
                || !RelaySetup.endpoint("[::1]:8443").equals("https://[::1]:8443"))
            throw new AssertionError("wrong endpoint");
        for (String value : new String[] {browser, parts[1], device + "\n", device + " ",
                "https://phone.example.org\nshort", device.replace("https:", "http:"),
                device.replace("8443", "08443"), device.replace("8443", "0"),
                device.replace("8443", "70000"), device.replace("8443", "8443/path"),
                device.replace("phone", "user@phone"), device.replace("phone", "phone-")}) {
            try {
                RelaySetup.device(value);
                throw new AssertionError("bad device file accepted");
            } catch (IllegalArgumentException expected) {}
        }
    }
}
`, filepath.Join(dir, deviceSetup), filepath.Join(dir, browserSetup))
}

func TestSetupOrigins(t *testing.T) {
	for _, s := range []string{"https://phone.example.org", "https://[2001:db8::1]:8443", "https://[::1]", "https://127.0.0.1:8000"} {
		if !validOrigin(s) {
			t.Error("rejected origin", s)
		}
	}
	for _, s := range []string{"https://phone.example.org\\", "https://-www.test", "https://foo-.test", "https://[::1]:443", "https://[::1]:", "https://phone.test#", "https://phone.test?"} {
		if validOrigin(s) {
			t.Error("accepted origin", s)
		}
	}
}
