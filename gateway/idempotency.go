package gateway

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Idempotency limits (docs/api-standard.md section 7). The store is in memory: keys are
// lost on restart and are not shared across replicas until the durable store of F3.6.
const (
	idempotencyTTL        = 24 * time.Hour
	idempotencyMaxEntries = 10000
	// idempotencyMaxPerIdentity is the most keys one identity can hold. It keeps a single
	// caller from filling the global cap. At the quota the identity's own oldest finished
	// key is evicted (its replay protection ends early, nobody else's does). When all of
	// its keys are still in flight the request gets a 429.
	idempotencyMaxPerIdentity = 1000
	// idempotencyMaxBody is the largest response the store keeps. A larger response is
	// served but not stored, so a retry runs the operation again.
	idempotencyMaxBody = 64 << 10
	idempotencyHeader  = "Idempotency-Key"
	replayedHeader     = "Idempotent-Replayed"
	// originalRequestIDHeader carries the X-Request-Id of the first response on a replay.
	originalRequestIDHeader = "X-Original-Request-Id"
)

var idempotencyKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)

// idemEntry is one key. A UUID is within the key alphabet, so one pattern covers both forms.
type idemEntry struct {
	id          string // identity + NUL + key
	identity    string
	requestID   string // X-Request-Id of the first response
	fingerprint [sha256.Size]byte
	inFlight    bool
	status      int
	contentType string
	etag        string
	body        []byte
	expires     time.Time
	elem        *list.Element // position in the global order
	identElem   *list.Element // position in the identity's order
}

// identState tracks the keys of one identity, oldest first.
type identState struct {
	order *list.List
}

// idempotencyStore remembers the response of state-changing requests. Memory is bounded
// twice: by maxEntries overall and by maxPerIdentity for each identity. Entries older
// than the TTL are dropped first.
//
// Eviction rules, which end the replay protection of the evicted key early:
//   - An identity at its quota loses its own oldest finished key. It never costs another
//     identity a key. If all its keys are in flight the request is refused (idemQuota, 429).
//   - When the store is full and the identity is under its quota, the oldest finished key
//     of the identity that holds the most keys is evicted, but only if that identity holds
//     more keys than the requester (or is the requester). Otherwise idemFull (503).
type idempotencyStore struct {
	mu             sync.Mutex
	entries        map[string]*idemEntry
	order          *list.List // oldest first
	idents         map[string]*identState
	maxEntries     int
	maxPerIdentity int
	ttl            time.Duration
	now            func() time.Time

	quotaEvictions    uint64 // own key evicted because the identity was at its quota
	capacityEvictions uint64 // key evicted because the store was full
	quotaRejections   uint64 // requests answered 429

	// skipQuota disables the per-identity quota. Test-only, to prove the guard bites.
	skipQuota bool
	// skipRequestIDRewrite replays problem bodies with the original request_id. Test-only.
	skipRequestIDRewrite bool
}

func newIdempotencyStore(maxEntries int, ttl time.Duration) *idempotencyStore {
	return &idempotencyStore{
		entries: map[string]*idemEntry{}, order: list.New(), idents: map[string]*identState{},
		maxEntries: maxEntries, maxPerIdentity: idempotencyMaxPerIdentity, ttl: ttl, now: time.Now,
	}
}

// idemCounters is a snapshot of the eviction and rejection counters.
type idemCounters struct {
	QuotaEvictions, CapacityEvictions, QuotaRejections uint64
}

func (s *idempotencyStore) counters() idemCounters {
	s.mu.Lock()
	defer s.mu.Unlock()
	return idemCounters{s.quotaEvictions, s.capacityEvictions, s.quotaRejections}
}

func (s *idempotencyStore) identityLen(identity string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, ok := s.idents[identity]; ok {
		return st.order.Len()
	}
	return 0
}

type idemResult int

const (
	idemStarted  idemResult = iota // the caller runs the operation
	idemReplay                     // the stored response is returned
	idemMismatch                   // same key, different request
	idemInFlight                   // same key, first request still running
	idemFull                       // no room and nothing to evict
	idemQuota                      // the identity is at its quota and all its keys are in flight
)

func (s *idempotencyStore) remove(e *idemEntry) {
	s.order.Remove(e.elem)
	delete(s.entries, e.id)
	if st, ok := s.idents[e.identity]; ok {
		st.order.Remove(e.identElem)
		if st.order.Len() == 0 {
			delete(s.idents, e.identity)
		}
	}
}

