package export

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestRetryDecisionByStatus(t *testing.T) {
	cases := []struct {
		status   int
		attempts int // with 2 retries configured
	}{
		{200, 1}, {204, 1},
		{301, 1}, {302, 1}, // redirects are errors and are not retried
		{400, 1}, {401, 1}, {403, 1}, {404, 1}, {413, 1},
		{408, 3}, {429, 3},
		{500, 3}, {502, 3}, {503, 3}, {504, 3},
	}
	for _, c := range cases {
		srv := newTestSink(t)
		srv.status = func(int) int { return c.status }
		b := NewWebhookBackend(WebhookConfig{Endpoint: srv.URL + "/h"}, nil, srv.options()...)
		err := b.Send(context.Background(), dom(sampleEvent()))
		if got := len(srv.requests()); got != c.attempts {
			t.Errorf("status %d: %d attempts, want %d", c.status, got, c.attempts)
		}
		if (c.status >= 200 && c.status < 300) != (err == nil) {
			t.Errorf("status %d: err=%v", c.status, err)
		}
	}
}

func TestSendErrorsNameTheStatusButNotTheQuery(t *testing.T) {
	srv := newTestSink(t)
	srv.status = func(int) int { return 403 }
	b := NewWebhookBackend(WebhookConfig{Endpoint: srv.URL + "/h?token=SECRETQ"}, nil, srv.options()...)
	err := b.Send(context.Background(), dom(sampleEvent()))
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("want an HTTP 403 error, got %v", err)
	}
	if strings.Contains(err.Error(), "SECRETQ") {
		t.Errorf("query string leaked into the error: %v", err)
	}
	if strings.Contains(b.Name(), "SECRETQ") {
		t.Errorf("query string leaked into Name(): %s", b.Name())
	}
}

// The dial-time check must be wired into the client itself, not only into validateDestination:
// a hostname that passes validation can still resolve to a forbidden address.
func TestClientRefusesForbiddenAddressAtDialTime(t *testing.T) {
	srv := newTestSink(t) // listens on 127.0.0.1
	s := newSender(WithTLSConfig(srv.Client().Transport.(*http.Transport).TLSClientConfig))
	req, _ := http.NewRequest(http.MethodPost, srv.URL, nil)
	_, err := s.client().Do(req)
	if !errors.Is(err, ErrDestinationRejected) {
		t.Fatalf("dial to loopback under the default policy: want ErrDestinationRejected, got %v", err)
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("server was reached (%d requests)", n)
	}
}

func TestNetworkErrorsDoNotCarryTheQueryString(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close() // nothing listens here now
	s := newSender(WithNetworkPolicy(NetworkPolicy{AllowPrivateNetworks: true}), WithRetry(0, 1))
	err = s.post(context.Background(), "https://"+addr+"/p?token=SECRETQ", nil, []byte("{}"))
	if err == nil {
		t.Fatal("want a connection error")
	}
	if strings.Contains(err.Error(), "SECRETQ") {
		t.Errorf("query string leaked into the error: %v", err)
	}
}
