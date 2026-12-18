// Command dev-media emulates the media edge on loopback. Never run it in production.
package main

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"musicapp/internal/media"
	"musicapp/internal/platform/config"
	"musicapp/internal/platform/storage"
)

func main() {
	cfg := config.Load()
	origin, err := url.Parse(cfg.MediaCDNURL)
	if err != nil || origin.Scheme != "http" || origin.Hostname() != "127.0.0.1" || origin.Port() == "" {
		log.Fatal("dev-media requires MEDIA_CDN_URL=http://127.0.0.1:<port>")
	}
	signer, err := media.NewSigner(cfg.MediaCDNURL, cfg.MediaSigningSecret)
	if err != nil {
		log.Fatal(err)
	}
	store, err := storage.New(context.Background(), storage.Config{Endpoint: cfg.R2Endpoint, AccessKey: cfg.R2AccessKey, SecretKey: cfg.R2SecretKey, Region: cfg.R2Region})
	if err != nil {
		log.Fatal(err)
	}
	artwork := regexp.MustCompile(`^/artwork/[A-Z2-7]{26}\.jpg$`)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" && r.Method != "HEAD" {
			w.WriteHeader(405)
			return
		}
		key, ok := signer.VerifyPath(r.URL.Path)
		if artwork.MatchString(r.URL.Path) {
			key, ok = r.URL.Path[1:], true
		}
		if !ok {
			w.WriteHeader(403)
			return
		}
		data, err := store.Download(r.Context(), cfg.MediaBucket, key)
		if err != nil {
			if storage.IsNotFound(err) {
				w.WriteHeader(404)
			} else {
				w.WriteHeader(502)
			}
			return
		}
		w.Header().Set("Cache-Control", "private, no-store")
		if strings.HasSuffix(key, ".jpg") {
			w.Header().Set("Content-Type", "image/jpeg")
		} else if strings.HasSuffix(key, ".ts") {
			w.Header().Set("Content-Type", "video/mp2t")
		} else {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		}
		http.ServeContent(w, r, key, time.Time{}, bytes.NewReader(data))
	})
	server := http.Server{Addr: origin.Host, Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	log.Print("local media edge listening on ", origin.Host)
	log.Fatal(server.ListenAndServe())
}
