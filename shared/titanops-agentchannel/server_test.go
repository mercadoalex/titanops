package agentchannel

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	agentv1 "github.com/mercadoalex/titanops/shared/titanops-agentchannel/gen/titanops/agent/v1"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

func mustCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if err == nil {
		t.Fatalf("want gRPC code %v, got no error", want)
	}
	if got := status.Code(err); got != want {
		t.Fatalf("want gRPC code %v, got %v: %v", want, got, err)
	}
}

// attempt opens a stream and sends one event. It returns the error of whichever step fails:
// with TLS 1.3 the client may learn about a refused handshake when it opens the stream or only
// when it reads.
func attempt(t *testing.T, c agentv1.AgentChannelServiceClient) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s, err := c.Ingest(ctx)
	if err != nil {
		return err
	}
	_, err = roundTrip(s, reqOf(1, goodEvent()))
	return err
}

func accepted(t *testing.T, s agentv1.AgentChannelService_IngestClient, seq uint64, e events.Event) {
	t.Helper()
	resp, err := roundTrip(s, reqOf(seq, e))
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if resp.Result != agentv1.Result_RESULT_ACCEPTED || resp.Seq != seq {
		t.Fatalf("want accepted seq %d, got %v", seq, resp)
	}
}

func rejectedWith(t *testing.T, s agentv1.AgentChannelService_IngestClient, seq uint64, e events.Event, want agentv1.RejectReason) {
	t.Helper()
	resp, err := roundTrip(s, reqOf(seq, e))
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if resp.Result != agentv1.Result_RESULT_REJECTED || resp.Reason != want {
		t.Fatalf("want rejected %v, got %v", want, resp)
	}
}

// The criterion of plan row F3.8: a fake agent without a certificate is rejected.
func TestFakeAgentWithoutCertificateIsRejected(t *testing.T) {
	e := newEnv(t, nil)
	c := e.dial(e.clientTLS(nil)) // trusts the server, presents no certificate
	if err := attempt(t, c); err == nil {
		t.Fatal("an agent without a certificate got an answer")
	}
	if e.sink.count() != 0 {
		t.Fatal("an event from an agent without a certificate reached the sink")
	}
	waitFor(t, "the handshake failure", func() bool { return e.srv.Stats().HandshakeFailures >= 1 })
	st := e.srv.Stats()
	// It was stopped at the TLS handshake, not later by the identity check.
	if st.IdentityRejected != 0 || st.StreamsTotal != 0 || st.EventsAccepted != 0 {
		t.Fatalf("stats: %+v", st)
	}
	waitFor(t, "the audit record", func() bool { return strings.Contains(e.logs.String(), "no_client_certificate") })
	if !strings.Contains(e.logs.String(), "peer=127.0.0.1:") {
		t.Fatalf("the audit record has no peer address:\n%s", e.logs.String())
	}
}

func TestCertificateFromAnotherCAIsRejected(t *testing.T) {
	e := newEnv(t, nil)
	other := newCA(t, "other-ca")
	cert := other.issue(t, certOpts{URIs: []string{spiffe("titanops", "earthworm-agent")}}).tls
	// A client only sends a certificate from a CA the server lists, so force it.
	cfg := e.clientTLS(nil)
	cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &cert, nil }
	if err := attempt(t, e.dial(cfg)); err == nil {
		t.Fatal("a certificate from another CA was accepted")
	}
	waitFor(t, "the handshake failure", func() bool { return e.srv.Stats().HandshakeFailures >= 1 })
	if e.sink.count() != 0 || e.srv.Stats().IdentityRejected != 0 {
		t.Fatal("rejected at the wrong layer or event delivered")
	}
	waitFor(t, "the audit record", func() bool { return strings.Contains(e.logs.String(), "unknown_authority") })
}

func TestExpiredCertificateIsRejected(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.ca.issue(t, certOpts{
		URIs: []string{spiffe("titanops", "earthworm-agent")}, NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(-time.Hour),
	}).tls
	if err := attempt(t, e.dial(e.clientTLS(&cert))); err == nil {
		t.Fatal("an expired certificate was accepted")
	}
	waitFor(t, "the handshake failure", func() bool { return e.srv.Stats().HandshakeFailures >= 1 })
	if e.sink.count() != 0 {
		t.Fatal("event delivered")
	}
}

func TestCertificateWithoutClientAuthUsageIsRejected(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.ca.issue(t, certOpts{URIs: []string{spiffe("titanops", "earthworm-agent")}, ExtUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}).tls
	if err := attempt(t, e.dial(e.clientTLS(&cert))); err == nil {
		t.Fatal("a server-only certificate was accepted as a client certificate")
	}
	if e.sink.count() != 0 {
		t.Fatal("event delivered")
	}
}

