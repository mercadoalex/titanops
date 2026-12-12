package gateway

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"io"
	"net/http"
	"regexp"
	"sync"
	"time"
)

// Idempotency limits (docs/api-standard.md section 7). The store is in memory: keys are
// lost on restart and are not shared across replicas until the durable store of F3.6.
const (
	idempotencyTTL        = 24 * time.Hour
	idempotencyMaxEntries = 10000
	// idempotencyMaxBody is the largest response the store keeps. A larger response is
	// served but not stored, so a retry runs the operation again.
	idempotencyMaxBody = 64 << 10
	idempotencyHeader  = "Idempotency-Key"
	replayedHeader     = "Idempotent-Replayed"
)

var idempotencyKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// idemEntry is one key. A UUID is within the key alphabet, so one pattern covers both forms.
type idemEntry struct {
	id          string
	fingerprint [sha256.Size]byte
	inFlight    bool
	status      int
	contentType string
	etag        string
	body        []byte
	expires     time.Time
	elem        *list.Element
}

// idempotencyStore remembers the response of state-changing requests. Memory is bounded
// by maxEntries. Entries older than the TTL are dropped first. When the store is still
// full the oldest finished entry is evicted, which ends its replay protection early.
type idempotencyStore struct {
	mu         sync.Mutex
	entries    map[string]*idemEntry
	order      *list.List // oldest first
	maxEntries int
	ttl        time.Duration
	now        func() time.Time
}

func newIdempotencyStore(maxEntries int, ttl time.Duration) *idempotencyStore {
	return &idempotencyStore{
		entries: map[string]*idemEntry{}, order: list.New(),
		maxEntries: maxEntries, ttl: ttl, now: time.Now,
	}
}

type idemResult int

const (
	idemStarted  idemResult = iota // the caller runs the operation
	idemReplay                     // the stored response is returned
	idemMismatch                   // same key, different request
	idemInFlight                   // same key, first request still running
	idemFull                       // no room and nothing to evict
)

func (s *idempotencyStore) remove(e *idemEntry) {
	s.order.Remove(e.elem)
	delete(s.entries, e.id)
}

// begin looks the key up and, for a new key, registers it as in flight. For idemReplay
// it returns a copy of the stored entry.
func (s *idempotencyStore) begin(id string, fp [sha256.Size]byte) (idemResult, idemEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if e, ok := s.entries[id]; ok {
		if now.Before(e.expires) {
			switch {
			case e.fingerprint != fp:
				return idemMismatch, idemEntry{}
			case e.inFlight:
				return idemInFlight, idemEntry{}
			default:
				return idemReplay, *e
			}
		}
		s.remove(e)
	}
	// Expiry follows insertion order, so expired entries are all at the front.
	for el := s.order.Front(); el != nil; el = s.order.Front() {
		e := el.Value.(*idemEntry)
		if now.Before(e.expires) {
			break
		}
		s.remove(e)
	}
	for len(s.entries) >= s.maxEntries {
		var victim *idemEntry
		for el := s.order.Front(); el != nil; el = el.Next() {
			if e := el.Value.(*idemEntry); !e.inFlight {
				victim = e
				break
			}
		}
		if victim == nil {
			return idemFull, idemEntry{}
		}
		s.remove(victim)
	}
	e := &idemEntry{id: id, fingerprint: fp, inFlight: true, expires: now.Add(s.ttl)}
	e.elem = s.order.PushBack(e)
	s.entries[id] = e
	return idemStarted, idemEntry{}
}

// finish stores the response of a started request, or forgets the key when the response
// is a 5xx or too large to keep, so the client can retry with the same key.
func (s *idempotencyStore) finish(id string, status int, contentType, etag string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.entries[id]
	if !ok || !e.inFlight {
		return
	}
	if status >= 500 || len(body) > idempotencyMaxBody {
		s.remove(e)
		return
	}
	e.inFlight = false
	e.status, e.contentType, e.etag, e.body = status, contentType, etag, append([]byte(nil), body...)
}

