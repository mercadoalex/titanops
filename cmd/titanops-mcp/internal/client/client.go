// Package client is a small typed client for the read operations of the TitanOps gateway
// /v1 API. It can only issue GET requests: the only HTTP method in this package is the
// constant Method, and the request builder takes no method argument.
//
// The bearer token is set on the outbound request header and nowhere else. Redirects are
// never followed, so the token cannot leave the configured origin. Bodies are capped.
// Retries are bounded and honor Retry-After only.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"golang.org/x/time/rate"
)

// Limits.
const (
	// MaxRetryAfter is the longest Retry-After the client waits for. A longer one is
	// returned to the caller instead.
	MaxRetryAfter = 5 * time.Second

	defaultRate     = 5.0
	defaultBurst    = 5
	defaultInFlight = 4
	// maxReportedRetryAfter bounds the Retry-After value that is reported.
	maxReportedRetryAfter = time.Hour
)

// Options configures a Client.
type Options struct {
	BaseURL          *url.URL
	Token            string
	UserAgent        string
	Timeout          time.Duration // per attempt
	MaxResponseBytes int64
	MaxRetries       int
	// Transport carries the requests. Nil means a clone of http.DefaultTransport.
	Transport http.RoundTripper
	// RatePerSecond limits outbound calls. 0 means 5. A negative value turns the limit off
	// (tests only). MaxInFlight of 0 means 4.
	RatePerSecond float64
	Burst         int
	MaxInFlight   int
	// Sleep waits between retries. Nil means a timer that honors the context.
	Sleep func(context.Context, time.Duration) error
}

// Meta is what a response says besides its body.
type Meta struct {
	RateLimitRemaining *int
	AuditEvictedTotal  *int64
}

// Client calls the gateway. It is safe for concurrent use.
type Client struct {
	base       *url.URL
	token      string
	userAgent  string
	maxBytes   int64
	maxRetries int
	http       *http.Client
	limiter    *rate.Limiter
	inflight   chan struct{}
	sleep      func(context.Context, time.Duration) error
}

