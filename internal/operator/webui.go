package operator

import (
	"bytes"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"tetik/web"
)

const webUICSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'"

func webUIHandler() http.Handler {
	dist, err := web.Dist()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			setWebSecurityHeaders(w, "no-store")
			http.Error(w, "web assets unavailable", http.StatusServiceUnavailable)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			setWebSecurityHeaders(w, "no-store")
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		name := strings.TrimPrefix(clean, "/")
		if name == "" || name == "." {
			serveEmbeddedFile(w, r, dist, "index.html", "no-store")
			return
		}
		if info, err := fs.Stat(dist, name); err == nil && info.Mode().IsRegular() {
			cache := "no-cache"
			if strings.HasPrefix(name, "assets/") {
				cache = "public, max-age=31536000, immutable"
			}
			serveEmbeddedFile(w, r, dist, name, cache)
			return
		}
		if isWebSPARoute(clean) {
			serveEmbeddedFile(w, r, dist, "index.html", "no-store")
			return
		}
		setWebSecurityHeaders(w, "no-store")
		http.NotFound(w, r)
	})
}

func isWebSPARoute(clean string) bool {
	switch clean {
	case "/", "/radar", "/kaynaklar", "/masa", "/gecmis", "/ayarlar":
		return true
	}
	if sym, ok := strings.CutPrefix(clean, "/coin/"); ok && len(sym) > 0 && len(sym) <= 12 && !strings.Contains(sym, "/") {
		for _, ch := range sym {
			if !((ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')) {
				return false
			}
		}
		return true
	}
	return false
}

func setWebSecurityHeaders(w http.ResponseWriter, cacheControl string) {
	w.Header().Set("Content-Security-Policy", webUICSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", cacheControl)
}

func serveEmbeddedFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name, cacheControl string) {
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		setWebSecurityHeaders(w, "no-store")
		http.NotFound(w, r)
		return
	}
	setWebSecurityHeaders(w, cacheControl)
	if ct := contentTypeFor(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, path.Base(name), time.Time{}, bytes.NewReader(data))
}

func contentTypeFor(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".woff2":
		return "font/woff2"
	default:
		return mime.TypeByExtension(path.Ext(name))
	}
}
