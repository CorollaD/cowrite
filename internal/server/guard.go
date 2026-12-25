package server

import (
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Request size limits. Uploads (ambient loops, voice clips) are the only
// large bodies; everything else is JSON carrying at most one post.
const (
	maxJSONBytes   = 16 << 20
	maxUploadBytes = maxSoundBytes + 1<<20
)

// contentSecurityPolicy keeps any script that slips into rendered post HTML
// from running: only scripts served by this app execute. Inline styles
// stay allowed because themes and the editor rely on them.
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src * data: blob:; " +
	"media-src 'self' blob:; " +
	"font-src 'self' data:; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'"

// guard is the front door for every request. The server has no login, so
// it relies on the browser's own boundaries instead:
//
//   - Host must name this machine, which defeats DNS rebinding: a page on
//     attacker.example that re-resolves to 127.0.0.1 still sends
//     Host: attacker.example.
//   - A state-changing request must come from this origin (or from a
//     non-browser client, which sends no Origin), which defeats CSRF.
//   - Bodies must be JSON or a multipart upload, so a cross-site
//     text/plain form post cannot pass for an API call.
//   - Bodies are size-limited.
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.allowedHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}

		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")

		if isSafeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}

		if !sameOrigin(r) {
			http.Error(w, "cross-origin request refused", http.StatusForbidden)
			return
		}

		multipart := false
		if ct := r.Header.Get("Content-Type"); ct != "" {
			mt, _, err := mime.ParseMediaType(ct)
			switch {
			case err != nil:
				http.Error(w, "invalid content type", http.StatusUnsupportedMediaType)
				return
			case mt == "application/json":
			case mt == "multipart/form-data":
				multipart = true
			default:
				http.Error(w, "unsupported content type", http.StatusUnsupportedMediaType)
				return
			}
		} else if r.ContentLength != 0 {
			// A body with no declared type is never one of ours.
			http.Error(w, "missing content type", http.StatusUnsupportedMediaType)
			return
		}

		limit := int64(maxJSONBytes)
		if multipart {
			limit = maxUploadBytes
			if r.URL.Path == importPath {
				limit = maxImportBytes
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

func isSafeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// allowedHost accepts loopback names, IP literals and the configured host.
// An IP literal cannot be rebound: rebinding needs a domain name the
// attacker controls, and that name is what the browser puts in Host.
func (s *Server) allowedHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "" {
		return false
	}
	if host == "localhost" || net.ParseIP(host) != nil {
		return true
	}
	return strings.EqualFold(host, s.cfg.Host)
}

// sameOrigin reports whether a state-changing request came from this app.
// Browsers send Sec-Fetch-Site and Origin; a request with neither is from
// a non-browser client (curl, a script), which no web page can forge.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" &&
		site != "same-origin" && site != "none" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}
