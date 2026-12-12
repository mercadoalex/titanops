package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Pagination limits (docs/api-standard.md section 6).
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
	maxCursorLen    = 512
	// cursorLifetime is how long a cursor stays valid after the page that carried it.
	cursorLifetime = 24 * time.Hour
	// MinCursorKeyBytes is the shortest HMAC key the gateway accepts.
	MinCursorKeyBytes = 32
	// EnvCursorKey names the environment variable that holds the cursor signing key. The
	// chart sets it from a Secret. Without a valid key the paginated /v1 routes answer 503.
	EnvCursorKey = "TITANOPS_GATEWAY_CURSOR_KEY"
)

// errInvalidCursor is the one error the cursor codec returns. The caller must not tell
// a client why a cursor was refused (bad signature, other filters, expired).
var errInvalidCursor = errors.New("invalid cursor")

// cursorPayload is what the signature covers. It holds the position of the last item of a
// page: its sort key and id. Filter binds the cursor to the route, the filters and the sort.
type cursorPayload struct {
	V      int    `json:"v"`
	Filter string `json:"f"`
	Key    int64  `json:"k"`
	ID     string `json:"i"`
	Expiry int64  `json:"e"` // Unix seconds
}

// cursorCodec signs and verifies cursors with HMAC-SHA256.
type cursorCodec struct {
	key []byte
	now func() time.Time
	// The two flags exist so that tests can build a codec with one guard removed and
	// prove that the cursor checks notice. Production code never sets them.
	skipMAC    bool
	skipFilter bool
}

// Reasons ValidateCursorKey refuses a key. The messages name the rule and never contain
// a byte of the key.
var (
	ErrCursorKeyUnset    = errors.New("cursor key is not set")
	ErrCursorKeyTooShort = errors.New("cursor key is too short")
	ErrCursorKeyWeak     = errors.New("cursor key is too weak")
)

const (
	minCursorKeyDistinct = 16
	// minCursorKeyEntropy is the Shannon entropy floor in bits per byte. Random 32 byte keys
	// in raw, hex and base64 form sit well above it (about 3.7 to 4.9), so it never refuses
	// one. It only refuses keys whose bytes are heavily skewed.
	minCursorKeyEntropy = 2.5
)

// weakKeyPlaceholders are values that show up as sample or default keys. A key that is one
// of them, repeated, is refused. Compared in lower case.
var weakKeyPlaceholders = []string{
	"changeme", "change-me", "password", "secret", "example", "placeholder", "test",
	"dummy", "todo", "xxxx", "0000", "1234", "abcd", "qwerty",
}

// ValidateCursorKey reports why key cannot sign cursors, or nil. It is a sanity check
// against obviously weak keys. It is not proof of entropy: a readable key such as
// "abcdefghijklmnopqrstuvwxyz012345" passes. It checks the length (MinCursorKeyBytes), then
// the weak patterns: a single repeated byte, a short repeating pattern (period of 4 or
// less), a placeholder such as "changeme" repeated, fewer than 16 distinct byte values and
// a Shannon entropy under 2.5 bits per byte. A key that is valid hex is measured after
// decoding too, so a random 32 byte key passes in raw, hex and base64 form. The returned error
// is one of ErrCursorKeyUnset, ErrCursorKeyTooShort and ErrCursorKeyWeak, wrapped with
// the rule. It never echoes the key.
func ValidateCursorKey(key []byte) error {
	if len(key) == 0 {
		return ErrCursorKeyUnset
	}
	if len(key) < MinCursorKeyBytes {
		return fmt.Errorf("%w: need at least %d bytes", ErrCursorKeyTooShort, MinCursorKeyBytes)
	}
	if hasPeriod(key, 4) {
		return fmt.Errorf("%w: a single byte or a pattern of at most 4 bytes repeats", ErrCursorKeyWeak)
	}
	lower := strings.ToLower(string(key))
	for _, p := range weakKeyPlaceholders {
		if isRepetition(lower, p) {
			return fmt.Errorf("%w: it is a common placeholder repeated", ErrCursorKeyWeak)
		}
	}
	distinct := distinctBytes(key)
	if dec, err := hex.DecodeString(string(key)); err == nil {
		if n := distinctBytes(dec); n > distinct {
			distinct = n
		}
	}
	if distinct < minCursorKeyDistinct {
		return fmt.Errorf("%w: fewer than %d distinct byte values", ErrCursorKeyWeak, minCursorKeyDistinct)
	}
	ent := shannonEntropy(key)
	if dec, err := hex.DecodeString(string(key)); err == nil {
		ent = max(ent, shannonEntropy(dec))
	}
	if ent < minCursorKeyEntropy {
		return fmt.Errorf("%w: fewer than %.1f bits of entropy per byte", ErrCursorKeyWeak, minCursorKeyEntropy)
	}
	return nil
}

