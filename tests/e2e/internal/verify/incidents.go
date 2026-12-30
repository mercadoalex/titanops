package verify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// httpFlags are the flags of the commands that call the gateway.
type httpFlags struct {
	url, ca string
}

func (h *httpFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&h.url, "url", "", "base URL of the gateway, for example http://titanops-gateway:8080")
	fs.StringVar(&h.ca, "http-ca", "", "CA bundle file (PEM) for an https URL (default: system roots)")
}

func (h *httpFlags) client() (*http.Client, error) {
	u, err := url.Parse(h.url)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, usagef("--url must be an http or https URL")
	}
	tr := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	if h.ca != "" {
		pem, err := os.ReadFile(h.ca)
		if err != nil {
			return nil, fmt.Errorf("reading the HTTP CA bundle: %w", errors.Unwrap(err))
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("the HTTP CA bundle has no certificate")
		}
		tr.TLSClientConfig.RootCAs = pool
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}, nil
}

// get returns the status code and the body (at most 4 MiB) of GET base+path. token may be "".
func get(ctx context.Context, c *http.Client, base, path, token string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return 0, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp.StatusCode, b, err
}

// readyCmd polls GET /readyz until it answers 200.
func readyCmd(ctx context.Context, fs *flag.FlagSet, args []string, _ io.Writer) (string, string, error) {
	scenario := scenarioFlag(fs)
	var hf httpFlags
	hf.register(fs)
	timeout := fs.Duration("timeout", 120*time.Second, "total time to wait")
	interval := fs.Duration("interval", 2*time.Second, "time between polls")
	if err := parse(fs, args); err != nil {
		return "", "", err
	}
	hc, err := hf.client()
	if err != nil {
		return *scenario, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	last := "no answer yet"
	for {
		code, _, err := get(ctx, hc, hf.url, "/readyz", "")
		switch {
		case err != nil:
			last = "request failed"
		case code == http.StatusOK:
			return *scenario, "", nil
		default:
			last = fmt.Sprintf("status %d", code)
		}
		if !sleep(ctx, *interval) {
			return *scenario, "", failf("/readyz not ready within %s (%s)", *timeout, last)
		}
	}
}

// v1Incident and v1Action are the fields of the gateway's /v1 answers that the checks use
// (gateway/v1.go). The incident API does not return the subject, the contributing events or
// their trust level, so the checks match by module set and detection time.
type v1Incident struct {
	ID         string    `json:"id"`
	Modules    []string  `json:"modules"`
	Confidence int       `json:"confidence"`
	DetectedAt time.Time `json:"detected_at"`
}

type v1Action struct {
	ID         string    `json:"id"`
	Module     string    `json:"module"`
	ActionType string    `json:"action_type"`
	Time       time.Time `json:"time"`
}

type page[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor"`
}

// listAll reads every page of a collection, up to maxPages.
func listAll[T any](ctx context.Context, c *http.Client, base, path, token string) ([]T, error) {
	const maxPages = 20
	var out []T
	cursor := ""
	for i := 0; i < maxPages; i++ {
		q := "?page_size=100"
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		code, body, err := get(ctx, c, base, path+q, token)
		if err != nil {
			return nil, errors.New("request failed")
		}
		if code != http.StatusOK {
			return nil, &httpStatusError{code: code, path: path}
		}
		var p page[T]
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, fmt.Errorf("%s: the answer is not the expected JSON", path)
		}
		out = append(out, p.Items...)
		if p.NextCursor == "" {
			return out, nil
		}
		cursor = p.NextCursor
	}
	return nil, fmt.Errorf("%s has more than %d pages", path, maxPages)
}

type httpStatusError struct {
	code int
	path string
}

func (e *httpStatusError) Error() string { return fmt.Sprintf("GET %s answered %d", e.path, e.code) }

