package gateway

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func TestBucketAllowsBurstThenRefills(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	l := newBucketLimiter(1, 3, 10, c.now)
	for i := 0; i < 3; i++ {
		if ok, _ := l.take("a"); !ok {
			t.Fatalf("request %d within burst denied", i)
		}
	}
	ok, wait := l.take("a")
	if ok || wait != time.Second {
		t.Fatalf("want denied with 1s wait, got ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.take("b"); !ok {
		t.Fatal("keys must be independent")
	}
	c.t = c.t.Add(1100 * time.Millisecond)
	if ok, _ := l.take("a"); !ok {
		t.Fatal("token should have refilled")
	}
}

func TestBucketMemoryIsBounded(t *testing.T) {
	l := newBucketLimiter(1, 1, 100, nil)
	for i := 0; i < 5000; i++ {
		l.take(string(rune('a'+i%26)) + strings.Repeat("x", i%50) + time.Duration(i).String())
	}
	if n := l.size(); n > 100 {
		t.Fatalf("limiter holds %d keys, max 100", n)
	}
}

func TestZeroDisablesLimiter(t *testing.T) {
	if newBucketLimiter(0, 5, 10, nil) != nil {
		t.Fatal("rate 0 must disable")
	}
	var l *bucketLimiter
	if ok, _ := l.take("x"); !ok {
		t.Fatal("nil limiter must allow")
	}
}

func limitedGateway(t *testing.T, l Limits) http.Handler {
	t.Helper()
	gw := NewGateway()
	a := testAuthenticator(t)
	a.SetLimits(l)
	gw.SetAuthenticator(a)
	gw.SetModuleHealthSource(oneModuleHealth())
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)
	return mux
}

func fromIP(ip string, h http.Header) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.RemoteAddr = ip + ":4000"
	for k, v := range h {
		r.Header[k] = v
	}
	return r
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestFailedAuthIsLoggedWithIPAndIdentityButNeverTheToken(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	h := limitedGateway(t, DefaultLimits())
	hdr := bearer("super-secret-wrong-token")
	hdr.Set("X-Titanops-Identity", "mallory")
	if rec := serve(h, fromIP("203.0.113.9", hdr)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d", rec.Code)
	}
	out := buf.String()
	for _, want := range []string{"auth: failed", "ip=203.0.113.9", "claimed_identity=mallory"} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q lacks %q", out, want)
		}
	}
	if strings.Contains(out, "super-secret-wrong-token") {
		t.Fatal("token leaked to log")
	}
}

func TestClaimedIdentityIsSanitised(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	h := limitedGateway(t, DefaultLimits())
	hdr := http.Header{"X-Titanops-Identity": {"x\nauth: forged ip=1.1.1.1"}}
	serve(h, fromIP("203.0.113.9", hdr))
	if strings.Contains(buf.String(), "forged") || !strings.Contains(buf.String(), "claimed_identity=unknown") {
		t.Fatalf("log injection possible: %q", buf.String())
	}
}

func TestForbiddenIsLoggedWithVerifiedIdentity(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	h := limitedGateway(t, DefaultLimits())
	r := httptest.NewRequest(http.MethodPost, "/api/overrides", nil)
	r.RemoteAddr = "198.51.100.2:1"
	r.Header.Set("Authorization", "Bearer "+"tok-viewer-vic")
	if rec := serve(h, r); rec.Code != http.StatusForbidden {
		t.Fatalf("got %d", rec.Code)
	}
	if !strings.Contains(buf.String(), "auth: forbidden ip=198.51.100.2 identity=") {
		t.Fatalf("log: %q", buf.String())
	}
}

func TestFailedAttemptsAreRateLimitedPerIPWithRetryAfter(t *testing.T) {
	l := DefaultLimits()
	l.FailBurst, l.FailPerMin = 3, 3
	h := limitedGateway(t, l)
	for i := 0; i < 3; i++ {
		if rec := serve(h, fromIP("203.0.113.9", bearer("bad"))); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, rec.Code)
		}
	}
	rec := serve(h, fromIP("203.0.113.9", bearer("bad")))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("want 429 with Retry-After, got %d %v", rec.Code, rec.Header())
	}
	// Even the correct token is refused from the blocked IP; another IP is unaffected.
	if rec := serve(h, fromIP("203.0.113.9", bearer("tok-viewer-vic"))); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("blocked IP with valid token got %d", rec.Code)
	}
	if rec := serve(h, fromIP("203.0.113.10", bearer("tok-viewer-vic"))); rec.Code != http.StatusOK {
		t.Fatalf("other IP got %d", rec.Code)
	}
}