// shannonEntropy returns the Shannon entropy of b in bits per byte.
func shannonEntropy(b []byte) float64 {
	if len(b) == 0 {
		return 0
	}
	var count [256]int
	for _, c := range b {
		count[c]++
	}
	h := 0.0
	for _, n := range count {
		if n > 0 {
			p := float64(n) / float64(len(b))
			h -= p * math.Log2(p)
		}
	}
	return h
}

func distinctBytes(b []byte) int {
	var seen [256]bool
	n := 0
	for _, c := range b {
		if !seen[c] {
			seen[c] = true
			n++
		}
	}
	return n
}

// hasPeriod reports whether b repeats with some period of at most max bytes.
func hasPeriod(b []byte, max int) bool {
	for p := 1; p <= max; p++ {
		ok := true
		for i := p; i < len(b); i++ {
			if b[i] != b[i-p] {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// isRepetition reports whether s is p repeated, the last copy possibly cut short.
func isRepetition(s, p string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != p[i%len(p)] {
			return false
		}
	}
	return true
}

// newCursorCodec returns a codec for key, or nil when ValidateCursorKey refuses it.
func newCursorCodec(key []byte) *cursorCodec {
	if ValidateCursorKey(key) != nil && !allowWeakCursorKeyForTest {
		return nil
	}
	return &cursorCodec{key: append([]byte(nil), key...), now: time.Now}
}

// allowWeakCursorKeyForTest is a test-only switch that disables the entropy check so a
// test can prove the check bites. Production never sets it. It is read by tests that run
// sequentially.
var allowWeakCursorKeyForTest bool

// cursorCodecFromEnv reads EnvCursorKey. It returns nil when the variable is unset, too
// short or too weak.
func cursorCodecFromEnv(getenv func(string) string) *cursorCodec {
	return newCursorCodec([]byte(getenv(EnvCursorKey)))
}

func (c *cursorCodec) mac(payload []byte) []byte {
	m := hmac.New(sha256.New, c.key)
	m.Write(payload)
	return m.Sum(nil)
}

// encode returns the opaque cursor for the position (key, id) under filter.
func (c *cursorCodec) encode(filter string, key int64, id string) string {
	raw, _ := json.Marshal(cursorPayload{V: 1, Filter: filter, Key: key, ID: id, Expiry: c.now().Add(cursorLifetime).Unix()})
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(c.mac(raw))
}

// decode verifies a cursor and returns its position. Every failure is errInvalidCursor.
func (c *cursorCodec) decode(s, filter string) (key int64, id string, err error) {
	if len(s) == 0 || len(s) > maxCursorLen {
		return 0, "", errInvalidCursor
	}
	body, sig, ok := strings.Cut(s, ".")
	if !ok {
		return 0, "", errInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return 0, "", errInvalidCursor
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil {
		return 0, "", errInvalidCursor
	}
	if !c.skipMAC && !hmac.Equal(got, c.mac(raw)) {
		return 0, "", errInvalidCursor
	}
	var p cursorPayload
	if err := json.Unmarshal(raw, &p); err != nil || p.V != 1 {
		return 0, "", errInvalidCursor
	}
	if !c.skipFilter && !hmac.Equal([]byte(p.Filter), []byte(filter)) {
		return 0, "", errInvalidCursor
	}
	if c.now().Unix() > p.Expiry {
		return 0, "", errInvalidCursor
	}
	return p.Key, p.ID, nil
}

// filterHash identifies a list request apart from its position: the route, the sort and
// every filter, but not page_size and cursor. Repeated values are an any-of set, so
// their order does not matter.
func filterHash(route string, q url.Values) string {
	names := make([]string, 0, len(q))
	for k := range q {
		if k == "page_size" || k == "cursor" {
			continue
		}
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(route)
	for _, k := range names {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		b.WriteString("\n")
		b.WriteString(url.QueryEscape(k))
		for _, v := range vals {
			b.WriteString("=")
			b.WriteString(url.QueryEscape(v))
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:16])
}

// SetCursorKey sets the cursor signing key. A key that ValidateCursorKey refuses is
// not used and the paginated routes keep answering 503. It reports whether the key was accepted.
func (g *Gateway) SetCursorKey(key []byte) bool {
	g.cursors = newCursorCodec(key)
	g.cursorKeyErr = ValidateCursorKey(key)
	return g.cursors != nil
}

// CursorKeyProblem returns why the key in EnvCursorKey was refused at startup, or nil when
// the gateway has a usable key. Check it with errors.Is against ErrCursorKeyUnset,
// ErrCursorKeyTooShort and ErrCursorKeyWeak. The error never contains the key.
func (g *Gateway) CursorKeyProblem() error {
	if g.cursors != nil {
		return nil
	}
	return g.cursorKeyErr
}

// CursorKeyConfigured reports whether the paginated /v1 routes can serve.
func (g *Gateway) CursorKeyConfigured() bool { return g.cursors != nil }

// pageItem is the position of one item in a sorted collection.
type pageItem struct {
	Key int64
	ID  string
}

// pageParams is the validated pagination input of a list request.
type pageParams struct {
	size   int
	cursor string
}

// pageParams reads page_size and cursor. Out of range is a 400, never a clamp.
func (q *query) pageParams() pageParams {
	p := pageParams{size: DefaultPageSize}
	if n, ok := q.intRange("page_size", 1, MaxPageSize); ok {
		p.size = n
	}
	if s, ok := q.single("cursor"); ok {
		if len(s) > maxCursorLen {
			q.fail("cursor", "invalid_value", "is too long")
		} else {
			p.cursor = s
		}
	}
	return p
}

// pageWindow returns the half-open range [start, end) of items to serve and the cursor of
// the next page ("" on the last page). items must already be in the final order: the sort
// key in the direction asked for, ties by id ascending. A bad cursor writes a 400 and
// returns ok false.
func (g *Gateway) pageWindow(w http.ResponseWriter, r *http.Request, route string, desc bool, p pageParams, items []pageItem) (start, end int, next string, ok bool) {
	fh := filterHash(route, r.URL.Query())
	if p.cursor != "" {
		key, id, err := g.cursors.decode(p.cursor, fh)
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, CodeInvalidCursor, "The cursor is not valid. Start again without a cursor.")
			return 0, 0, "", false
		}
		start = sort.Search(len(items), func(i int) bool { return afterPosition(items[i], key, id, desc) })
	}
	end = start + p.size
	if end >= len(items) {
		return start, len(items), "", true
	}
	last := items[end-1]
	return start, end, g.cursors.encode(fh, last.Key, last.ID), true
}

// afterPosition reports whether it sorts strictly after (key, id).
func afterPosition(it pageItem, key int64, id string, desc bool) bool {
	if it.Key == key {
		return it.ID > id
	}
	if desc {
		return it.Key < key
	}
	return it.Key > key
}

// cursorsOrProblem answers 503 when no cursor key is configured. Paginated routes fail
// closed: they do not serve unsigned or unpaged lists.
func (g *Gateway) cursorsOrProblem(w http.ResponseWriter, r *http.Request) bool {
	if g.cursors != nil {
		return true
	}
	w.Header().Set("Retry-After", "30")
	writeProblem(w, r, http.StatusServiceUnavailable, CodePaginationUnavailable, "Pagination is not configured on this gateway.")
	return false
}
