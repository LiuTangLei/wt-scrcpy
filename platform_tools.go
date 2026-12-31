package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// Official stable channel archives from Google's repository2-3.xml.
// Only the guided launcher can download, after the user accepts the terms.
// The installation belongs to this user and survives replacing the app ZIP.
const (
	toolsVersion = "37.0.3"
	toolsTerms   = "https://developer.android.com/studio/terms"
)

type toolsArchive struct {
	platform string
	size     int64
	digest   string
}

func platformTools(system, arch string) toolsArchive {
	switch system {
	case "darwin":
		return toolsArchive{"darwin", 16597626, "df21339b9371fef9b19264404338dc686f59a88a1dce634b963da344909001d6"}
	case "windows":
		return toolsArchive{"win", 8188601, "89d108360a3bf2924d3bea837239edaccc22fd6ff5befd3787c4348a9fe4f09d"}
	case "linux":
		if arch == "amd64" {
			return toolsArchive{"linux", 9571024, "214548146cadb2ca3508143d8a1d4be4c59de5bb837253e3ede89ed74cf450d1"}
		}
	}
	return toolsArchive{}
}

func toolsCache() (toolsArchive, string) {
	a := platformTools(runtime.GOOS, runtime.GOARCH)
	dir, err := os.UserCacheDir()
	if a.platform == "" || err != nil || !filepath.IsAbs(dir) {
		return a, ""
	}
	return a, filepath.Join(dir, "wt-scrcpy", toolsVersion+"-"+a.platform)
}

func (a toolsArchive) download(ctx context.Context, dest string) error {
	addr := "https://dl.google.com/android/repository/platform-tools_r" + toolsVersion + "-" + a.platform + ".zip"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return err
	}
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("dl.google.com HTTP %d", resp.StatusCode)
	}
	return a.install(dest, resp.Body)
}

func (a toolsArchive) install(dest string, src io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(src, a.size+1))
	if err != nil {
		return err
	}
	if int64(len(data)) != a.size || fmt.Sprintf("%x", sha256.Sum256(data)) != a.digest {
		return errors.New("platform tools ZIP verification failed / 工具包校验失败")
	}
	// Verify the complete, pinned ZIP before creating any files. Copy the
	// distribution intact, including its notices and companion libraries.
	files, err := zip.NewReader(bytes.NewReader(data), a.size)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf("already exists / 目录已存在 %s", dest)
	}
	root := filepath.Dir(dest)
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(root, ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := os.CopyFS(stage, files); err != nil {
		return err
	}
	return os.Rename(stage, dest)
}
