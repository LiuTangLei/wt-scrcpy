package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestInstallPlatformTools(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"HOME", "LOCALAPPDATA", "USERPROFILE", "XDG_CACHE_HOME"} {
		t.Setenv(name, home)
	}
	for _, name := range []string{"ANDROID_HOME", "ANDROID_SDK_ROOT", "PATH"} {
		t.Setenv(name, "")
	}
	if a := platformTools("linux", "arm64"); a.platform != "" {
		t.Fatal("Linux upstream ZIP is x86-64 only")
	}
	a, dest := toolsCache()
	if dest == "" {
		if runtime.GOOS == "linux" && runtime.GOARCH != "amd64" {
			return
		}
		t.Fatal("missing tools cache")
	}
	// A check never asks a question. Neither an empty line nor an
	// unrelated response in the launcher authorizes an installation.
	if _, err := (config{check: true}).resolveADB(t.Context(), console{}); err != errNoADB {
		t.Fatal(err)
	}
	var prompt strings.Builder
	term := console{bufio.NewScanner(strings.NewReader("\ny\n")), &prompt}
	if _, err := (config{open: true}).resolveADB(t.Context(), term); err == nil ||
		!strings.Contains(prompt.String(), toolsTerms) || !strings.Contains(prompt.String(), "INSTALL") ||
		strings.Contains(prompt.String(), "Downloading") {
		t.Fatal("unexpected install or missing terms", err)
	}
	rel, err := filepath.Rel(home, dest)
	if err != nil || !filepath.IsLocal(rel) {
		t.Fatal("cache outside test home")
	}
	adb := "adb"
	if runtime.GOOS == "windows" {
		adb += ".exe"
	}
	var src bytes.Buffer
	z := zip.NewWriter(&src)
	for _, file := range []string{adb, "NOTICE.txt", "lib64/library"} {
		header := &zip.FileHeader{Name: "platform-tools/" + file}
		header.SetMode(0755)
		out, err := z.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write([]byte(file)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	a.size = int64(src.Len())
	a.digest = fmt.Sprintf("%x", sha256.Sum256(src.Bytes()))
	changed := bytes.Clone(src.Bytes())
	changed[10] ^= 1
	for _, broken := range [][]byte{changed, src.Bytes()[:src.Len()-1], append(bytes.Clone(src.Bytes()), 0)} {
		if err := a.install(dest, bytes.NewReader(broken)); err == nil {
			t.Fatal("invalid download accepted")
		}
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Fatal("partial install exposed")
		}
	}
	if err := a.install(dest, bytes.NewReader(src.Bytes())); err != nil {
		t.Fatal(err)
	}
	if got, err := findADB(); err != nil || got != filepath.Join(dest, "platform-tools", adb) {
		t.Fatal(got, err)
	}
	if err := a.install(dest, bytes.NewReader(src.Bytes())); err == nil {
		t.Fatal("existing directory replaced")
	}
	b, err := os.ReadFile(filepath.Join(dest, "platform-tools", "lib64", "library"))
	if err != nil || string(b) != "lib64/library" {
		t.Fatal("missing library", err)
	}
}
