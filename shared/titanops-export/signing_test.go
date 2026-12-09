package export

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Test vector from the Standard Webhooks reference material, with the signature recomputed
// independently in Python (hmac + sha256 + base64).
const (
	vecSecret = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
	vecID     = "msg_p5jXN8AQM9LWM0D4loKWxJek"
	vecTS     = int64(1614265330)
	vecBody   = `{"test": 2432232314}`
	vecSig    = "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="
)

func TestSignMatchesReferenceVector(t *testing.T) {
	key, err := parseSigningSecret(vecSecret)
	if err != nil {
		t.Fatal(err)
	}
	if got := signStandardWebhook(key, vecID, vecTS, []byte(vecBody)); got != vecSig {
		t.Fatalf("signature = %s, want %s", got, vecSig)
	}
}

func vecHeaders(sig string) http.Header {
	h := http.Header{}
	h.Set(headerWebhookID, vecID)
	h.Set(headerWebhookTimestamp, strconv.FormatInt(vecTS, 10))
	h.Set(headerWebhookSignature, sig)
	return h
}

func TestVerify(t *testing.T) {
	now := time.Unix(vecTS, 0)
	body := []byte(vecBody)
	if err := VerifyStandardWebhook(vecSecret, vecHeaders(vecSig), body, now); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	// rotation: several signatures, one valid
	if err := VerifyStandardWebhook(vecSecret, vecHeaders("v1,AAAA "+vecSig), body, now); err != nil {
		t.Errorf("one valid signature among several must pass: %v", err)
	}
	bad := map[string]func() error{
		"tampered body": func() error {
			return VerifyStandardWebhook(vecSecret, vecHeaders(vecSig), []byte(vecBody+" "), now)
		},
		"wrong secret": func() error {
			return VerifyStandardWebhook("whsec_"+strings.Repeat("A", 32), vecHeaders(vecSig), body, now)
		},
		"old timestamp": func() error {
			return VerifyStandardWebhook(vecSecret, vecHeaders(vecSig), body, now.Add(SigningTolerance+time.Second))
		},
		"future timestamp": func() error {
			return VerifyStandardWebhook(vecSecret, vecHeaders(vecSig), body, now.Add(-SigningTolerance-time.Second))
		},
		"missing signature": func() error { return VerifyStandardWebhook(vecSecret, vecHeaders(""), body, now) },
		"missing id": func() error {
			h := vecHeaders(vecSig)
			h.Del(headerWebhookID)
			return VerifyStandardWebhook(vecSecret, h, body, now)
		},
		"garbage timestamp": func() error {
			h := vecHeaders(vecSig)
			h.Set(headerWebhookTimestamp, "yesterday")
			return VerifyStandardWebhook(vecSecret, h, body, now)
		},
	}
	for name, f := range bad {
		if err := f(); err == nil {
			t.Errorf("%s: must be rejected", name)
		}
	}
}

func TestParseSigningSecret(t *testing.T) {
	for _, ok := range []string{vecSecret, "MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "whsec_" + strings.Repeat("A", 84)} {
		if _, err := parseSigningSecret(ok); err != nil {
			t.Errorf("%.12s...: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "whsec_", "short", "whsec_AAAA", "not base64!!", "whsec_" + strings.Repeat("A", 100)} {
		if _, err := parseSigningSecret(bad); !errors.Is(err, ErrInvalidSigningSecret) {
			t.Errorf("%.12q: want ErrInvalidSigningSecret, got %v", bad, err)
		}
	}
}

func TestInvalidSigningSecretFailsClosed(t *testing.T) {
	srv := newTestSink(t)
	b := NewWebhookBackend(WebhookConfig{Endpoint: srv.URL + "/h", SigningSecret: "not-a-valid-secret"}, nil, srv.options()...)
	err := b.Send(context.Background(), dom(sampleEvent()))
	if !errors.Is(err, ErrInvalidSigningSecret) {
		t.Fatalf("want ErrInvalidSigningSecret, got %v", err)
	}
	if strings.Contains(err.Error(), "not-a-valid-secret") {
		t.Error("the secret must not appear in the error")
	}
	if n := len(srv.requests()); n != 0 {
		t.Errorf("an unsigned request was sent (%d)", n)
	}
}

func TestEveryRetryIsSignedFreshWithTheSameID(t *testing.T) {
	srv := newTestSink(t)
	srv.status = func(n int) int {
		if n < 3 {
			return 503
		}
		return 200
	}
	b := NewWebhookBackend(WebhookConfig{Endpoint: srv.URL + "/h", SigningSecret: vecSecret}, nil, srv.options()...)
	tick := int64(1_800_000_000)
	b.now = func() time.Time { tick += 7; return time.Unix(tick, 0) }
	if err := b.Send(context.Background(), dom(sampleEvent())); err != nil {
		t.Fatal(err)
	}
	reqs := srv.requests()
	if len(reqs) != 3 {
		t.Fatalf("want 3 attempts, got %d", len(reqs))
	}
	seen := map[string]bool{}
	for _, r := range reqs {
		if r.Header.Get(headerWebhookID) != sampleEvent().EventID {
			t.Errorf("webhook-id must be the stable event ID, got %q", r.Header.Get(headerWebhookID))
		}
		ts := r.Header.Get(headerWebhookTimestamp)
		if seen[ts] {
			t.Errorf("timestamp %s reused across attempts", ts)
		}
		seen[ts] = true
		n, _ := strconv.ParseInt(ts, 10, 64)
		if err := VerifyStandardWebhook(vecSecret, r.Header, r.Body, time.Unix(n, 0)); err != nil {
			t.Errorf("attempt does not verify: %v", err)
		}
	}
}

func TestCloudEventRequiresID(t *testing.T) {
	e := sampleEvent()
	e.EventID = ""
	if _, err := FormatCloudEvent(dom(e)); !errors.Is(err, ErrMissingEventID) {
		t.Fatalf("want ErrMissingEventID, got %v", err)
	}
}

func TestCloudEventShape(t *testing.T) {
	ce, err := ToCloudEvent(dom(sampleEvent()))
	if err != nil {
		t.Fatal(err)
	}
	if ce.SpecVersion != "1.0" || ce.Type != CloudEventType || ce.Source != "/titanops/earthworm" ||
		ce.Subject != "pod/production/earthworm-agent-abc123" || ce.Time != "2024-06-15T10:30:00Z" ||
		ce.Namespace != "production" || ce.Severity != "high" {
		t.Errorf("unexpected envelope: %+v", ce)
	}
}
