package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestFindPlatformTools(t *testing.T) {
	// Neither the working directory nor a relative environment value
	// should select a different ADB after desktop launch.
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("PATH", ".")
	t.Setenv("ANDROID_HOME", ".")
	t.Setenv("ANDROID_SDK_ROOT", filepath.Join(dir, "SDK with spaces"))
	tool := "adb"
	if runtime.GOOS == "windows" {
		tool += ".exe"
	}
	for _, sub := range []string{"", "platform-tools", filepath.Join("SDK with spaces", "platform-tools")} {
		if sub != "" {
			if err := os.MkdirAll(sub, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(sub, tool), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	got, err := findADB()
	want := filepath.Join(os.Getenv("ANDROID_SDK_ROOT"), "platform-tools", tool)
	if err != nil || got != want {
		t.Fatalf("selected %q, want %q, error %v", got, want, err)
	}
}

func TestConsoleSelection(t *testing.T) {
	ready, err := authorizedDevices("one\tdevice\nblocked\tunauthorized\ntwo\tdevice\n", "")
	if err != errMultiple || len(ready) != 2 {
		t.Fatal(ready, err)
	}
	var prompts strings.Builder
	c := console{bufio.NewScanner(strings.NewReader("not a number\n0\n3\n2\n")), &prompts}
	got, err := c.choose(context.Background(), ready)
	if err != nil || got != "two" || strings.Contains(prompts.String(), "blocked") {
		t.Fatal(got, prompts.String(), err)
	}
	if _, err := c.choose(context.Background(), ready); err == nil {
		t.Error("must not choose a device on EOF")
	}
}

func TestDesktopBrowserPage(t *testing.T) {
	var out strings.Builder
	term := console{out: &out}
	term.showRelay("online https://phone.example")
	if !strings.Contains(out.String(), "https://phone.example") || !strings.Contains(out.String(), browserSetup) {
		t.Fatal(out.String())
	}
}

func TestDesktopRelayIsExplicit(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "wt-scrcpy")
	origin := "https://test.example:8443"
	key := newToken()
	if err := createPrivateFile(filepath.Join(dir, deviceSetup), origin+"\n"+key); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"\n", "n\n1\n", "2\n", ""} {
		var output strings.Builder
		term := console{bufio.NewScanner(strings.NewReader(input)), &output}
		got, err := term.relayChoice(context.Background(), exe)
		if !strings.Contains(output.String(), origin) || strings.Contains(output.String(), key) {
			t.Fatal("prompt must identify the relay and keep its credential private")
		}
		if (err != nil) != (input == "") {
			t.Fatal("expected an explicit choice or an error on EOF")
		}
		if input == "2\n" {
			if got.origin != origin || got.key != key {
				t.Fatal("incorrect relay selection")
			}
		} else if got != (access{}) {
			t.Fatal("published without consent")
		}
	}
}

func TestConfirmationOriginAndDecision(t *testing.T) {
	input, answer := io.Pipe()
	defer input.Close()
	g := gateway{desktop: console{bufio.NewScanner(input), io.Discard}.approvals()}
	server := httptest.NewUnstartedServer(http.HandlerFunc(g.approve))
	g.origin = "http://" + server.Listener.Addr().String()
	server.Start()
	defer server.Close()
	defer answer.Close()
	request := func(origin string, data []byte, want int) *http.Response {
		t.Helper()
		req, err := http.NewRequest("POST", server.URL+"/approve", bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			res.Body.Close()
			t.Fatalf("got %d, want %d", res.StatusCode, want)
		}
		return res
	}
	digest := sha256.Sum256([]byte(newToken()))
	request("https://unrelated.example", digest[:], 403).Body.Close()
	request(server.URL, digest[:31], 403).Body.Close()
	for _, line := range []string{"N\n", "\n"} {
		r := request(server.URL, digest[:], 200)
		if len(r.Header.Get("X-WT-Confirm")) != 6 || g.desktop.approved.Load() != nil {
			t.Fatal("approval must wait for console input")
		}
		request(server.URL, make([]byte, 32), 409).Body.Close()
		if _, err := io.WriteString(answer, line); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r.Body)
		r.Body.Close()
		ok := line == "\n"
		if err != nil || (string(b) == "approved") != ok || (g.desktop.approved.Load() != nil) != ok {
			t.Fatal("unexpected authorization")
		}
	}
	if *g.desktop.approved.Load() != digest {
		t.Fatal("approved a different request")
	}
}

func TestBusyLauncherPort(t *testing.T) {
	for _, network := range []string{"tcp", "udp"} {
		t.Run(network, func(t *testing.T) {
			web, media := listenGateway(t)
			addr := web.Addr().String()
			if network == "tcp" {
				media.Close()
				defer web.Close()
			} else {
				web.Close()
				defer media.Close()
			}
			var g gateway
			if tcp, udp, err := g.listen(addr, "", false); err == nil {
				tcp.Close()
				udp.Close()
				t.Fatal("changed an explicit port")
			}
			tcp, udp, err := g.listen(addr, "", true)
			if err != nil {
				t.Fatal(err)
			}
			defer tcp.Close()
			defer udp.Close()
			if g.host == addr || g.host != tcp.Addr().String() || g.origin != "http://"+g.host ||
				g.udpHost != g.host || g.host != udp.LocalAddr().String() || !strings.HasPrefix(g.host, "127.0.0.1:") {
				t.Fatal("mismatched launcher origin and listeners")
			}
		})
	}
}

func TestOpenOnlyForInteractiveLoopback(t *testing.T) {
	for _, c := range []config{
		{open: true, check: true},
		{open: true, origin: "https://phone.example.com", tokenFile: "access.key"},
		{open: true, tokenFile: "access.key"},
		{open: true, connect: "device.wt-device"},
	} {
		if c.validateMode() == nil {
			t.Error("expected interactive mode conflict")
		}
	}
	if err := (config{listen: "127.0.0.1:8787", open: true}).validateMode(); err != nil {
		t.Fatal(err)
	}
}