// A certificate that the CA signed but whose identity is not allowed.
func TestIdentityPolicyRejections(t *testing.T) {
	good := spiffe("titanops", "earthworm-agent")
	cases := map[string]certOpts{
		"other trust domain":  {URIs: []string{"spiffe://evil.example/ns/titanops/sa/earthworm-agent"}},
		"other namespace":     {URIs: []string{spiffe("kube-system", "earthworm-agent")}},
		"unknown service acc": {URIs: []string{spiffe("titanops", "intruder")}},
		"two URI SANs":        {URIs: []string{good, spiffe("titanops", "tlapix-agent")}},
		"extra DNS SAN":       {URIs: []string{good}, DNS: []string{"x.example"}},
		"extra email SAN":     {URIs: []string{good}, Emails: []string{"a@example.com"}},
		"extra IP SAN":        {URIs: []string{good}, IPs: []net.IP{net.ParseIP("10.0.0.1")}},
		"no SAN at all":       {},
		"DNS SAN only":        {DNS: []string{"earthworm-agent.titanops.svc"}},
		"https URI":           {URIs: []string{"https://" + testTrustDomain + "/ns/titanops/sa/earthworm-agent"}},
		"module-shaped path":  {URIs: []string{"spiffe://" + testTrustDomain + "/module/earthworm"}},
		"extra path segment":  {URIs: []string{good + "/extra"}},
		"query":               {URIs: []string{good + "?x=1"}},
		"user info":           {URIs: []string{"spiffe://admin@" + testTrustDomain + "/ns/titanops/sa/earthworm-agent"}},
		"port":                {URIs: []string{"spiffe://" + testTrustDomain + ":8443/ns/titanops/sa/earthworm-agent"}},
		"leaf marked CA":      {URIs: []string{good}, IsCA: true},
	}
	for name, o := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, nil)
			cert := e.ca.issue(t, o).tls
			s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
			_, err := roundTrip(s, reqOf(1, goodEvent()))
			mustCode(t, err, codes.PermissionDenied)
			if strings.Contains(err.Error(), "earthworm") || strings.Contains(err.Error(), "evil") {
				t.Errorf("the error echoes the identity: %v", err)
			}
			if e.sink.count() != 0 {
				t.Fatal("event delivered for a rejected identity")
			}
			st := e.srv.Stats()
			if st.IdentityRejected != 1 || st.EventsAccepted != 0 || st.StreamsTotal != 0 {
				t.Fatalf("stats: %+v", st)
			}
			if !strings.Contains(e.logs.String(), "identity rejected") || !strings.Contains(e.logs.String(), "peer=127.0.0.1:") {
				t.Fatalf("no audit record with the peer:\n%s", e.logs.String())
			}
		})
	}
}

func TestAuditLogCarriesTheClaimedIdentityEscaped(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.ca.issue(t, certOpts{URIs: []string{spiffe("titanops", "intruder")}}).tls
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	_, err := roundTrip(s, reqOf(1, goodEvent()))
	mustCode(t, err, codes.PermissionDenied)
	if !strings.Contains(e.logs.String(), "claimed_identity=spiffe://"+testTrustDomain+"/ns/titanops/sa/intruder") {
		t.Fatalf("the claimed identity is not in the audit record:\n%s", e.logs.String())
	}
	if strings.Contains(e.logs.String(), "PRIVATE KEY") {
		t.Fatal("key material in the log")
	}
}

// A valid identity gets its module from the certificate, whatever the event says.
func TestValidIdentityOverridesModuleInstanceAndTrust(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))

	for i, claim := range []string{"tlapix", "correlation", "titanops", "internal-fake", ""} {
		ev := goodEvent()
		ev.Source = events.Source{Module: claim, Instance: "victim-pod-1"}
		ev.TrustLevel = events.TrustInternal
		if claim == "" {
			ev.TrustLevel = events.TrustUnauthenticated
		}
		accepted(t, s, uint64(i+1), ev)
	}
	// The same through the CloudEvents form.
	ce := goodEvent()
	ce.Source = events.Source{Module: "tlapix"}
	ce.TrustLevel = events.TrustInternal
	body, err := events.MarshalCloudEvent(ce)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := roundTrip(s, &agentv1.IngestRequest{Seq: 99, Payload: &agentv1.IngestRequest_CloudEventJson{CloudEventJson: body}})
	if err != nil || resp.Result != agentv1.Result_RESULT_ACCEPTED {
		t.Fatalf("cloud event: %v %v", resp, err)
	}

	waitFor(t, "delivery", func() bool { return e.sink.count() == 6 })
	for i, got := range e.sink.events() {
		if got.Source.Module != "earthworm" || got.Source.Instance != "" || got.TrustLevel != events.TrustChannelAuthenticated {
			t.Errorf("event %d: module %q instance %q trust %q", i, got.Source.Module, got.Source.Instance, got.TrustLevel)
		}
	}
	for _, id := range e.sink.ids {
		if !id.Authenticated || id.Module != "earthworm" || id.Instance != "" {
			t.Errorf("identity handed to the sink: %+v", id)
		}
	}
	if m := e.srv.Stats().AcceptedByModule; m["earthworm"] != 6 || len(m) != 1 {
		t.Errorf("by module: %v", m)
	}
}

