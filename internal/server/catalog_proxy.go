package server

import (
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
)

// catalogProxy passes /api/catalog/* to Cinnamon's metadata service (catalog.py),
// so clients reach posters, cast and catalog entries on the same address as the
// API. The service checks every request's bearer token against /api/auth/me.
func catalogProxy() http.Handler {
	target := strings.TrimSpace(os.Getenv("POPCORN_CATALOG_URL"))
	if target == "" {
		target = "http://127.0.0.1:8098"
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return http.NotFoundHandler()
	}
	proxy := httputil.NewSingleHostReverseProxy(parsed)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		http.Error(w, "catalog service unavailable", http.StatusBadGateway)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = parsed.Host
		proxy.ServeHTTP(w, r)
	})
}
