package export

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestFetcherGetReturnsBodyAndSendsHeaders(t *testing.T) {
	srv := newTestSink(t)
	srv.respBody = `{"ok":true}`
	f := NewFetcher(srv.options()...)
	res, err := f.Get(context.Background(), srv.URL+"/q?x=1", map[string]string{"Authorization": "Bearer tok"}, 1024)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != 200 || string(res.Body) != `{"ok":true}` {
		t.Fatalf("unexpected result %+v", res)
	}
	r := srv.requests()[0]
	if r.Method != http.MethodGet || r.Path != "/q" || r.Query != "x=1" || r.Header.Get("Authorization") != "Bearer tok" {
		t.Errorf("unexpected request %+v", r)
	}
}

func TestFetcherResponseSizeCap(t *testing.T) {
	srv := newTestSink(t)
	srv.respBody = strings.Repeat("x", 100)
	f := NewFetcher(srv.options()...)
	if _, err := f.Get(context.Background(), srv.URL, nil, 99); !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("want ErrResponseTooLarge, got %v", err)
	}
	if _, err := f.Get(context.Background(), srv.URL, nil, 100); err != nil {
		t.Fatalf("a body exactly at the limit must be accepted: %v", err)
	}
}

func TestFetcherRetriesAndStatusHandling(t *testing.T) {
	cases := []struct {
		status   int
		attempts int
		ok       bool
	}{{200, 1, true}, {204, 1, true}, {302, 1, false}, {400, 1, false}, {401, 1, false}, {404, 1, false}, {408, 3, false}, {429, 3, false}, {500, 3, false}, {503, 3, false}}
	for _, c := range cases {
		srv := newTestSink(t)
		srv.status = func(int) int { return c.status }
		_, err := NewFetcher(srv.options()...).Get(context.Background(), srv.URL, nil, 1024)
		if got := len(srv.requests()); got != c.attempts {
			t.Errorf("status %d: %d attempts, want %d", c.status, got, c.attempts)
		}
		if (err == nil) != c.ok {
			t.Errorf("status %d: err=%v", c.status, err)
		}
	}
}

func TestFetcherRecoversFromTransientError(t *testing.T) {
	srv := newTestSink(t)
	srv.status = func(n int) int {
		if n == 1 {
			return 503
		}
		return 200
	}
	if _, err := NewFetcher(srv.options()...).Get(context.Background(), srv.URL, nil, 1024); err != nil {
		t.Fatal(err)
	}
}

func TestFetcherNetworkRules(t *testing.T) {
	srv := newTestSink(t)
	tlsOpt := WithTLSConfig(srv.Client().Transport.(*http.Transport).TLSClientConfig)
	strict := NewFetcher(tlsOpt, WithRetry(0, 1))
	permissive := NewFetcher(WithNetworkPolicy(NetworkPolicy{AllowPrivateNetworks: true, AllowInsecureHTTP: true}), WithRetry(0, 1))

	for _, u := range []string{srv.URL, "https://10.0.0.1/", "https://localhost/", "http://example.com/", "https://u:p@example.com/"} {
		if _, err := strict.Get(context.Background(), u, nil, 10); !errors.Is(err, ErrDestinationRejected) {
			t.Errorf("%s under the strict policy: want ErrDestinationRejected, got %v", u, err)
		}
	}
	for _, u := range []string{"https://169.254.169.254/", "http://169.254.169.254/latest", "https://metadata.google.internal/", "https://[fe80::1]/"} {
		if _, err := permissive.Get(context.Background(), u, nil, 10); !errors.Is(err, ErrDestinationRejected) {
			t.Errorf("%s must be rejected even when permissive, got %v", u, err)
		}
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("server was contacted %d times", n)
	}
}

func TestFetcherDoesNotFollowRedirects(t *testing.T) {
	target := newTestSink(t)
	redir := newTestSink(t)
	redir.status = func(int) int { return 302 }
	// httptest cannot set Location from the status func, so use a dedicated server.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/stolen", http.StatusFound)
	}))
	defer srv.Close()
	f := NewFetcher(WithNetworkPolicy(NetworkPolicy{AllowPrivateNetworks: true}),
		WithTLSConfig(srv.Client().Transport.(*http.Transport).TLSClientConfig), WithRetry(0, 1))
	if _, err := f.Get(context.Background(), srv.URL, nil, 10); err == nil {
		t.Fatal("a redirect must be an error")
	}
	if n := len(target.requests()); n != 0 {
		t.Errorf("redirect was followed (%d requests)", n)
	}
}

func TestFetcherErrorsDoNotLeak(t *testing.T) {
	srv := newTestSink(t)
	srv.status = func(int) int { return 403 }
	srv.respBody = "UPSTREAM-ECHO"
	_, err := NewFetcher(srv.options()...).Get(context.Background(), srv.URL+"/p?token=SECRETQ", map[string]string{"Authorization": "Bearer SECRETH"}, 1024)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, bad := range []string{"SECRETQ", "SECRETH", "UPSTREAM-ECHO"} {
		if strings.Contains(err.Error(), bad) {
			t.Errorf("error leaks %q: %v", bad, err)
		}
	}
}

func TestFetcherTimeoutAndCancel(t *testing.T) {
	release := make(chan struct{})
	slow := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer slow.Close()
	defer close(release)
	f := NewFetcher(WithNetworkPolicy(NetworkPolicy{AllowPrivateNetworks: true}),
		WithTLSConfig(slow.Client().Transport.(*http.Transport).TLSClientConfig), WithTimeout(150*time.Millisecond), WithRetry(0, 1))
	start := time.Now()
	if _, err := f.Get(context.Background(), slow.URL, nil, 10); err == nil {
		t.Fatal("want a timeout error")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v", d)
	}
	c, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Get(c, slow.URL, nil, 10); err == nil {
		t.Error("a cancelled context must fail")
	}
}

func TestFetcherPostSizeCapAndBody(t *testing.T) {
	srv := newTestSink(t)
	srv.respBody = "{}"
	f := NewFetcher(append(srv.options(), WithMaxRequestBytes(8))...)
	if _, err := f.Post(context.Background(), srv.URL, nil, []byte(strings.Repeat("x", 9)), 10); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("want ErrPayloadTooLarge, got %v", err)
	}
	if _, err := f.Post(context.Background(), srv.URL, nil, []byte(`{"a":1}`), 10); err != nil {
		t.Fatal(err)
	}
	r := srv.requests()
	if len(r) != 1 || r[0].Method != http.MethodPost || string(r[0].Body) != `{"a":1}` {
		t.Errorf("unexpected requests %+v", r)
	}
}