func TestTwoIdentitiesGetTheirOwnModule(t *testing.T) {
	e := newEnv(t, nil)
	a, b := e.agent("titanops", "earthworm-agent"), e.agent("titanops", "tlapix-agent")
	sa, _ := openStream(t, e.dial(e.clientTLS(&a)))
	sb, _ := openStream(t, e.dial(e.clientTLS(&b)))
	accepted(t, sa, 1, goodEvent())
	accepted(t, sb, 1, goodEvent())
	waitFor(t, "delivery", func() bool { return e.sink.count() == 2 })
	mods := map[string]bool{}
	for _, ev := range e.sink.events() {
		mods[ev.Source.Module] = true
	}
	if !mods["earthworm"] || !mods["tlapix"] || len(mods) != 2 {
		t.Fatalf("modules: %v", mods)
	}
}

func TestInvalidEventsAreRejectedWithStableCodes(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))

	bad := goodEvent()
	bad.Type = "NOT A TYPE"
	rejectedWith(t, s, 1, bad, agentv1.RejectReason_REJECT_REASON_INVALID_EVENT)

	secret := goodEvent()
	secret.Evidence[0].Summary = "password=hunter2hunter2"
	resp, err := roundTrip(s, reqOf(2, secret))
	if err != nil || resp.Reason != agentv1.RejectReason_REJECT_REASON_INVALID_EVENT {
		t.Fatalf("secret event: %v %v", resp, err)
	}
	if strings.Contains(resp.String(), "hunter2") {
		t.Fatal("the rejection echoes the rejected value")
	}

	old := goodEvent()
	old.Time = time.Now().Add(-3 * time.Hour)
	rejectedWith(t, s, 3, old, agentv1.RejectReason_REJECT_REASON_OUT_OF_WINDOW)
	future := goodEvent()
	future.Time = time.Now().Add(time.Hour)
	rejectedWith(t, s, 4, future, agentv1.RejectReason_REJECT_REASON_OUT_OF_WINDOW)

	// No payload, and a broken CloudEvent.
	resp, err = roundTrip(s, &agentv1.IngestRequest{Seq: 5})
	if err != nil || resp.Reason != agentv1.RejectReason_REJECT_REASON_MALFORMED {
		t.Fatalf("empty payload: %v %v", resp, err)
	}
	resp, err = roundTrip(s, &agentv1.IngestRequest{Seq: 6, Payload: &agentv1.IngestRequest_CloudEventJson{CloudEventJson: []byte("{")}})
	if err != nil || resp.Reason != agentv1.RejectReason_REJECT_REASON_INVALID_EVENT {
		t.Fatalf("broken cloud event: %v %v", resp, err)
	}
	if e.sink.count() != 0 {
		t.Fatal("an invalid event reached the sink")
	}
	// An unknown module claim is not an error: it is overridden. A valid event still passes.
	accepted(t, s, 7, goodEvent())
	st := e.srv.Stats()
	if st.EventsRejected["INVALID_EVENT"] != 3 || st.EventsRejected["OUT_OF_WINDOW"] != 2 || st.EventsRejected["MALFORMED"] != 1 {
		t.Fatalf("rejections by reason: %v", st.EventsRejected)
	}
}

func TestReplayIsRejected(t *testing.T) {
	e := newEnv(t, nil)
	a := e.agent("titanops", "earthworm-agent")
	b := e.agent("titanops", "tlapix-agent")
	sa, _ := openStream(t, e.dial(e.clientTLS(&a)))
	sb, _ := openStream(t, e.dial(e.clientTLS(&b)))
	ev := goodEvent()
	accepted(t, sa, 1, ev)
	rejectedWith(t, sa, 2, ev, agentv1.RejectReason_REJECT_REASON_DUPLICATE)
	// The id is per identity: another module can use the same id, and cannot block it.
	accepted(t, sb, 1, ev)
	// A new stream of the same identity is still a duplicate.
	sa2, _ := openStream(t, e.dial(e.clientTLS(&a)))
	rejectedWith(t, sa2, 1, ev, agentv1.RejectReason_REJECT_REASON_DUPLICATE)
	waitFor(t, "delivery", func() bool { return e.sink.count() == 2 })
	time.Sleep(50 * time.Millisecond)
	if e.sink.count() != 2 {
		t.Fatalf("a replayed event reached the sink: %d", e.sink.count())
	}
}