// New builds a client. It refuses a base URL that would send the token in clear text to
// a host that is not a loopback address.
func New(o Options) (*Client, error) {
	if o.BaseURL == nil || o.BaseURL.Host == "" {
		return nil, errors.New("client: base URL is required")
	}
	if o.Token == "" {
		return nil, errors.New("client: token is required")
	}
	switch o.BaseURL.Scheme {
	case "https":
	case "http":
		if !loopback(o.BaseURL.Hostname()) {
			return nil, errors.New("client: http is allowed only for a loopback host")
		}
	default:
		return nil, errors.New("client: unsupported URL scheme")
	}
	if o.MaxResponseBytes <= 0 {
		return nil, errors.New("client: MaxResponseBytes must be positive")
	}
	if o.Timeout <= 0 {
		return nil, errors.New("client: Timeout must be positive")
	}
	if o.MaxRetries < 0 {
		return nil, errors.New("client: MaxRetries must not be negative")
	}
	tr := o.Transport
	if tr == nil {
		tr = http.DefaultTransport.(*http.Transport).Clone()
	}
	ua := o.UserAgent
	if ua == "" {
		ua = "titanops-mcp"
	}
	rps := o.RatePerSecond
	if rps == 0 {
		rps = defaultRate
	}
	lim := rate.Inf
	if rps > 0 {
		lim = rate.Limit(rps)
	}
	burst := o.Burst
	if burst <= 0 {
		burst = defaultBurst
	}
	n := o.MaxInFlight
	if n <= 0 {
		n = defaultInFlight
	}
	sleep := o.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	base := *o.BaseURL
	base.Path, base.RawPath, base.RawQuery, base.Fragment, base.User = "", "", "", "", nil
	return &Client{
		base:       &base,
		token:      o.Token,
		userAgent:  ua,
		maxBytes:   o.MaxResponseBytes,
		maxRetries: o.MaxRetries,
		http: &http.Client{
			Transport: tr,
			Timeout:   o.Timeout,
			// Never follow a redirect: the token must not leave the configured origin.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		limiter:  rate.NewLimiter(lim, burst),
		inflight: make(chan struct{}, n),
		sleep:    sleep,
	}, nil
}

func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// GetInfo calls GET /v1/info.
func (c *Client) GetInfo(ctx context.Context) (PlatformInfo, Meta, error) {
	return get[PlatformInfo](ctx, c, "/v1/info", nil)
}

// ListModuleHealth calls GET /v1/modules/health.
func (c *Client) ListModuleHealth(ctx context.Context) (ModuleHealthList, Meta, error) {
	return get[ModuleHealthList](ctx, c, "/v1/modules/health", nil)
}

// ListIncidents calls GET /v1/incidents.
func (c *Client) ListIncidents(ctx context.Context, q IncidentQuery) (IncidentPage, Meta, error) {
	v, err := q.values()
	if err != nil {
		return IncidentPage{}, Meta{}, err
	}
	return get[IncidentPage](ctx, c, "/v1/incidents", v)
}

// ListActions calls GET /v1/actions.
func (c *Client) ListActions(ctx context.Context, q ActionQuery) (ActionPage, Meta, error) {
	v, err := q.values()
	if err != nil {
		return ActionPage{}, Meta{}, err
	}
	return get[ActionPage](ctx, c, "/v1/actions", v)
}

// GetActionExplanation calls GET /v1/actions/{action_id}/explanation.
func (c *Client) GetActionExplanation(ctx context.Context, actionID string) (ActionExplanation, Meta, error) {
	if err := ValidateActionID(actionID); err != nil {
		return ActionExplanation{}, Meta{}, err
	}
	return get[ActionExplanation](ctx, c, "/v1/actions/"+url.PathEscape(actionID)+"/explanation", nil)
}

// ListAuditEntries calls GET /v1/audit-entries.
func (c *Client) ListAuditEntries(ctx context.Context, q AuditQuery) (AuditEntryPage, Meta, error) {
	v, err := q.values()
	if err != nil {
		return AuditEntryPage{}, Meta{}, err
	}
	return get[AuditEntryPage](ctx, c, "/v1/audit-entries", v)
}

// GetOllinAI calls GET /v1/integrations/ollinai.
func (c *Client) GetOllinAI(ctx context.Context) (OllinAISummary, Meta, error) {
	return get[OllinAISummary](ctx, c, "/v1/integrations/ollinai", nil)
}

// get performs one operation and decodes the body into T.
func get[T any](ctx context.Context, c *Client, path string, q url.Values) (T, Meta, error) {
	var zero T
	body, meta, err := c.do(ctx, path, q)
	if err != nil {
		return zero, meta, err
	}
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		// The error text of the decoder can quote the body, so it is not kept.
		return zero, meta, &APIError{Kind: KindUpstreamError, Status: http.StatusOK, Err: errors.New("response is not the expected JSON")}
	}
	return out, meta, nil
}

// do sends the request with the bounded retry policy and returns the body of a 200.
func (c *Client) do(ctx context.Context, path string, q url.Values) ([]byte, Meta, error) {
	u := *c.base
	u.Path = path
	u.RawQuery = q.Encode()

	for attempt := 0; ; attempt++ {
		body, meta, err := c.once(ctx, u.String())
		if err == nil {
			return body, meta, nil
		}
		var ae *APIError
		if !errors.As(err, &ae) || attempt >= c.maxRetries || !retryable(ae) {
			return nil, meta, err
		}
		wait := jitter(ae.RetryAfter)
		if serr := c.sleep(ctx, wait); serr != nil {
			return nil, meta, c.ctxError(serr)
		}
	}
}

// retryable allows a retry only for 429 and 503 that carry a short Retry-After.
func retryable(e *APIError) bool {
	return (e.Status == http.StatusTooManyRequests || e.Status == http.StatusServiceUnavailable) &&
		e.RetryAfter > 0 && e.RetryAfter <= MaxRetryAfter
}

// jitter adds up to 25 percent to d.
func jitter(d time.Duration) time.Duration {
	return d + time.Duration(rand.Int64N(int64(d)/4+1))
}

