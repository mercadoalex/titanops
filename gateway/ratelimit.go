package gateway

import (
	"container/list"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Environment variables read by LimitsFromEnv. A value of 0 disables that limit.
const (
	EnvRateIPRPS         = "TITANOPS_GATEWAY_RATE_IP_RPS"         // requests/s per client IP (default 20)
	EnvRateIPBurst       = "TITANOPS_GATEWAY_RATE_IP_BURST"       // burst per client IP (default 40)
	EnvRateIdentityRPS   = "TITANOPS_GATEWAY_RATE_IDENTITY_RPS"   // requests/s per authenticated identity (default 10)
	EnvRateIdentityBurst = "TITANOPS_GATEWAY_RATE_IDENTITY_BURST" // default 20
	EnvRateFailPerMin    = "TITANOPS_GATEWAY_RATE_FAIL_PER_MIN"   // failed auth attempts/min per client IP (default 5)
	EnvRateFailBurst     = "TITANOPS_GATEWAY_RATE_FAIL_BURST"     // default 5
	EnvRateMaxKeys       = "TITANOPS_GATEWAY_RATE_MAX_KEYS"       // max tracked keys per limiter (default 10000)
	// EnvTrustedProxies is a comma separated list of CIDRs or IPs whose X-Forwarded-For
	// header is honoured. Empty (default): the header is ignored and the TCP peer is used.
	EnvTrustedProxies = "TITANOPS_GATEWAY_TRUSTED_PROXIES"
)

// Limits configures rate limiting and client IP resolution.
type Limits struct {
	IPRPS, IPBurst             float64
	IdentityRPS, IdentityBurst float64
	FailPerMin, FailBurst      float64
	MaxKeys                    int
	TrustedProxies             []*net.IPNet
}

// DefaultLimits returns the safe defaults.
func DefaultLimits() Limits {
	return Limits{IPRPS: 20, IPBurst: 40, IdentityRPS: 10, IdentityBurst: 20, FailPerMin: 5, FailBurst: 5, MaxKeys: 10000}
}

// LimitsFromEnv builds Limits from the environment, starting from DefaultLimits.
func LimitsFromEnv(getenv func(string) string) (Limits, error) {
	l := DefaultLimits()
	for _, f := range []struct {
		name string
		dst  *float64
	}{
		{EnvRateIPRPS, &l.IPRPS}, {EnvRateIPBurst, &l.IPBurst},
		{EnvRateIdentityRPS, &l.IdentityRPS}, {EnvRateIdentityBurst, &l.IdentityBurst},
		{EnvRateFailPerMin, &l.FailPerMin}, {EnvRateFailBurst, &l.FailBurst},
	} {
		if v := strings.TrimSpace(getenv(f.name)); v != "" {
			n, err := strconv.ParseFloat(v, 64)
			if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				return l, fmt.Errorf("%s must be a number >= 0, got %q", f.name, v)
			}
			*f.dst = n
		}
	}
	if v := strings.TrimSpace(getenv(EnvRateMaxKeys)); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return l, fmt.Errorf("%s must be an integer >= 1, got %q", EnvRateMaxKeys, v)
		}
		l.MaxKeys = n
	}
	for _, p := range strings.Split(getenv(EnvTrustedProxies), ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !strings.Contains(p, "/") {
			ip := net.ParseIP(p)
			if ip == nil {
				return l, fmt.Errorf("%s: invalid address %q", EnvTrustedProxies, p)
			}
			if ip.To4() != nil {
				p += "/32"
			} else {
				p += "/128"
			}
		}
		_, n, err := net.ParseCIDR(p)
		if err != nil {
			return l, fmt.Errorf("%s: invalid CIDR %q", EnvTrustedProxies, p)
		}
		l.TrustedProxies = append(l.TrustedProxies, n)
	}
	return l, nil
}

// bucketLimiter is a token-bucket limiter keyed by string with a bounded key set.
// When the set is full the least recently used key is evicted, so memory never
// exceeds maxKeys entries no matter how many distinct keys an attacker sends.
type bucketLimiter struct {
	mu      sync.Mutex
	rate    float64 // tokens per second
	burst   float64
	maxKeys int
	now     func() time.Time
	items   map[string]*list.Element
	order   *list.List // front = most recently used
}

type bucket struct {
	key    string
	tokens float64
	last   time.Time
}

// newBucketLimiter returns nil when rate or burst is 0 (limit disabled).
func newBucketLimiter(rate, burst float64, maxKeys int, now func() time.Time) *bucketLimiter {
	if rate <= 0 || burst <= 0 {
		return nil
	}
	if maxKeys < 1 {
		maxKeys = 10000
	}
	if now == nil {
		now = time.Now
	}
	return &bucketLimiter{rate: rate, burst: math.Max(burst, 1), maxKeys: maxKeys, now: now,
		items: make(map[string]*list.Element), order: list.New()}
}