func TestOversizeMessageClosesTheStream(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	big := bytes.Repeat([]byte("a"), 200<<10)
	_, err := roundTrip(s, &agentv1.IngestRequest{Seq: 1, Payload: &agentv1.IngestRequest_CloudEventJson{CloudEventJson: big}})
	mustCode(t, err, codes.ResourceExhausted)
	waitFor(t, "the oversize counter", func() bool { return e.srv.Stats().OversizeMessages == 1 })
	if e.sink.count() != 0 {
		t.Fatal("delivered")
	}
}

func TestOversizeEventsInsideTheMessageLimitAreRejected(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	// Over the CloudEvents limit but under the gRPC message limit.
	big := bytes.Repeat([]byte("a"), events.MaxCloudEventBytes+1)
	resp, err := roundTrip(s, &agentv1.IngestRequest{Seq: 1, Payload: &agentv1.IngestRequest_CloudEventJson{CloudEventJson: big}})
	if err != nil || resp.Reason != agentv1.RejectReason_REJECT_REASON_TOO_LARGE {
		t.Fatalf("%v %v", resp, err)
	}
	// Too many labels: the event validator limit.
	ev := goodEvent()
	ev.Labels = map[string]string{}
	for i := 0; i < events.MaxLabels+5; i++ {
		ev.Labels["k"+string(rune('a'+i%26))+string(rune('a'+i/26))] = "v"
	}
	rejectedWith(t, s, 2, ev, agentv1.RejectReason_REJECT_REASON_INVALID_EVENT)
}

func TestFloodIsRateLimitedAndEndsTheStream(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Limits = Limits{StreamRate: 1, StreamBurst: 5, IdentityRate: 1, IdentityBurst: 5, MaxConsecutiveRejects: 20}
	})
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	var acc, limited int
	var streamErr error
	for i := 1; i <= 200; i++ {
		resp, err := roundTrip(s, reqOf(uint64(i), goodEvent()))
		if err != nil {
			streamErr = err
			break
		}
		switch {
		case resp.Result == agentv1.Result_RESULT_ACCEPTED:
			acc++
		case resp.Reason == agentv1.RejectReason_REJECT_REASON_RATE_LIMITED:
			limited++
		default:
			t.Fatalf("unexpected: %v", resp)
		}
	}
	if acc < 5 || acc > 8 {
		t.Errorf("accepted %d, want about the burst of 5", acc)
	}
	if limited < 20 {
		t.Errorf("rate limited only %d", limited)
	}
	mustCode(t, streamErr, codes.ResourceExhausted)
	waitFor(t, "delivery", func() bool { return e.sink.count() == acc })
	if e.srv.Stats().StreamsClosedLimit < 1 {
		t.Error("the closed-for-limit counter did not move")
	}
}

func TestGlobalRateLimitCoversAllIdentities(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Limits = Limits{GlobalRate: 0.001, GlobalBurst: 3}
	})
	a, b := e.agent("titanops", "earthworm-agent"), e.agent("titanops", "tlapix-agent")
	sa, _ := openStream(t, e.dial(e.clientTLS(&a)))
	sb, _ := openStream(t, e.dial(e.clientTLS(&b)))
	var acc int
	for i := 1; i <= 4; i++ {
		for _, s := range []agentv1.AgentChannelService_IngestClient{sa, sb} {
			resp, err := roundTrip(s, reqOf(uint64(i), goodEvent()))
			if err != nil {
				t.Fatal(err)
			}
			if resp.Result == agentv1.Result_RESULT_ACCEPTED {
				acc++
			} else if resp.Reason != agentv1.RejectReason_REJECT_REASON_RATE_LIMITED {
				t.Fatalf("unexpected %v", resp)
			}
		}
	}
	if acc != 3 {
		t.Fatalf("accepted %d across both identities, want the global burst of 3", acc)
	}
}

