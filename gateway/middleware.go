package gateway

import (
	"net/http"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

const (
	// maxURILength is the longest request URI (path and query) a /v1 route accepts.
	maxURILength = 4 << 10
	// maxBodyBytes bounds the body of every /v1 POST route.
	maxBodyBytes = 16 << 10
	// hstsValue is sent when the gateway serves TLS itself or sits behind a TLS proxy.
	hstsValue = "max-age=31536000"
)

// LegacySunset is the date after which the legacy /api/* routes may be removed.
//
// docs/api-standard.md section 2 asks for at least one tagged release and 90 days of
// notice. The /v1 routes first ship in this change (2026-12-10), so the date is about
// 6.5 months later, which leaves room for the dashboard client switch (F2.4c) and one
// release in between.
var LegacySunset = time.Date(2027, time.June, 30, 0, 0, 0, 0, time.UTC)

// legacyDeprecationHeaders sets Deprecation, Sunset and Link on a legacy /api/* response.
// link is the successor route as a URI reference.
func legacyDeprecationHeaders(h http.Header, link string) {
	h.Set("Deprecation", "true")
	h.Set("Sunset", LegacySunset.Format(http.TimeFormat))
	h.Set("Link", link)
}

// commonHeaders sets what every gateway response carries: a fresh request id, the
// security headers and, when TLS is in front, HSTS. The Server header is never set.
func (g *Gateway) commonHeaders(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(requestIDHeader, events.NewUUIDv7())
	setSecurityHeaders(w)
	if g.behindTLS || r.TLS != nil {
		w.Header().Set("Strict-Transport-Security", hstsValue)
	}
}

// v1Base wraps a /v1 handler with the headers and the checks that need no identity:
// URI length (414) and CORS. The gateway sends no Access-Control-Allow-* header and
// answers every OPTIONS request, including a cross-origin preflight, with 405.
// allow is the one method the route accepts.
func (g *Gateway) v1Base(allow string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.commonHeaders(w, r)
		if len(r.URL.RequestURI()) > maxURILength {
			writeProblem(w, r, http.StatusRequestURITooLong, CodeURITooLong, "The request URI is longer than 4096 bytes.")
			return
		}
		if r.Method == http.MethodOptions {
			w.Header().Set("Allow", allow)
			writeProblem(w, r, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "This API does not support cross-origin preflight requests.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// legacyBase wraps a legacy /api/* handler. The body and error format of the handler
// stay as they were. The response gains the common headers and the deprecation headers.
func (g *Gateway) legacyBase(successor string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.commonHeaders(w, r)
		legacyDeprecationHeaders(w.Header(), successor)
		next.ServeHTTP(w, r)
	})
}