// abandon forgets an in-flight key, for a handler that panicked.
func (s *idempotencyStore) abandon(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.entries[id]; ok && e.inFlight {
		s.remove(e)
	}
}

func (s *idempotencyStore) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}

// recorder captures the response of the wrapped handler while passing it through.
type recorder struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
	over   bool
}

func (rc *recorder) WriteHeader(code int) {
	if rc.status == 0 {
		rc.status = code
	}
	rc.ResponseWriter.WriteHeader(code)
}

func (rc *recorder) Write(b []byte) (int, error) {
	if rc.status == 0 {
		rc.status = http.StatusOK
	}
	if rc.body.Len()+len(b) > idempotencyMaxBody {
		rc.over = true
	} else {
		rc.body.Write(b)
	}
	return rc.ResponseWriter.Write(b)
}

// idempotent wraps a state-changing route. route is the path template. It runs inside
// authentication, so the identity is known. The key is required (400 when missing or
// malformed). The fingerprint covers the route template, the concrete path, the query,
// the If-Match value and the body, so a key reused for anything else is a 409.
func (g *Gateway) idempotent(route string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys := r.Header.Values(idempotencyHeader)
		if len(keys) != 1 || !idempotencyKeyRe.MatchString(keys[0]) {
			detail := "must be present once, as a UUID or 16 to 64 characters from A-Z, a-z, 0-9, underscore and dash"
			writeProblem(w, r, http.StatusBadRequest, CodeValidationFailed, "The Idempotency-Key header is required and must be valid.",
				withFieldErrors([]FieldError{{Field: idempotencyHeader, Code: "invalid_value", Detail: detail}}))
			return
		}
		identity, ok := IdentityFrom(r.Context())
		if !ok {
			writeProblem(w, r, http.StatusUnauthorized, CodeUnauthenticated, "A valid bearer token is required.")
			return
		}
		body, ok := readBody(w, r)
		if !ok {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		h := sha256.New()
		for _, part := range []string{r.Method, route, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Get("If-Match"), r.Header.Get("Content-Type")} {
			h.Write([]byte(part))
			h.Write([]byte{0})
		}
		h.Write(body)
		var fp [sha256.Size]byte
		copy(fp[:], h.Sum(nil))

		id := identity.ID + "\x00" + keys[0]
		res, stored := g.idem.begin(id, fp)
		switch res {
		case idemReplay:
			hd := w.Header()
			hd.Set("Content-Type", stored.contentType)
			if stored.etag != "" {
				hd.Set("ETag", stored.etag)
			}
			hd.Set(replayedHeader, "true")
			w.WriteHeader(stored.status)
			_, _ = w.Write(stored.body)
			return
		case idemMismatch:
			writeProblem(w, r, http.StatusConflict, CodeIdempotencyKeyReuse, "This Idempotency-Key was already used for a different request.")
			return
		case idemInFlight:
			w.Header().Set("Retry-After", "1")
			writeProblem(w, r, http.StatusConflict, CodeStateConflict, "A request with this Idempotency-Key is still running. Retry shortly.")
			return
		case idemFull:
			w.Header().Set("Retry-After", "5")
			writeProblem(w, r, http.StatusServiceUnavailable, CodeNotReady, "The gateway cannot take more state-changing requests right now.")
			return
		}

		done := false
		defer func() {
			if !done {
				g.idem.abandon(id)
			}
		}()
		rc := &recorder{ResponseWriter: w}
		next.ServeHTTP(rc, r)
		done = true
		status := rc.status
		if status == 0 {
			status = http.StatusOK
		}
		if rc.over {
			status = http.StatusInternalServerError // forces "not stored"
		}
		g.idem.finish(id, status, w.Header().Get("Content-Type"), w.Header().Get("ETag"), rc.body.Bytes())
	})
}