func TestFullQueueRejectsWithoutBlockingAndTheEventCanBeRetried(t *testing.T) {
	sink := &recSink{block: make(chan struct{}), entered: make(chan struct{}, 1)}
	e2 := startEnv(t, sink, func(c *Config) { c.Limits = Limits{QueueSize: 2} })
	cert := e2.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e2.dial(e2.clientTLS(&cert)))

	var held []events.Event
	var overloaded events.Event
	start := time.Now()
	for i := 1; i <= 8; i++ {
		ev := goodEvent()
		resp, err := roundTrip(s, reqOf(uint64(i), ev))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Result == agentv1.Result_RESULT_ACCEPTED {
			held = append(held, ev)
		} else if resp.Reason == agentv1.RejectReason_REJECT_REASON_OVERLOADED {
			overloaded = ev
		} else {
			t.Fatalf("unexpected %v", resp)
		}
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("a full queue blocked the stream")
	}
	if overloaded.ID == "" {
		t.Fatal("nothing was rejected as OVERLOADED")
	}
	// One event is in the worker, two in the queue.
	if len(held) < 2 || len(held) > 4 {
		t.Fatalf("accepted %d with a queue of 2 and one worker", len(held))
	}
	close(sink.block)
	waitFor(t, "drain", func() bool { return sink.count() == len(held) })
	// The rejected event was not remembered as seen: sending it again is accepted.
	accepted(t, s, 100, overloaded)
	waitFor(t, "delivery of the retry", func() bool { return sink.count() == len(held)+1 })
}

func TestStreamLimitsPerIdentity(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{MaxStreamsPerIdentity: 1, MaxStreams: 2} })
	a := e.agent("titanops", "earthworm-agent")
	s1, _ := openStream(t, e.dial(e.clientTLS(&a)))
	accepted(t, s1, 1, goodEvent())
	s2, _ := openStream(t, e.dial(e.clientTLS(&a))) // a second connection, same identity
	_, err := roundTrip(s2, reqOf(1, goodEvent()))
	mustCode(t, err, codes.ResourceExhausted)
	if e.srv.Stats().StreamsRefused != 1 {
		t.Fatalf("stats: %+v", e.srv.Stats())
	}
	// Another identity is not affected.
	b := e.agent("titanops", "tlapix-agent")
	s3, _ := openStream(t, e.dial(e.clientTLS(&b)))
	accepted(t, s3, 1, goodEvent())
}

func TestIdleAndLifetimeLimits(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{IdleTimeout: 300 * time.Millisecond} })
	a := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&a)))
	accepted(t, s, 1, goodEvent())
	start := time.Now()
	_, err := s.Recv() // the core closes the idle stream
	mustCode(t, err, codes.DeadlineExceeded)
	if d := time.Since(start); d > 5*time.Second || !strings.Contains(err.Error(), "idle") {
		t.Fatalf("closed after %s by %v: the core did not close it, the client gave up", d, err)
	}

	e2 := newEnv(t, func(c *Config) { c.Limits = Limits{MaxStreamLifetime: 400 * time.Millisecond} })
	a2 := e2.agent("titanops", "earthworm-agent")
	s2, _ := openStream(t, e2.dial(e2.clientTLS(&a2)))
	accepted(t, s2, 1, goodEvent())
	start = time.Now()
	_, err = s2.Recv()
	mustCode(t, err, codes.DeadlineExceeded)
	if d := time.Since(start); d > 5*time.Second || !strings.Contains(err.Error(), "lifetime") {
		t.Fatalf("closed after %s by %v: the core did not close it, the client gave up", d, err)
	}
	if e2.srv.Stats().StreamsClosedLimit != 1 {
		t.Fatalf("stats: %+v", e2.srv.Stats())
	}
}

// The stream ends when the client certificate expires, even if it was valid at connect.
func TestStreamIsClosedWhenTheCertificateExpires(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.ca.issue(t, certOpts{
		URIs: []string{spiffe("titanops", "earthworm-agent")}, NotAfter: time.Now().Add(2500 * time.Millisecond),
	}).tls
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	accepted(t, s, 1, goodEvent())
	start := time.Now()
	_, err := s.Recv()
	mustCode(t, err, codes.Unauthenticated)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("closed after %s", d)
	}
	if !strings.Contains(err.Error(), "expired") {
		t.Fatalf("error: %v", err)
	}
}

func TestOldTLSVersionIsRejected(t *testing.T) {
	e := newEnv(t, nil)
	cert := e.agent("titanops", "earthworm-agent")
	cfg := e.clientTLS(&cert)
	cfg.MaxVersion = tls.VersionTLS12
	if err := attempt(t, e.dial(cfg)); err == nil {
		t.Fatal("TLS 1.2 was accepted")
	}
	waitFor(t, "the handshake failure", func() bool { return e.srv.Stats().HandshakeFailures >= 1 })
	waitFor(t, "the audit record", func() bool { return strings.Contains(e.logs.String(), "tls_version_too_low") })
	if e.sink.count() != 0 {
		t.Fatal("delivered")
	}
	// The same certificate over TLS 1.3 works.
	ok := e.dial(e.clientTLS(&cert))
	s2, _ := openStream(t, ok)
	accepted(t, s2, 1, goodEvent())
}