func TestRateLimitPerIdentityIsIndependentOfIP(t *testing.T) {
	l := DefaultLimits()
	l.IdentityBurst, l.IdentityRPS = 2, 0.001
	h := limitedGateway(t, l)
	codes := []int{}
	for i := 0; i < 4; i++ { // same identity from different IPs
		codes = append(codes, serve(h, fromIP("10.0.0."+string(rune('1'+i)), bearer("tok-viewer-vic"))).Code)
	}
	if codes[0] != 200 || codes[1] != 200 || codes[2] != 429 || codes[3] != 429 {
		t.Fatalf("codes %v", codes)
	}
	// A different identity still has its own budget.
	r := fromIP("10.0.0.9", bearer("tok-operator-alice"))
	if rec := serve(h, r); rec.Code != http.StatusOK {
		t.Fatalf("operator got %d", rec.Code)
	}
}

func TestRateLimitPerIP(t *testing.T) {
	l := DefaultLimits()
	l.IPBurst, l.IPRPS = 2, 0.001
	h := limitedGateway(t, l)
	for i, want := range []int{200, 200, 429} {
		if got := serve(h, fromIP("192.0.2.5", bearer("tok-viewer-vic"))).Code; got != want {
			t.Fatalf("request %d: got %d want %d", i, got, want)
		}
	}
}

func TestNoLimitsConfiguredMeansNoLimiting(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	gw := NewGateway()
	gw.SetAuthenticator(testAuthenticator(t))
	mux := http.NewServeMux()
	gw.RegisterRoutes(mux)
	for i := 0; i < 200; i++ {
		if serve(mux, fromIP("192.0.2.5", bearer("bad"))).Code != http.StatusUnauthorized {
			t.Fatal("unexpected limiting")
		}
	}
}

