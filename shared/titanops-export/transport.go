package export

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultTimeout         = 10 * time.Second
	defaultMaxRetries      = 2 // retries after the first attempt
	maxAllowedRetries      = 5
	defaultRetryBase       = 200 * time.Millisecond
	maxRetryDelay          = 2 * time.Second
	defaultMaxRequestBytes = 1 << 20 // 1 MiB
	drainLimit             = 4 << 10 // response bytes read (and discarded) to reuse the connection
)

// ErrPayloadTooLarge is returned when a formatted event exceeds the request size limit.
var ErrPayloadTooLarge = errors.New("payload exceeds request size limit")

// Option customizes how a backend reaches its destination.
type Option func(*senderConfig)

type senderConfig struct {
	policy          NetworkPolicy
	tlsConfig       *tls.Config
	timeout         time.Duration
	maxRetries      int
	retryBase       time.Duration
	maxRequestBytes int
}

func defaultSenderConfig() senderConfig {
	return senderConfig{
		timeout:         defaultTimeout,
		maxRetries:      defaultMaxRetries,
		retryBase:       defaultRetryBase,
		maxRequestBytes: defaultMaxRequestBytes,
	}
}

// WithNetworkPolicy sets the destination policy. The default is the strict zero value.
func WithNetworkPolicy(p NetworkPolicy) Option { return func(c *senderConfig) { c.policy = p } }

// WithTLSConfig supplies TLS settings (for example a private CA). MinVersion is raised to TLS 1.2
// if lower.
func WithTLSConfig(cfg *tls.Config) Option { return func(c *senderConfig) { c.tlsConfig = cfg } }

// WithTimeout sets the per-request timeout. Values <= 0 or above 10s are clamped to 10s.
func WithTimeout(d time.Duration) Option {
	return func(c *senderConfig) {
		if d > 0 && d <= defaultTimeout {
			c.timeout = d
		}
	}
}

// WithRetry sets the number of retries after the first attempt (0 to 5) and the base delay for
// exponential backoff (capped at 2s).
func WithRetry(retries int, baseDelay time.Duration) Option {
	return func(c *senderConfig) {
		if retries < 0 {
			retries = 0
		}
		if retries > maxAllowedRetries {
			retries = maxAllowedRetries
		}
		c.maxRetries = retries
		if baseDelay > 0 {
			c.retryBase = baseDelay
		}
	}
}

// WithMaxRequestBytes sets the largest request body that will be sent.
func WithMaxRequestBytes(n int) Option {
	return func(c *senderConfig) {
		if n > 0 {
			c.maxRequestBytes = n
		}
	}
}

// sender performs the HTTP POSTs for a backend. Safe for concurrent use.
type sender struct {
	cfg  senderConfig
	once sync.Once
	cli  *http.Client
}

func newSender(opts ...Option) *sender {
	cfg := defaultSenderConfig()
	for _, o := range opts {
		o(&cfg)
	}
	return &sender{cfg: cfg}
}

func (s *sender) client() *http.Client {
	s.once.Do(func() {
		tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if s.cfg.tlsConfig != nil {
			tlsCfg = s.cfg.tlsConfig.Clone()
			if tlsCfg.MinVersion < tls.VersionTLS12 {
				tlsCfg.MinVersion = tls.VersionTLS12
			}
		}
		dialer := &net.Dialer{Timeout: s.cfg.timeout, Control: dialControl(s.cfg.policy)}
		s.cli = &http.Client{
			Timeout: s.cfg.timeout,
			Transport: &http.Transport{
				Proxy:                 nil, // a proxy would resolve names itself and bypass the address check
				DialContext:           dialer.DialContext,
				TLSClientConfig:       tlsCfg,
				TLSHandshakeTimeout:   s.cfg.timeout,
				ResponseHeaderTimeout: s.cfg.timeout,
				MaxIdleConns:          10,
				IdleConnTimeout:       30 * time.Second,
			},
			// Never follow redirects: a 3xx could point at an address the policy forbids.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	})
	return s.cli
}

// post sends body to rawURL. headers may hold secrets; they never appear in returned errors.
func (s *sender) post(ctx context.Context, rawURL string, headers map[string]string, body []byte) error {
	return s.postWith(ctx, rawURL, func() map[string]string { return headers }, body)
}

// postWith is post with headers computed for every attempt, so a signature timestamp is fresh on
// each retry.
func (s *sender) postWith(ctx context.Context, rawURL string, headers func() map[string]string, body []byte) error {
	u, err := validateDestination(rawURL, s.cfg.policy)
	if err != nil {
		return err
	}
	if len(body) > s.cfg.maxRequestBytes {
		return fmt.Errorf("%w (%d > %d bytes)", ErrPayloadTooLarge, len(body), s.cfg.maxRequestBytes)
	}

	var lastErr error
	for attempt := 0; attempt <= s.cfg.maxRetries; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, backoff(s.cfg.retryBase, attempt)); err != nil {
				return lastErr
			}
		}
		retry, err := s.once1(ctx, u, headers(), body)
		if err == nil {
			return nil
		}
		lastErr = err
		if !retry || ctx.Err() != nil {
			return err
		}
	}
	return lastErr
}

// once1 performs a single attempt and reports whether a retry is worthwhile.
func (s *sender) once1(ctx context.Context, u *url.URL, headers map[string]string, body []byte) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return false, fmt.Errorf("building request for %s failed", redactURL(u))
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "titanops-export")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := s.client().Do(req)
	if err != nil {
		return !errors.Is(err, ErrDestinationRejected) && ctx.Err() == nil, sanitizeNetErr(err, u)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainLimit))

	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return false, nil
	case resp.StatusCode == http.StatusRequestTimeout, resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode >= 500:
		return true, &HTTPStatusError{Status: resp.StatusCode, Destination: redactURL(u)}
	default:
		// 3xx (redirects are not followed) and 4xx will not improve on retry.
		return false, &HTTPStatusError{Status: resp.StatusCode, Destination: redactURL(u)}
	}
}

// HTTPStatusError is a non-2xx response. The response body is deliberately not included.
type HTTPStatusError struct {
	Status      int
	Destination string
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("HTTP %d from %s", e.Status, e.Destination)
}

// sanitizeNetErr drops the URL that net/http embeds in errors (it may carry a query string).
func sanitizeNetErr(err error, u *url.URL) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	if errors.Is(err, ErrDestinationRejected) {
		return err
	}
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return fmt.Errorf("request to %s failed: %s", redactURL(u), strings.TrimSpace(msg))
}

func backoff(base time.Duration, attempt int) time.Duration {
	d := base
	for i := 1; i < attempt && d < maxRetryDelay; i++ {
		d *= 2
	}
	if d > maxRetryDelay {
		d = maxRetryDelay
	}
	return d
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// withDefaultPath sets defaultPath when the URL has no path; a URL that already has a path is used as given.
func withDefaultPath(raw, defaultPath string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = defaultPath
	}
	return u.String()
}