func TestPlainTCPAndPlainGRPCAreRejected(t *testing.T) {
	e := newEnv(t, nil)
	conn, err := grpc.NewClient(e.addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	s, err := agentv1.NewAgentChannelServiceClient(conn).Ingest(ctx)
	if err == nil {
		_, err = roundTrip(s, reqOf(1, goodEvent()))
	}
	if err == nil {
		t.Fatal("plain gRPC was accepted")
	}
	// A raw HTTP request on the port.
	raw, err := net.Dial("tcp", e.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	_, _ = raw.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"))
	_ = raw.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	if n, _ := raw.Read(buf); n > 0 && bytes.Contains(buf[:n], []byte("HTTP/1.1 200")) {
		t.Fatal("plain HTTP got a 200")
	}
	waitFor(t, "handshake failures", func() bool { return e.srv.Stats().HandshakeFailures >= 2 })
	if e.sink.count() != 0 || e.srv.Stats().StreamsTotal != 0 {
		t.Fatal("a plain connection reached the service")
	}
}

func TestGracefulShutdownDrainsTheQueueAndEndsStreams(t *testing.T) {
	sink := &recSink{block: make(chan struct{}), entered: make(chan struct{}, 1)}
	e := startEnv(t, sink, nil)
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	for i := 1; i <= 3; i++ {
		accepted(t, s, uint64(i), goodEvent())
	}
	<-sink.entered
	done := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		done <- e.srv.Shutdown(ctx)
	}()
	_, err := s.Recv()
	mustCode(t, err, codes.Unavailable)
	select {
	case <-done:
		t.Fatal("Shutdown returned while the queue still had events")
	case <-time.After(200 * time.Millisecond):
	}
	close(sink.block)
	if err := <-done; err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if sink.count() != 3 {
		t.Fatalf("delivered %d of 3 accepted events", sink.count())
	}
	if err := <-e.srvErr; err != nil {
		t.Fatalf("Serve returned %v", err)
	}
	// New connections are refused after the shutdown.
	if c, err := net.DialTimeout("tcp", e.addr, time.Second); err == nil {
		c.Close()
		t.Fatal("the port still accepts connections")
	}
}

func TestShutdownForcesWhenTheSinkIsStuck(t *testing.T) {
	sink := &recSink{block: make(chan struct{}), entered: make(chan struct{}, 1)}
	e := startEnv(t, sink, nil)
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	accepted(t, s, 1, goodEvent())
	<-sink.entered
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := e.srv.Shutdown(ctx)
	if err == nil || time.Since(start) > 10*time.Second {
		t.Fatalf("Shutdown with a stuck sink: err %v after %s", err, time.Since(start))
	}
}

func TestTLSReloadPicksUpNewServerCertificateAndCA(t *testing.T) {
	e := newEnv(t, nil)
	oldAgent := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&oldAgent)))
	accepted(t, s, 1, goodEvent())

	// New CA bundle (old and new CA) and a new server certificate from the new CA.
	newCA := newCA(t, "new-ca")
	bundle := append(append([]byte{}, e.ca.pem...), newCA.pem...)
	sc := newCA.serverCert(t)
	e.writeFiles(sc, bundle)
	if err := e.srv.Reload(); err != nil {
		t.Fatal(err)
	}
	if e.srv.Stats().TLSReloads != 1 {
		t.Fatalf("stats: %+v", e.srv.Stats())
	}
	newAgent := newCA.issue(t, certOpts{URIs: []string{spiffe("titanops", "tlapix-agent")}}).tls

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(newCA.pem) // the client now trusts only the new CA: the server presents the new certificate
	cfg := &tls.Config{RootCAs: pool, ServerName: "ingest.test", MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{newAgent}}
	s2, _ := openStream(t, e.dial(cfg))
	accepted(t, s2, 1, goodEvent())
	// A certificate of the old CA still works (it is in the bundle) on a new connection.
	cfgOld := e.clientTLS(nil)
	cfgOld.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &oldAgent, nil }
	cfgOld.RootCAs = pool
	s3, _ := openStream(t, e.dial(cfgOld))
	accepted(t, s3, 1, goodEvent())

	// Removing the old CA stops new handshakes of its certificates.
	e.writeFiles(sc, newCA.pem)
	if err := e.srv.Reload(); err != nil {
		t.Fatal(err)
	}
	if err := attempt(t, e.dial(cfgOld)); err == nil {
		t.Fatal("a certificate of a removed CA was accepted after the reload")
	}
}