func TestForwardedForOnlyHonouredFromTrustedProxy(t *testing.T) {
	l := DefaultLimits()
	cfg := func(env string) *rateLimiter {
		lim, err := LimitsFromEnv(func(k string) string {
			if k == EnvTrustedProxies {
				return env
			}
			return ""
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = l
		return newRateLimiter(lim, nil)
	}
	req := func(peer, xff string) *http.Request {
		r := fromIP(peer, nil)
		r.Header.Set("X-Forwarded-For", xff)
		return r
	}
	if got := cfg("").clientIP(req("10.0.0.1", "1.2.3.4")); got != "10.0.0.1" {
		t.Errorf("untrusted default must ignore XFF, got %s", got)
	}
	trusted := cfg("10.0.0.0/8")
	if got := trusted.clientIP(req("10.0.0.1", "1.2.3.4")); got != "1.2.3.4" {
		t.Errorf("trusted proxy XFF: got %s", got)
	}
	if got := trusted.clientIP(req("10.0.0.1", "6.6.6.6, 1.2.3.4, 10.0.0.7")); got != "1.2.3.4" {
		t.Errorf("spoofed prefix must be ignored, got %s", got)
	}
	if got := trusted.clientIP(req("192.0.2.1", "1.2.3.4")); got != "192.0.2.1" {
		t.Errorf("peer outside trusted list: got %s", got)
	}
	if got := trusted.clientIP(req("10.0.0.1", "garbage")); got != "10.0.0.1" {
		t.Errorf("malformed XFF must fall back to peer, got %s", got)
	}
}

func TestLimitsFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if l, err := LimitsFromEnv(env(nil)); err != nil || l.IPRPS != 20 || l.IdentityBurst != 20 || l.FailPerMin != 5 || l.MaxKeys != 10000 || l.TrustedProxies != nil {
		t.Fatalf("defaults: %+v %v", l, err)
	}
	l, err := LimitsFromEnv(env(map[string]string{EnvRateIPRPS: "5", EnvRateMaxKeys: "7", EnvTrustedProxies: "10.0.0.1, 2001:db8::/32"}))
	if err != nil || l.IPRPS != 5 || l.MaxKeys != 7 || len(l.TrustedProxies) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	for _, bad := range []map[string]string{
		{EnvRateIPRPS: "-1"}, {EnvRateIPRPS: "abc"}, {EnvRateIPRPS: "NaN"}, {EnvRateMaxKeys: "0"}, {EnvTrustedProxies: "nope"}, {EnvTrustedProxies: "1.2.3.4/99"},
	} {
		if _, err := LimitsFromEnv(env(bad)); err == nil {
			t.Errorf("%v should fail", bad)
		}
	}
}

// --- TLS ---

func selfSigned(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		BasicConstraintsValid: true, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
}

func TestTLSConfigFromEnv(t *testing.T) {
	cert, key := selfSigned(t)
	files := map[string][]byte{"c": cert, "k": key, "ca": cert, "bad": []byte("x")}
	read := func(p string) ([]byte, error) {
		if b, ok := files[p]; ok {
			return b, nil
		}
		return nil, http.ErrMissingFile
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

	if c, err := TLSConfigFromEnv(env(nil), read); c != nil || err != nil {
		t.Fatalf("no TLS config must give nil,nil: %v %v", c, err)
	}
	c, err := TLSConfigFromEnv(env(map[string]string{EnvTLSCertFile: "c", EnvTLSKeyFile: "k"}), read)
	if err != nil || c.MinVersion != tls.VersionTLS12 || c.ClientAuth != tls.NoClientCert {
		t.Fatalf("%+v %v", c, err)
	}
	c, _ = TLSConfigFromEnv(env(map[string]string{EnvTLSCertFile: "c", EnvTLSKeyFile: "k", EnvTLSMinVersion: "1.3", EnvTLSClientCAFile: "ca"}), read)
	if c.MinVersion != tls.VersionTLS13 || c.ClientAuth != tls.RequireAndVerifyClientCert || c.ClientCAs == nil {
		t.Fatalf("%+v", c)
	}
	for name, m := range map[string]map[string]string{
		"only cert":   {EnvTLSCertFile: "c"},
		"only key":    {EnvTLSKeyFile: "k"},
		"ca alone":    {EnvTLSClientCAFile: "ca"},
		"bad version": {EnvTLSCertFile: "c", EnvTLSKeyFile: "k", EnvTLSMinVersion: "1.0"},
		"bad pair":    {EnvTLSCertFile: "bad", EnvTLSKeyFile: "k"},
		"bad ca":      {EnvTLSCertFile: "c", EnvTLSKeyFile: "k", EnvTLSClientCAFile: "bad"},
		"missing":     {EnvTLSCertFile: "nope", EnvTLSKeyFile: "k"},
	} {
		if _, err := TLSConfigFromEnv(env(m), read); err == nil {
			t.Errorf("%s should fail", name)
		}
	}
}

func TestServesOverTLSAndRejectsOldVersions(t *testing.T) {
	cert, key := selfSigned(t)
	cfg, err := TLSConfigFromEnv(func(k string) string {
		return map[string]string{EnvTLSCertFile: "c", EnvTLSKeyFile: "k"}[k]
	}, func(p string) ([]byte, error) {
		if p == "c" {
			return cert, nil
		}
		return key, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(limitedGateway(t, DefaultLimits()))
	srv.TLS = cfg
	srv.StartTLS()
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(cert)
	client := func(max uint16) *http.Client {
		return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MaxVersion: max}}}
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/health", nil)
	req.Header.Set("Authorization", "Bearer "+"tok-viewer-vic")
	resp, err := client(0).Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("TLS request: %v %v", resp, err)
	}
	resp.Body.Close()
	if _, err := client(tls.VersionTLS11).Get(srv.URL + "/api/health"); err == nil {
		t.Fatal("TLS 1.1 must be refused")
	}
}

func TestPlainHTTPWarning(t *testing.T) {
	none := func(string) string { return "" }
	proxy := func(k string) string {
		if k == EnvBehindTLSProxy {
			return "true"
		}
		return ""
	}
	cases := []struct {
		addr string
		tls  bool
		env  func(string) string
		warn bool
	}{
		{":8080", false, none, true},
		{"0.0.0.0:8080", false, none, true},
		{"10.1.2.3:8080", false, none, true},
		{"127.0.0.1:8080", false, none, false},
		{"localhost:8080", false, none, false},
		{":8080", true, none, false},
		{":8080", false, proxy, false},
	}
	for _, c := range cases {
		if got := PlainHTTPWarning(c.addr, c.tls, c.env) != ""; got != c.warn {
			t.Errorf("%+v: warn=%v", c, got)
		}
	}
}
