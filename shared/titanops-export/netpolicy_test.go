package export

import (
	"errors"
	"net"
	"net/http"
	"testing"
)

func TestForbiddenIP(t *testing.T) {
	cases := []struct {
		ip           string
		allowPrivate bool
		blocked      bool
	}{
		{"169.254.169.254", true, true}, // metadata, even when private is allowed
		{"169.254.1.1", true, true},
		{"fe80::1", true, true},
		{"::ffff:169.254.169.254", true, true}, // IPv4-mapped
		{"0.0.0.0", true, true},
		{"224.0.0.1", true, true},
		{"127.0.0.1", false, true},
		{"::1", false, true},
		{"10.0.0.1", false, true},
		{"172.16.5.5", false, true},
		{"192.168.0.1", false, true},
		{"100.64.0.1", false, true}, // CGNAT
		{"fd00::1", false, true},    // ULA
		{"127.0.0.1", true, false},
		{"10.0.0.1", true, false},
		{"8.8.8.8", false, false},
		{"2606:4700:4700::1111", false, false},
	}
	for _, c := range cases {
		got := forbiddenIP(net.ParseIP(c.ip), c.allowPrivate) != ""
		if got != c.blocked {
			t.Errorf("forbiddenIP(%s, allowPrivate=%v) blocked=%v, want %v", c.ip, c.allowPrivate, got, c.blocked)
		}
	}
}

func TestDialControlChecksTheResolvedAddress(t *testing.T) {
	strict := dialControl(NetworkPolicy{})
	permissive := dialControl(NetworkPolicy{AllowPrivateNetworks: true, AllowInsecureHTTP: true})

	for _, addr := range []string{"127.0.0.1:443", "10.0.0.5:443", "169.254.169.254:80", "[::ffff:169.254.169.254]:80"} {
		if err := strict("tcp", addr, nil); !errors.Is(err, ErrDestinationRejected) {
			t.Errorf("strict policy should reject dial to %s, got %v", addr, err)
		}
	}
	for _, addr := range []string{"169.254.169.254:80", "[fe80::1]:443"} {
		if err := permissive("tcp", addr, nil); !errors.Is(err, ErrDestinationRejected) {
			t.Errorf("link-local must be rejected at dial time even when private is allowed: %s -> %v", addr, err)
		}
	}
	if err := permissive("tcp", "10.0.0.5:443", nil); err != nil {
		t.Errorf("permissive policy should allow private dial: %v", err)
	}
	if err := strict("tcp", "8.8.8.8:443", nil); err != nil {
		t.Errorf("public address should be allowed: %v", err)
	}
	if err := strict("tcp", "not-an-ip:443", nil); !errors.Is(err, ErrDestinationRejected) {
		t.Errorf("an unresolved name at dial time must be rejected, got %v", err)
	}
}

func TestSenderClientHasNoProxyAndNoRedirects(t *testing.T) {
	c := newSender().client()
	tr, ok := c.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("unexpected transport %T", c.Transport)
	}
	if tr.Proxy != nil {
		t.Error("a proxy would resolve names itself and bypass the address check")
	}
	if c.CheckRedirect == nil {
		t.Fatal("redirects must be disabled")
	}
	if err := c.CheckRedirect(&http.Request{}, []*http.Request{{}}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Errorf("CheckRedirect = %v, want http.ErrUseLastResponse", err)
	}
	if tr.TLSClientConfig.MinVersion < 0x0303 {
		t.Error("TLS minimum must be 1.2")
	}
}

func TestRedactURL(t *testing.T) {
	if got := redactRawURL("https://user:pw@host.example/p/q?token=abc#frag"); got != "https://host.example/p/q" {
		t.Errorf("redactRawURL = %q", got)
	}
	if got := redactRawURL("::not a url"); got != "<invalid-url>" {
		t.Errorf("unparseable input must not be echoed, got %q", got)
	}
}

func TestBackoffIsCapped(t *testing.T) {
	if d := backoff(defaultRetryBase, 1); d != defaultRetryBase {
		t.Errorf("first retry delay = %v", d)
	}
	if d := backoff(defaultRetryBase, 20); d != maxRetryDelay {
		t.Errorf("backoff must be capped at %v, got %v", maxRetryDelay, d)
	}
}

func TestTruncateKeepsUTF8(t *testing.T) {
	s := "ab\u2603cd" // snowman is 3 bytes at indexes 2..4
	for n := 0; n <= len(s); n++ {
		got := truncate(s, n)
		if len(got) > n {
			t.Errorf("truncate(%d) too long: %d", n, len(got))
		}
		for _, r := range got {
			if r == '\uFFFD' {
				t.Errorf("truncate(%d) split a rune: %q", n, got)
			}
		}
	}
}