func TestTLSReloadKeepsTheOldConfigurationOnError(t *testing.T) {
	e := newEnv(t, nil)
	if err := writeFile(e.files.ClientCAFile, []byte("not a pem")); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.Reload(); err == nil {
		t.Fatal("a broken CA bundle was accepted")
	}
	if e.srv.Stats().TLSReloadErrors != 1 {
		t.Fatalf("stats: %+v", e.srv.Stats())
	}
	cert := e.agent("titanops", "earthworm-agent")
	s, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	accepted(t, s, 1, goodEvent())
}

func TestPeriodicReload(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.ReloadInterval = 50 * time.Millisecond })
	other := newCA(t, "second")
	e.writeFiles(other.serverCert(t), append(append([]byte{}, e.ca.pem...), other.pem...))
	waitFor(t, "the periodic reload", func() bool { return e.srv.Stats().TLSReloads >= 1 })
}

func TestSessionResumptionIsDisabled(t *testing.T) {
	e := newEnv(t, nil)
	cfg := e.srv.tls.cur.Load().cfg
	if !cfg.SessionTicketsDisabled || cfg.MinVersion != tls.VersionTLS13 || cfg.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Fatalf("TLS policy: tickets disabled %v, min %#x, client auth %v", cfg.SessionTicketsDisabled, cfg.MinVersion, cfg.ClientAuth)
	}
	sc := e.srv.tls.serverConfig()
	if sc.GetConfigForClient == nil || sc.MinVersion != tls.VersionTLS13 || sc.ClientAuth != tls.RequireAndVerifyClientCert {
		t.Fatal("the config handed to gRPC is weaker than the snapshot")
	}
}

// The per-stream bucket binds when the identity and global budgets are large.
func TestStreamRateLimitIsPerStream(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Limits = Limits{StreamRate: 0.001, StreamBurst: 3, IdentityRate: 1000, IdentityBurst: 1000, GlobalRate: 1000, GlobalBurst: 1000}
	})
	a := e.agent("titanops", "earthworm-agent")
	s1, _ := openStream(t, e.dial(e.clientTLS(&a)))
	var acc int
	for i := 1; i <= 6; i++ {
		resp, err := roundTrip(s1, reqOf(uint64(i), goodEvent()))
		if err != nil {
			t.Fatal(err)
		}
		if resp.Result == agentv1.Result_RESULT_ACCEPTED {
			acc++
		}
	}
	if acc != 3 {
		t.Fatalf("accepted %d on one stream, want its burst of 3", acc)
	}
	// Another stream of the same identity has its own bucket.
	s2, _ := openStream(t, e.dial(e.clientTLS(&a)))
	accepted(t, s2, 1, goodEvent())
}

// The total stream cap holds even when no single identity is over its own cap.
func TestTotalStreamCap(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{MaxStreams: 1, MaxStreamsPerIdentity: 1} })
	a, b := e.agent("titanops", "earthworm-agent"), e.agent("titanops", "tlapix-agent")
	s1, _ := openStream(t, e.dial(e.clientTLS(&a)))
	accepted(t, s1, 1, goodEvent())
	s2, _ := openStream(t, e.dial(e.clientTLS(&b)))
	_, err := roundTrip(s2, reqOf(1, goodEvent()))
	mustCode(t, err, codes.ResourceExhausted)
}

// The identity bucket is shared by all streams of a module.
func TestIdentityRateLimitIsSharedAcrossStreams(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Limits = Limits{StreamRate: 1000, StreamBurst: 1000, IdentityRate: 0.001, IdentityBurst: 3, GlobalRate: 1000, GlobalBurst: 1000, MaxStreamsPerIdentity: 2}
	})
	a := e.agent("titanops", "earthworm-agent")
	s1, _ := openStream(t, e.dial(e.clientTLS(&a)))
	s2, _ := openStream(t, e.dial(e.clientTLS(&a)))
	var acc int
	for i := 1; i <= 4; i++ {
		for _, s := range []agentv1.AgentChannelService_IngestClient{s1, s2} {
			resp, err := roundTrip(s, reqOf(uint64(i), goodEvent()))
			if err != nil {
				t.Fatal(err)
			}
			if resp.Result == agentv1.Result_RESULT_ACCEPTED {
				acc++
			}
		}
	}
	if acc != 3 {
		t.Fatalf("accepted %d across two streams of one identity, want its burst of 3", acc)
	}
}

// A new stream on an old connection does not extend how long the connection's identity is
// trusted: the lifetime counts from the connection, which is when the certificate was checked.
func TestLifetimeCountsFromTheConnection(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{MaxStreamLifetime: 1500 * time.Millisecond} })
	a := e.agent("titanops", "earthworm-agent")
	c := e.dial(e.clientTLS(&a))
	s1, _ := openStream(t, c)
	accepted(t, s1, 1, goodEvent())
	time.Sleep(700 * time.Millisecond)
	s2, _ := openStream(t, c) // same connection
	accepted(t, s2, 1, goodEvent())
	start := time.Now()
	_, err := s2.Recv()
	mustCode(t, err, codes.DeadlineExceeded)
	if d := time.Since(start); d > 1150*time.Millisecond {
		t.Fatalf("the second stream lived %s: the lifetime was counted from the stream, not from the connection", d)
	}
}