// permanent says that polling again will not help: the token is wrong or not allowed.
func (e *httpStatusError) permanent() bool {
	return e.code == http.StatusUnauthorized || e.code == http.StatusForbidden
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func sortedCopy(s []string) []string {
	c := append([]string(nil), s...)
	sort.Strings(c)
	return c
}

// incidentsCmd checks the gateway's incident list. Without --want-none it waits for an
// incident whose module set is exactly --modules. With --want-none it watches for the
// --observe window and requires no incident and no action since --detected-after.
func incidentsCmd(ctx context.Context, fs *flag.FlagSet, args []string, _ io.Writer) (string, string, error) {
	scenario := scenarioFlag(fs)
	var hf httpFlags
	hf.register(fs)
	tokenFile := fs.String("token-file", "", "file with the bearer token (needs the incidents:read scope, and actions:read for --want-none)")
	modules := fs.String("modules", "", "comma separated modules that the incident must have, exactly")
	spoof := fs.String("claimed-module", "", "module that a sender claimed in event bodies; it must not appear in any incident")
	wantNone := fs.Bool("want-none", false, "expect no incident and no action instead")
	after := fs.String("detected-after", "", "only count incidents and actions at or after this time (RFC 3339); required with --want-none")
	timeout := fs.Duration("timeout", 120*time.Second, "total time to wait for the incident")
	observe := fs.Duration("observe", 60*time.Second, "how long --want-none watches")
	interval := fs.Duration("interval", 2*time.Second, "time between polls")
	if err := parse(fs, args); err != nil {
		return "", "", err
	}
	name := *scenario
	if hf.url == "" || *tokenFile == "" {
		return name, "", usagef("--url and --token-file are required")
	}
	var cutoff time.Time
	if *after != "" {
		t, err := time.Parse(time.RFC3339, *after)
		if err != nil {
			return name, "", usagef("--detected-after is not an RFC 3339 time")
		}
		cutoff = t
	}
	want := splitList(*modules)
	if *wantNone {
		if cutoff.IsZero() {
			return name, "", usagef("--want-none needs --detected-after, otherwise older incidents fail the run")
		}
	} else if len(want) == 0 {
		return name, "", usagef("--modules is required unless --want-none is set")
	}
	hc, err := hf.client()
	if err != nil {
		return name, "", err
	}
	token, err := readSecretFile(*tokenFile)
	if err != nil {
		return name, "", failf("%v", err)
	}

	if *wantNone {
		detail, err := observeNone(ctx, hc, hf.url, token, cutoff, *observe, *interval)
		return name, detail, err
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	last := "no incident yet"
	for {
		incs, err := listAll[v1Incident](ctx, hc, hf.url, "/v1/incidents", token)
		var he *httpStatusError
		switch {
		case errors.As(err, &he) && he.permanent():
			return name, "", failf("%v: the token is not accepted or lacks the scope", he)
		case err != nil:
			last = err.Error()
		default:
			var seen [][]string
			for _, in := range incs {
				if !cutoff.IsZero() && in.DetectedAt.Before(cutoff) {
					continue
				}
				if *spoof != "" && slices.Contains(in.Modules, *spoof) {
					return name, "", failf("incident %s has the claimed module %q: a sender's claim reached the engine", in.ID, *spoof)
				}
				if slices.Equal(sortedCopy(in.Modules), want) {
					return name, fmt.Sprintf("incident %s modules=%s confidence=%d", in.ID, strings.Join(want, ","), in.Confidence), nil
				}
				seen = append(seen, sortedCopy(in.Modules))
			}
			last = fmt.Sprintf("no incident with exactly modules %v; incidents seen since the cutoff: %v", want, seen)
		}
		if !sleep(ctx, *interval) {
			return name, "", failf("timed out after %s: %s", *timeout, last)
		}
	}
}

// observeNone watches for the whole window: any incident or action since cutoff fails it.
// A listing error also fails it, so that an unreachable gateway cannot look like silence.
func observeNone(ctx context.Context, hc *http.Client, base, token string, cutoff time.Time, observe, interval time.Duration) (string, error) {
	deadline := time.Now().Add(observe)
	polls := 0
	for {
		incs, err := listAll[v1Incident](ctx, hc, base, "/v1/incidents", token)
		if err != nil {
			return "", failf("cannot read incidents: %v", err)
		}
		for _, in := range incs {
			if !in.DetectedAt.Before(cutoff) {
				return "", failf("incident %s exists (modules %v) but none was expected", in.ID, sortedCopy(in.Modules))
			}
		}
		acts, err := listAll[v1Action](ctx, hc, base, "/v1/actions", token)
		if err != nil {
			return "", failf("cannot read actions: %v", err)
		}
		for _, a := range acts {
			if !a.Time.Before(cutoff) {
				return "", failf("action %s (%s by %s) exists but none was expected", a.ID, a.ActionType, a.Module)
			}
		}
		polls++
		if time.Now().Add(interval).After(deadline) {
			return fmt.Sprintf("no incident and no action for %s (%d polls)", observe, polls), nil
		}
		if !sleep(ctx, interval) {
			return "", failf("interrupted while observing")
		}
	}
}