// oldestFinished returns the identity's oldest key that is not in flight, or nil.
func (st *identState) oldestFinished() *idemEntry {
	for el := st.order.Front(); el != nil; el = el.Next() {
		if e := el.Value.(*idemEntry); !e.inFlight {
			return e
		}
	}
	return nil
}

// splitID returns the identity part of an id built as identity + NUL + key.
func splitID(id string) string {
	identity, _, _ := strings.Cut(id, "\x00")
	return identity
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
	identity := splitID(id)
	st := s.idents[identity]
	if !s.skipQuota {
		for st != nil && st.order.Len() >= s.maxPerIdentity {
			victim := st.oldestFinished()
			if victim == nil {
				s.quotaRejections++
				return idemQuota, idemEntry{}
			}
			s.remove(victim)
			s.quotaEvictions++
			st = s.idents[identity]
		}
	}
	for len(s.entries) >= s.maxEntries {
		own := 0
		if st != nil {
			own = st.order.Len()
		}
		// The victim comes from the identity with the most keys that has a finished one.
		// It must hold more keys than the requester, or be the requester.
		var victim *idemEntry
		best := -1
		for name, other := range s.idents {
			n := other.order.Len()
			if n > best && (name == identity || n > own) {
				if v := other.oldestFinished(); v != nil {
					victim, best = v, n
				}
			}
		}
		if victim == nil {
			return idemFull, idemEntry{}
		}
		s.remove(victim)
		s.capacityEvictions++
		st = s.idents[identity]
	}
	if st == nil {
		st = &identState{order: list.New()}
		s.idents[identity] = st
	}
	e := &idemEntry{id: id, identity: identity, fingerprint: fp, inFlight: true, expires: now.Add(s.ttl)}
	e.elem = s.order.PushBack(e)
	e.identElem = st.order.PushBack(e)
	s.entries[id] = e
	return idemStarted, idemEntry{}
}

// finish stores the response of a started request, or forgets the key when the response
// is a 5xx or too large to keep, so the client can retry with the same key.
func (s *idempotencyStore) finish(id string, status int, contentType, etag, requestID string, body []byte) {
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
	e.status, e.contentType, e.etag, e.requestID, e.body = status, contentType, etag, requestID, append([]byte(nil), body...)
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
			if stored.requestID != "" {
				hd.Set(originalRequestIDHeader, stored.requestID)
			}
			w.WriteHeader(stored.status)
			_, _ = w.Write(replayBody(stored, w.Header().Get(requestIDHeader), g.idem.skipRequestIDRewrite))
			return
		case idemMismatch:
			writeProblem(w, r, http.StatusConflict, CodeIdempotencyKeyReuse, "This Idempotency-Key was already used for a different request.")
			return
		case idemInFlight:
			w.Header().Set("Retry-After", "1")
			writeProblem(w, r, http.StatusConflict, CodeStateConflict, "A request with this Idempotency-Key is still running. Retry shortly.")
			return
		case idemQuota:
			w.Header().Set("Retry-After", "1")
			writeProblem(w, r, http.StatusTooManyRequests, CodeRateLimited, "Too many Idempotency-Keys are in flight for this identity. Retry shortly.")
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
		g.idem.finish(id, status, w.Header().Get("Content-Type"), w.Header().Get("ETag"), w.Header().Get(requestIDHeader), rc.body.Bytes())
	})
}

// replayBody returns the body to send on a replay. A problem body carries the request_id
// of the first response. The replay is a new request with its own id, so the id is
// replaced (the original stays in X-Original-Request-Id). Other bodies are sent as stored.
func replayBody(stored idemEntry, requestID string, skip bool) []byte {
	if skip || requestID == "" || !strings.HasPrefix(stored.contentType, problemContentType) {
		return stored.body
	}
	var p map[string]json.RawMessage
	if err := json.Unmarshal(stored.body, &p); err != nil {
		return stored.body
	}
	if _, ok := p["request_id"]; !ok {
		return stored.body
	}
	id, err := json.Marshal(requestID)
	if err != nil {
		return stored.body
	}
	p["request_id"] = id
	out, err := json.Marshal(p)
	if err != nil {
		return stored.body
	}
	return append(out, '\n')
}