func (c *Client) ctxError(err error) *APIError {
	if errors.Is(err, context.DeadlineExceeded) {
		return &APIError{Kind: KindTimeout, Err: err}
	}
	return &APIError{Kind: KindUnavailable, Err: err}
}

// once sends one request. It returns the body of a 200 response.
func (c *Client) once(ctx context.Context, target string) ([]byte, Meta, error) {
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, Meta{}, c.ctxError(err)
	}
	select {
	case c.inflight <- struct{}{}:
		defer func() { <-c.inflight }()
	case <-ctx.Done():
		return nil, Meta{}, c.ctxError(ctx.Err())
	}

	req, err := http.NewRequestWithContext(ctx, Method, target, nil)
	if err != nil {
		return nil, Meta{}, &APIError{Kind: KindUpstreamError, Err: errors.New("cannot build the request")}
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, Meta{}, c.transportError(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()

	meta := metaOf(resp.Header)
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBytes+1))
	if err != nil {
		return nil, meta, c.transportError(ctx, err)
	}
	if int64(len(body)) > c.maxBytes {
		return nil, meta, &APIError{Kind: KindUpstreamError, Status: resp.StatusCode, Err: ErrResponseTooLarge}
	}

	if resp.StatusCode == http.StatusOK {
		if !mediaTypeIs(resp.Header.Get("Content-Type"), "application/json") {
			return nil, meta, &APIError{Kind: KindUpstreamError, Status: resp.StatusCode, Err: errors.New("unexpected content type")}
		}
		return body, meta, nil
	}
	return nil, meta, apiErrorFrom(resp, body)
}

// transportError maps a failure of the HTTP exchange. The text of a net/http error can
// carry the URL, so only the class is kept.
func (c *Client) transportError(ctx context.Context, err error) *APIError {
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		(errors.As(err, &ne) && ne.Timeout()):
		return &APIError{Kind: KindTimeout, Err: context.DeadlineExceeded}
	case errors.Is(err, context.Canceled):
		return &APIError{Kind: KindUnavailable, Err: context.Canceled}
	}
	return &APIError{Kind: KindUnavailable, Err: errors.New("cannot reach the gateway")}
}

func metaOf(h http.Header) Meta {
	var m Meta
	if n, err := strconv.Atoi(strings.TrimSpace(h.Get("RateLimit-Remaining"))); err == nil && n >= 0 {
		m.RateLimitRemaining = &n
	}
	if n, err := strconv.ParseInt(strings.TrimSpace(h.Get("X-Audit-Evicted-Total")), 10, 64); err == nil && n >= 0 {
		m.AuditEvictedTotal = &n
	}
	return m
}

func mediaTypeIs(header string, want ...string) bool {
	mt, _, err := mime.ParseMediaType(header)
	if err != nil {
		return false
	}
	for _, w := range want {
		if mt == w {
			return true
		}
	}
	return false
}

// apiErrorFrom builds the error of a non-200 response.
func apiErrorFrom(resp *http.Response, body []byte) *APIError {
	e := &APIError{Kind: kindForStatus(resp.StatusCode), Status: resp.StatusCode}
	if mediaTypeIs(resp.Header.Get("Content-Type"), "application/problem+json", "application/json") {
		var p problem
		if json.Unmarshal(body, &p) == nil {
			p.apply(e)
		}
	}
	e.RetryAfter = retryAfter(resp.Header)
	if e.Kind == KindRateLimited {
		e.ResetAfter = resetAfter(resp.Header)
	}
	return e
}

// retryAfter reads Retry-After as delta-seconds. A date form is ignored.
func retryAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("Retry-After")))
	if err != nil || n <= 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, maxReportedRetryAfter)
}

// resetAfter reads RateLimit-Reset (seconds until the window resets). It is used for the
// report only: it never triggers a retry, because retryable requires Retry-After.
func resetAfter(h http.Header) time.Duration {
	n, err := strconv.Atoi(strings.TrimSpace(h.Get("RateLimit-Reset")))
	if err != nil || n <= 0 {
		return 0
	}
	return min(time.Duration(n)*time.Second, maxReportedRetryAfter)
}