// MaxConnections caps open connections, also the ones that never finish the handshake. It
// stops the slots from being taken without limit, and gives them back when a connection ends.
func TestMaxConnectionsCapsOpenConnections(t *testing.T) {
	e := newEnv(t, func(c *Config) {
		c.Limits = Limits{MaxConnections: 2, MaxConnectionsPerIdentity: 2, HandshakeTimeout: time.Minute}
	})
	var held []net.Conn
	for i := 0; i < 2; i++ {
		c, err := net.Dial("tcp", e.addr)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	// Both slots are taken by connections that say nothing. A real agent cannot get in.
	cert := e.agent("titanops", "earthworm-agent")
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	s, err := e.dial(e.clientTLS(&cert)).Ingest(ctx)
	if err == nil {
		_ = s.Send(reqOf(1, goodEvent()))
		_, err = s.Recv()
	}
	if err == nil {
		t.Fatal("a third connection got through MaxConnections=2")
	}
	// The slots come back when the connections end.
	for _, c := range held {
		c.Close()
	}
	s2, _ := openStream(t, e.dial(e.clientTLS(&cert)))
	if resp, err := roundTrip(s2, reqOf(1, goodEvent())); err != nil || resp.Result != agentv1.Result_RESULT_ACCEPTED {
		t.Fatalf("after the slots were freed: %v %v", resp, err)
	}
}

// One module cannot hold more than MaxConnectionsPerIdentity connections, so a single
// certificate cannot use every connection slot. Another module is not affected.
func TestMaxConnectionsPerIdentity(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{MaxConnectionsPerIdentity: 2} })
	cert := e.agent("titanops", "earthworm-agent")
	var conns []*grpc.ClientConn
	for i := 0; i < 2; i++ {
		conn, err := grpc.NewClient(e.addr, grpc.WithTransportCredentials(credentials.NewTLS(e.clientTLS(&cert))))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		s, _ := openStream(t, agentv1.NewAgentChannelServiceClient(conn))
		if resp, err := roundTrip(s, reqOf(1, goodEvent())); err != nil || resp.Result != agentv1.Result_RESULT_ACCEPTED {
			t.Fatalf("connection %d: %v %v", i, resp, err)
		}
		conns = append(conns, conn)
	}
	if err := attempt(t, e.dial(e.clientTLS(&cert))); err == nil {
		t.Fatal("a third connection of one module was accepted")
	}
	if got := e.srv.Stats().ConnectionsRefused; got == 0 {
		t.Fatal("ConnectionsRefused not counted")
	}
	other := e.agent("titanops", "tlapix-agent")
	if err := attempt(t, e.dial(e.clientTLS(&other))); err != nil {
		t.Fatalf("another module was affected: %v", err)
	}
	// Closing one connection makes room again.
	conns[0].Close()
	waitFor(t, "a connection slot", func() bool {
		return attempt(t, e.dial(e.clientTLS(&cert))) == nil
	})
}

// A connection without a stream is closed after the idle timeout, so a certificate holder
// cannot park connections.
func TestIdleConnectionIsClosed(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{IdleTimeout: 300 * time.Millisecond} })
	cert := e.agent("titanops", "earthworm-agent")
	s, cancel := openStream(t, e.dial(e.clientTLS(&cert)))
	if _, err := roundTrip(s, reqOf(1, goodEvent())); err != nil {
		t.Fatal(err)
	}
	open := func() int {
		e.srv.mu.Lock()
		defer e.srv.mu.Unlock()
		return e.srv.connsBy["earthworm"]
	}
	if open() != 1 {
		t.Fatalf("open connections: %d", open())
	}
	_ = s.CloseSend()
	cancel()
	waitFor(t, "the idle connection to close", func() bool { return open() == 0 })
}

// A configuration whose rates do not fit the replay cache is logged at start.
func TestStartLogsRatesThatDoNotFitTheReplayCache(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{IdentityRate: 100} })
	if !strings.Contains(e.logs.String(), "do not fit the replay cache") {
		t.Fatalf("no warning:\n%s", e.logs.String())
	}
	d := newEnv(t, nil)
	if strings.Contains(d.logs.String(), "do not fit") {
		t.Fatalf("warning for the defaults:\n%s", d.logs.String())
	}
}
