package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"fmt"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed web/index.html web/style.css web/manifest.webmanifest web/manifest.en.webmanifest web/mark.svg web/icon.png web/landscape.svg
//go:embed web/app.js web/audio.js web/codecs.js web/input.js web/locale.js web/media.js web/transport.js
//go:embed web/view.js web/gestures.js web/remote.css web/coast.svg web/health.js web/access.js
//go:embed web/insights.js web/insights.css web/client.js web/gateway.js web/output.js web/playout.js
var assets embed.FS

// Only the immutable, public client files are compressed. Do this once at
// startup so opening a new tab never runs a compressor alongside capture.
func (g *gateway) registerAssets(mux *http.ServeMux) error {
	// OS MIME databases can associate JS or manifests with other types.
	types := map[string]string{
		".js":          "text/javascript; charset=utf-8",
		".css":         "text/css; charset=utf-8",
		".html":        "text/html; charset=utf-8",
		".webmanifest": "application/manifest+json",
		".svg":         "image/svg+xml",
		".png":         "image/png",
	}
	files, err := assets.ReadDir("web")
	if err != nil {
		return err
	}
	// Keep the whole module graph on one revision, including workers.
	// Their CSP also depends on the public WebTransport endpoint.
	hash := sha256.New()
	fmt.Fprintln(hash, g.udpHost)
	content := make(map[string][]byte, len(files))
	for _, file := range files {
		name := file.Name()
		plain, err := assets.ReadFile("web/" + name)
		if err != nil {
			return err
		}
		fmt.Fprintln(hash, name, len(plain))
		hash.Write(plain)
		content[name] = plain
	}
	prefix := fmt.Sprintf("/ui/%x/", hash.Sum(nil)[:16])
	for name, plain := range content {
		route := "/" + name
		versioned := false
		switch path.Ext(name) {
		case ".html":
			route = "/{$}"
			// Bind the media destination to this page as well as the worker CSP.
			// Only a validated, canonical HTTPS authority reaches this template.
			plain = bytes.Replace(plain, []byte("<html "), []byte(`<html data-media="`+g.udpHost+`" `), 1)
			if g.pinned != nil {
				plain = bytes.Replace(plain, []byte("<html "), []byte("<html data-pinned "), 1)
			}
			if g.desktop != nil {
				plain = bytes.Replace(plain, []byte("<html "), []byte("<html data-desktop "), 1)
			}
			plain = bytes.ReplaceAll(plain, []byte(`="./`), []byte(`="`+prefix))
		case ".css", ".js", ".svg":
			route = prefix + name
			versioned = true
		}
		var compressed bytes.Buffer
		if len(plain) > 512 && path.Ext(name) != ".png" {
			writer := gzip.NewWriter(&compressed)
			if _, err := writer.Write(plain); err != nil {
				return err
			}
			if err := writer.Close(); err != nil {
				return err
			}
		}
		contentType := types[path.Ext(name)]
		mux.HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", contentType)
			if versioned {
				w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
			}
			data := plain
			if compressed.Len() != 0 {
				w.Header().Set("Vary", "Accept-Encoding")
				for enc := range strings.SplitSeq(r.Header.Get("Accept-Encoding"), ",") {
					if strings.EqualFold(strings.TrimSpace(enc), "gzip") {
						w.Header().Set("Content-Encoding", "gzip")
						data = compressed.Bytes()
						break
					}
				}
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
		})
	}
	return nil
}
