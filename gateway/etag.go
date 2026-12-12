package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
)

// actionETag returns the strong entity tag of an action: a hash of its /v1 representation,
// so any change a client can see changes the tag. The explanation route and the
// approve and reject responses serve it. approve and reject check it against If-Match.
func actionETag(a AutonomousAction) string {
	raw, _ := json.Marshal(toV1Action(a))
	sum := sha256.Sum256(raw)
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

// etagList splits an If-Match or If-None-Match value into entity tags.
func etagList(v string) []string {
	var out []string
	for _, p := range strings.Split(v, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ifMatchOK reports whether an If-Match header matches etag. The comparison is strong: a
// weak tag never matches. "*" does not match either: approve must name what the human
// read, and a wildcard says nothing about that.
func ifMatchOK(header, etag string) bool {
	for _, t := range etagList(header) {
		if t == etag {
			return true
		}
	}
	return false
}

// ifNoneMatchHit reports whether an If-None-Match header names etag. It uses the weak
// comparison of RFC 9110 section 8.8.3.2, and "*" matches any current resource.
func ifNoneMatchHit(header, etag string) bool {
	for _, t := range etagList(header) {
		if t == "*" || strings.TrimPrefix(t, "W/") == etag {
			return true
		}
	}
	return false
}

// notModified writes a 304 with the ETag and no body.
func notModified(w http.ResponseWriter, etag string) {
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusNotModified)
}
