package export

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// recorded is one request seen by a testSink.
type recorded struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   []byte
}

// testSink is a local https server that records requests. Its status can be scripted.
type testSink struct {
	*httptest.Server
	mu       sync.Mutex
	reqs     []recorded
	status   func(n int) int // n is the 1-based request number
	respBody string          // written after the status line, if set
}

func newTestSink(t *testing.T) *testSink {
	t.Helper()
	ts := &testSink{status: func(int) int { return 200 }}
	ts.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		ts.mu.Lock()
		ts.reqs = append(ts.reqs, recorded{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), b})
		n := len(ts.reqs)
		st := ts.status
		ts.mu.Unlock()
		w.WriteHeader(st(n))
		ts.mu.Lock()
		rb := ts.respBody
		ts.mu.Unlock()
		if rb != "" {
			_, _ = io.WriteString(w, rb)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func (ts *testSink) requests() []recorded {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return append([]recorded(nil), ts.reqs...)
}

// options lets a backend reach this server: loopback is allowed and its certificate trusted.
func (ts *testSink) options() []Option {
	return []Option{
		WithNetworkPolicy(NetworkPolicy{AllowPrivateNetworks: true}),
		WithTLSConfig(ts.Client().Transport.(*http.Transport).TLSClientConfig),
		WithRetry(2, 1),
	}
}