func (l *bucketLimiter) get(key string, now time.Time) *bucket {
	if el, ok := l.items[key]; ok {
		b := el.Value.(*bucket)
		b.tokens = math.Min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
		b.last = now
		l.order.MoveToFront(el)
		return b
	}
	if len(l.items) >= l.maxKeys {
		if back := l.order.Back(); back != nil {
			delete(l.items, back.Value.(*bucket).key)
			l.order.Remove(back)
		}
	}
	b := &bucket{key: key, tokens: l.burst, last: now}
	l.items[key] = l.order.PushFront(b)
	return b
}

// take consumes one token. It reports whether it was available and, if not, how long
// until one is.
func (l *bucketLimiter) take(key string) (bool, time.Duration) {
	ok, wait, _ := l.takeInfo(key)
	return ok, wait
}

// quota is the state of a bucket right after a take, for the RateLimit-* headers.
type quota struct {
	Limit     int // bucket capacity (burst)
	Remaining int // whole tokens left
	Reset     int // seconds until the bucket is full again
}

// takeInfo is take that also returns the quota after the call. It returns a zero quota
// for a disabled limiter.
func (l *bucketLimiter) takeInfo(key string) (bool, time.Duration, quota) {
	if l == nil {
		return true, 0, quota{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.get(key, l.now())
	ok, wait := false, time.Duration(0)
	if b.tokens >= 1 {
		b.tokens--
		ok = true
	} else {
		wait = l.wait(b)
	}
	q := quota{
		Limit:     int(l.burst),
		Remaining: int(math.Floor(b.tokens)),
		Reset:     int(math.Ceil((l.burst - b.tokens) / l.rate)),
	}
	return ok, wait, q
}

// peek reports whether a token is available without consuming it.
func (l *bucketLimiter) peek(key string) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.get(key, l.now())
	if b.tokens >= 1 {
		return true, 0
	}
	return false, l.wait(b)
}

func (l *bucketLimiter) wait(b *bucket) time.Duration {
	return time.Duration(math.Ceil((1-b.tokens)/l.rate*1000)) * time.Millisecond
}

func (l *bucketLimiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

// rateLimiter groups the three limiters used by the authentication middleware.
type rateLimiter struct {
	ip, identity, fail *bucketLimiter
	trusted            []*net.IPNet
}

func newRateLimiter(l Limits, now func() time.Time) *rateLimiter {
	return &rateLimiter{
		ip:       newBucketLimiter(l.IPRPS, l.IPBurst, l.MaxKeys, now),
		identity: newBucketLimiter(l.IdentityRPS, l.IdentityBurst, l.MaxKeys, now),
		fail:     newBucketLimiter(l.FailPerMin/60, l.FailBurst, l.MaxKeys, now),
		trusted:  l.TrustedProxies,
	}
}

// SetLimits enables rate limiting and trusted proxy handling on the Authenticator.
// Without it no limit applies (library default); the gateway binary always sets it.
func (a *Authenticator) SetLimits(l Limits) { a.rl = newRateLimiter(l, nil) }

func (rl *rateLimiter) isTrusted(ip net.IP) bool {
	for _, n := range rl.trusted {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// clientIP returns the caller's IP. X-Forwarded-For is only read when the TCP peer is a
// configured trusted proxy; then the right-most entry that is not itself a trusted
// proxy is used, so a client cannot spoof its address by prepending entries.
func (rl *rateLimiter) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer := net.ParseIP(host)
	if rl == nil || len(rl.trusted) == 0 || peer == nil || !rl.isTrusted(peer) {
		return host
	}
	parts := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		ip := net.ParseIP(strings.TrimSpace(parts[i]))
		if ip == nil {
			return host // malformed header: fall back to the peer
		}
		if !rl.isTrusted(ip) {
			return ip.String()
		}
	}
	return host
}

// setRetryAfter sets Retry-After to wait, rounded up to whole seconds, at least 1.
func setRetryAfter(w http.ResponseWriter, wait time.Duration) {
	secs := int(math.Ceil(wait.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
}

func tooMany(w http.ResponseWriter, wait time.Duration) {
	setRetryAfter(w, wait)
	http.Error(w, "too many requests", http.StatusTooManyRequests)
}

// setRateLimitHeaders sets RateLimit-Limit, RateLimit-Remaining and RateLimit-Reset
// (the older draft-ietf-httpapi-ratelimit-headers names, docs/api-standard.md section 10).
// Limit is the capacity of the per-identity token bucket, Remaining the whole tokens left
// after this request, Reset the seconds until the bucket is full again.
func setRateLimitHeaders(w http.ResponseWriter, q quota) {
	if q.Limit == 0 {
		return
	}
	h := w.Header()
	h.Set("RateLimit-Limit", strconv.Itoa(q.Limit))
	h.Set("RateLimit-Remaining", strconv.Itoa(q.Remaining))
	h.Set("RateLimit-Reset", strconv.Itoa(q.Reset))
}
