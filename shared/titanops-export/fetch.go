package export

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// ErrResponseTooLarge is returned when a response body exceeds the caller's limit.
var ErrResponseTooLarge = errors.New("response exceeds size limit")

// Fetcher performs bounded, policy-checked HTTP requests for components that read data (Sources and
// Enrichers) rather than send events. It applies the same rules as the sinks: https only unless the
// policy says otherwise, metadata and link-local always refused, address checked at dial time, no
// redirects, no proxy, bounded time and retries, and no credentials or response bodies in errors.
type Fetcher struct {
	snd *sender
}

// NewFetcher builds a Fetcher. Accepts the same Options as the sinks.
func NewFetcher(opts ...Option) *Fetcher {
	return &Fetcher{snd: newSender(opts...)}
}

// FetchResult is the outcome of a successful (2xx) request.
type FetchResult struct {
	Status int
	Body   []byte
}

// Get performs a GET. Retries apply to network errors, 408, 429 and 5xx. The body is read up to
// maxBytes; a larger body returns ErrResponseTooLarge. headers may hold credentials.
func (f *Fetcher) Get(ctx context.Context, rawURL string, headers map[string]string, maxBytes int64) (*FetchResult, error) {
	return f.do(ctx, http.MethodGet, rawURL, headers, nil, maxBytes)
}

// Post performs a POST with a JSON body, with the same rules as Get.
func (f *Fetcher) Post(ctx context.Context, rawURL string, headers map[string]string, body []byte, maxBytes int64) (*FetchResult, error) {
	if len(body) > f.snd.cfg.maxRequestBytes {
		return nil, fmt.Errorf("%w (%d > %d bytes)", ErrPayloadTooLarge, len(body), f.snd.cfg.maxRequestBytes)
	}
	return f.do(ctx, http.MethodPost, rawURL, headers, body, maxBytes)
}

func (f *Fetcher) do(ctx context.Context, method, rawURL string, headers map[string]string, body []byte, maxBytes int64) (*FetchResult, error) {
	s := f.snd
	u, err := validateDestination(rawURL, s.cfg.policy)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = 1 << 20
	}

	var lastErr error
	for attempt := 0; attempt <= s.cfg.maxRetries; attempt++ {
		if attempt > 0 {
			if err := sleep(ctx, backoff(s.cfg.retryBase, attempt)); err != nil {
				return nil, lastErr
			}
		}
		res, retry, err := f.once(ctx, method, u, headers, body, maxBytes)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retry || ctx.Err() != nil {
			return nil, err
		}
	}
	return nil, lastErr
}

func (f *Fetcher) once(ctx context.Context, method string, u *url.URL, headers map[string]string, body []byte, maxBytes int64) (*FetchResult, bool, error) {
	s := f.snd
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, false, fmt.Errorf("building request for %s failed", redactURL(u))
	}
	req.Header.Set("User-Agent", "titanops")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := s.client().Do(req)
	if err != nil {
		return nil, !errors.Is(err, ErrDestinationRejected) && ctx.Err() == nil, sanitizeNetErr(err, u)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, drainLimit))
		retry := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return nil, retry, &HTTPStatusError{Status: resp.StatusCode, Destination: redactURL(u)}
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, ctx.Err() == nil, fmt.Errorf("reading response from %s failed", redactURL(u))
	}
	if int64(len(data)) > maxBytes {
		return nil, false, fmt.Errorf("%w (%d bytes) from %s", ErrResponseTooLarge, maxBytes, redactURL(u))
	}
	return &FetchResult{Status: resp.StatusCode, Body: data}, false, nil
}
