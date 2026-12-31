package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed static/*
var staticFS embed.FS

const robotsTxt = `User-agent: *
Allow: /
Disallow: /ops/
Disallow: /v1/
Disallow: /metrics
Disallow: /healthz
Disallow: /readyz

Sitemap: https://goodicc.shop/sitemap.xml
`

// Handler serves the embedded zero-CDN Arduino Cloud Web IDE and WebSerial Flasher.
func Handler() http.Handler {
	return HandlerWithOptions(HandlerOptions{})
}

// HandlerWithOptions serves the Web IDE plus server-rendered SEO landing pages backed by live metadata.
func HandlerWithOptions(opts HandlerOptions) http.Handler {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		panic("web: embed sub fs: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(sub))
	libCache := &seoLibraryCache{provider: opts.LibrariesProvider}
	sitemapBytes := buildSitemapXML()

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		rawPath := r.URL.Path
		clean := path.Clean("/" + rawPath)
		if rawPath != "/" && strings.HasSuffix(rawPath, "/") && !strings.HasSuffix(clean, "/") {
			clean += "/"
		}
		if clean == "/robots.txt" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write([]byte(robotsTxt))
			}
			return
		}
		if clean == "/sitemap.xml" {
			w.Header().Set("Content-Type", "application/xml; charset=utf-8")
			w.Header().Set("Cache-Control", "public, max-age=3600")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(sitemapBytes)
			}
			return
		}
		if serveSEORoute(w, r, clean, libCache) {
			return
		}
		if clean == "/" || clean == "/index.html" {
			data, err := fs.ReadFile(sub, "index.html")
			if err != nil {
				http.Error(w, "index not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.WriteHeader(http.StatusOK)
			if r.Method == http.MethodGet {
				_, _ = w.Write(data)
			}
			return
		}

		if strings.HasPrefix(clean, "/static/") {
			rel := strings.TrimPrefix(clean, "/static/")
			if _, err := fs.Stat(sub, rel); err != nil {
				http.NotFound(w, r)
				return
			}
			if strings.HasSuffix(rel, ".mjs") {
				w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			}
			if strings.HasSuffix(rel, ".bundle.js") || strings.HasPrefix(rel, "blockly/") {
				w.Header().Set("Cache-Control", "public, max-age=86400")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/" + rel
			fileServer.ServeHTTP(w, r2)
			return
		}

		http.NotFound(w, r)
	})
}
