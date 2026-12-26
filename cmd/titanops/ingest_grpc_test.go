package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/correlation"
	agentchannel "github.com/mercadoalex/titanops/shared/titanops-agentchannel"
	"github.com/mercadoalex/titanops/shared/titanops-agentchannel/client"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// --- configuration ---------------------------------------------------------------------

func envFrom(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func validIngestEnv() map[string]string {
	return map[string]string{
		envIngestEnabled:      "true",
		envIngestCertFile:     "/etc/titanops/ingest-tls/tls.crt",
		envIngestKeyFile:      "/etc/titanops/ingest-tls/tls.key",
		envIngestClientCAFile: "/etc/titanops/ingest-tls/ca.crt",
		envIngestTrustDomain:  "cluster-a.titanops.local",
		envIngestIdentities:   "titanops/earthworm-agent=earthworm,titanops/tlapix-agent=tlapix",
	}
}

func TestIngestGRPCIsOffByDefault(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"nothing set":        nil,
		"empty":              {envIngestEnabled: ""},
		"false":              {envIngestEnabled: "false"},
		"settings but false": {envIngestEnabled: "false", envIngestIdentities: "garbage", envIngestQueueSize: "x"},
	} {
		c, err := loadIngestGRPCConfig(envFrom(env))
		if err != nil || c.Enabled {
			t.Errorf("%s: enabled=%v err=%v", name, c.Enabled, err)
		}
	}
	cfg, err := loadConfig(envFrom(nil))
	if err != nil || cfg.IngestGRPC.Enabled {
		t.Fatalf("loadConfig defaults: %+v %v", cfg.IngestGRPC, err)
	}
}

func TestIngestGRPCEnabledRequiresEverything(t *testing.T) {
	c, err := loadIngestGRPCConfig(envFrom(validIngestEnv()))
	if err != nil || !c.Enabled || c.Addr != ":9443" || len(c.Policy.Modules) != 2 {
		t.Fatalf("valid: %+v %v", c, err)
	}
	for _, name := range []string{envIngestCertFile, envIngestKeyFile, envIngestClientCAFile, envIngestTrustDomain, envIngestIdentities} {
		env := validIngestEnv()
		delete(env, name)
		if _, err := loadIngestGRPCConfig(envFrom(env)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("without %s: %v", name, err)
		}
		// Through loadConfig too: the process does not start.
		if _, err := loadConfig(envFrom(env)); err == nil {
			t.Errorf("loadConfig accepted a channel without %s", name)
		}
	}
}

func TestIngestGRPCRejectsInvalidValues(t *testing.T) {
	bad := map[string]map[string]string{
		envIngestEnabled:           {envIngestEnabled: "yes"},
		envIngestAddr:              {envIngestAddr: "9443"},
		envIngestIdentities:        {envIngestIdentities: "titanops/a"},
		envIngestTrustDomain:       {envIngestTrustDomain: "Not A Domain"},
		envIngestReloadInterval:    {envIngestReloadInterval: "soon"},
		envIngestMaxStreamsPerID:   {envIngestMaxStreamsPerID: "0"},
		envIngestIdentityRate:      {envIngestIdentityRate: "-1"},
		envIngestIdentityBurst:     {envIngestIdentityBurst: "NaN"},
		envIngestGlobalRate:        {envIngestGlobalRate: "fast"},
		envIngestGlobalBurst:       {envIngestGlobalBurst: "0"},
		envIngestMaxStreamLifetime: {envIngestMaxStreamLifetime: "-5m"},
		envIngestIdleTimeout:       {envIngestIdleTimeout: "0s"},
		envIngestQueueSize:         {envIngestQueueSize: "lots"},
	}
	for name, override := range bad {
		env := validIngestEnv()
		for k, v := range override {
			env[k] = v
		}
		if _, err := loadIngestGRPCConfig(envFrom(env)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: error %v does not name the variable", name, err)
		}
	}
	// Reserved and unknown modules, and one module twice, cannot be mapped.
	for _, ids := range []string{"ns/a=correlation", "ns/a=titanops", "ns/a=nope", "ns/a=earthworm,ns/b=earthworm"} {
		env := validIngestEnv()
		env[envIngestIdentities] = ids
		if _, err := loadIngestGRPCConfig(envFrom(env)); err == nil {
			t.Errorf("mapping %q accepted", ids)
		}
	}
}

func TestIngestGRPCLimitsReachTheServerConfig(t *testing.T) {
	env := validIngestEnv()
	env[envIngestIdentityRate], env[envIngestIdentityBurst] = "7", "9"
	env[envIngestGlobalRate], env[envIngestGlobalBurst] = "70", "90"
	env[envIngestMaxStreamsPerID], env[envIngestQueueSize] = "2", "33"
	env[envIngestMaxStreamLifetime], env[envIngestIdleTimeout], env[envIngestReloadInterval] = "30m", "2m", "10s"
	c, err := loadIngestGRPCConfig(envFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	l := c.Limits
	if l.IdentityRate != 7 || l.IdentityBurst != 9 || l.GlobalRate != 70 || l.GlobalBurst != 90 || l.MaxStreamsPerIdentity != 2 ||
		l.QueueSize != 33 || l.MaxStreamLifetime != 30*time.Minute || l.IdleTimeout != 2*time.Minute || c.ReloadInterval != 10*time.Second {
		t.Fatalf("limits: %+v reload %s", l, c.ReloadInterval)
	}
}

// --- end to end with the real engine ----------------------------------------------------

type pki struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newPKI(t *testing.T) *pki {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := x509.ParseCertificate(der)
	return &pki{cert: c, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue writes tls.crt and tls.key into dir. A "" uri makes a server certificate.
func (p *pki) issue(t *testing.T, dir, uri string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "t"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	if uri == "" {
		tmpl.DNSNames = []string{"ingest.test"}
		tmpl.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	} else {
		u, _ := url.Parse(uri)
		tmpl.URIs = []*url.URL{u}
		tmpl.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, p.cert, &key.PublicKey, p.key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	write := func(name string, b []byte) {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("tls.crt", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	write("tls.key", pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}))
	write("ca.crt", p.pem)
}

type channelEnv struct {
	engine *correlation.Engine
	rec    *correlation.RecordingExecutor
	ch     *ingestGRPC
	addr   string
	ca     *pki
	cfg    IngestGRPCConfig
}

func startChannel(t *testing.T) *channelEnv {
	t.Helper()
	ca := newPKI(t)
	srvDir := t.TempDir()
	ca.issue(t, srvDir, "")
	rec := &correlation.RecordingExecutor{}
	ec := correlation.DefaultConfig()
	ec.ConfidenceThreshold = 30
	ec.AutoActions = []correlation.AutoActionConfig{{Type: "isolate_pod", Enabled: true}}
	engine, err := correlation.NewEngine(ec, nil, rec)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{
		envIngestEnabled:        "true",
		envIngestCertFile:       filepath.Join(srvDir, "tls.crt"),
		envIngestKeyFile:        filepath.Join(srvDir, "tls.key"),
		envIngestClientCAFile:   filepath.Join(srvDir, "ca.crt"),
		envIngestTrustDomain:    "cluster-a.titanops.local",
		envIngestIdentities:     "titanops/earthworm-agent=earthworm,titanops/tlapix-agent=tlapix",
		envIngestReloadInterval: "1h",
	}
	cfg, err := loadIngestGRPCConfig(envFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ch, err := startIngestGRPC(cfg, engine, ln)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = ch.stop(ctx)
	})
	return &channelEnv{engine: engine, rec: rec, ch: ch, addr: ln.Addr().String(), ca: ca, cfg: cfg}
}

func (c *channelEnv) agent(t *testing.T, sa string) *client.Client {
	t.Helper()
	dir := t.TempDir()
	c.ca.issue(t, dir, "spiffe://cluster-a.titanops.local/ns/titanops/sa/"+sa)
	cl, err := client.Dial(client.Config{Address: c.addr, ServerName: "ingest.test",
		CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key"), CAFile: filepath.Join(dir, "ca.crt")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	return cl
}

func agentEvent(claimedModule, node, pod string, trust events.TrustLevel) events.Event {
	return events.Event{
		SchemaVersion: events.SchemaVersion, ID: events.NewUUIDv7(), Time: time.Now(),
		Type: "earthworm.anomaly", Severity: events.SeverityHigh,
		Source: events.Source{Module: claimedModule, Instance: "other-pod"}, TrustLevel: trust,
		Subject: events.Subject{Node: node, Pod: pod, Namespace: "default"},
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// One authenticated module, however many events and whatever module names the bodies claim,
// is one module for the engine: no incident group, no action.
func TestOneAuthenticatedModuleCannotTriggerAnAction(t *testing.T) {
	c := startChannel(t)
	cl := c.agent(t, "earthworm-agent")
	ctx := context.Background()
	// The first event claims tlapix and internal, the second claims correlation: the module
	// that would make a second trusted module for the guard.
	for _, ev := range []events.Event{
		agentEvent("tlapix", "node-1", "pod-a", events.TrustInternal),
		agentEvent("correlation", "node-1", "pod-a", events.TrustInternal),
		agentEvent("titanops", "node-1", "pod-a", events.TrustChannelAuthenticated),
	} {
		if res, err := cl.Send(ctx, ev); err != nil || !res.Accepted {
			t.Fatalf("%+v %v", res, err)
		}
	}
	waitUntil(t, "delivery to the engine", func() bool { return c.ch.srv.Stats().DeliveredToEngine == 3 })
	incs, err := c.engine.Correlate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(incs) != 0 || len(c.rec.Executed) != 0 {
		t.Fatalf("incidents %d, actions %d from one module", len(incs), len(c.rec.Executed))
	}
	// The module in the window is the identity's, never a claim.
	incs, _ = c.engine.GetIncidents(ctx, correlation.IncidentFilter{})
	if len(incs) != 0 {
		t.Fatalf("incidents: %d", len(incs))
	}
}

func TestEventsEnterTheEngineAsChannelAuthenticatedWithTheCertificateModule(t *testing.T) {
	c := startChannel(t)
	ctx := context.Background()
	ew, tl := c.agent(t, "earthworm-agent"), c.agent(t, "tlapix-agent")
	// Spoofed claims in the body: each agent claims to be the other, and "internal".
	for _, step := range []struct {
		cl    *client.Client
		claim string
	}{{ew, "tlapix"}, {tl, "earthworm"}} {
		res, err := step.cl.Send(ctx, agentEvent(step.claim, "node-1", "pod-a", events.TrustInternal))
		if err != nil || !res.Accepted {
			t.Fatalf("%+v %v", res, err)
		}
	}
	waitUntil(t, "delivery", func() bool { return c.ch.srv.Stats().DeliveredToEngine == 2 })
	incs, err := c.engine.Correlate(ctx)
	if err != nil || len(incs) != 1 {
		t.Fatalf("Correlate: %d incidents, %v", len(incs), err)
	}
	inc := incs[0]
	for _, ev := range inc.ContributingEvents {
		if ev.TrustLevel != events.TrustChannelAuthenticated || ev.Source.Instance != "" {
			t.Errorf("event stored with trust %q instance %q", ev.TrustLevel, ev.Source.Instance)
		}
	}
	if inc.ModuleTrust["earthworm"] != events.TrustChannelAuthenticated || inc.ModuleTrust["tlapix"] != events.TrustChannelAuthenticated || len(inc.ModuleTrust) != 2 {
		t.Fatalf("module trust: %v", inc.ModuleTrust)
	}
}

// Documents the current rule and its limit: two distinct authenticated modules satisfy the
// engine guard (MinTrustedModules = 2). With one identity per module (ADR 0004) the theft of
// two certificates is therefore enough, which docs/agent-channel.md states as a residual risk.
// The production action executor does not exist yet, so nothing disruptive runs today.
func TestTwoAuthenticatedModulesSatisfyTheEngineGuard(t *testing.T) {
	c := startChannel(t)
	ctx := context.Background()
	for _, sa := range []string{"earthworm-agent", "tlapix-agent"} {
		if res, err := c.agent(t, sa).Send(ctx, agentEvent("x", "node-1", "pod-a", events.TrustUnauthenticated)); err != nil || !res.Accepted {
			t.Fatalf("%+v %v", res, err)
		}
	}
	waitUntil(t, "delivery", func() bool { return c.ch.srv.Stats().DeliveredToEngine == 2 })
	incs, _ := c.engine.Correlate(ctx)
	if len(incs) != 1 || len(incs[0].TrustedModules) != 2 || !incs[0].ActionExecuted || len(c.rec.Executed) != 1 {
		t.Fatalf("incidents %+v", incs)
	}
}

func TestEngineIngestStillRefusesWhatTheChannelCarries(t *testing.T) {
	c := startChannel(t)
	ev := agentEvent("earthworm", "n", "p", events.TrustChannelAuthenticated)
	if err := c.engine.Ingest(context.Background(), ev); err == nil {
		t.Fatal("Engine.Ingest accepted a non-internal event")
	}
}

func TestFakeAgentWithoutACertificateNeverReachesTheEngine(t *testing.T) {
	c := startChannel(t)
	dir := t.TempDir()
	// A client that trusts the core's CA but presents a certificate of another CA, with the
	// right identity name: refused at the handshake.
	other := newPKI(t)
	other.issue(t, dir, "spiffe://cluster-a.titanops.local/ns/titanops/sa/earthworm-agent") // right name, wrong CA
	if err := os.WriteFile(filepath.Join(dir, "ca.crt"), c.ca.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	cl, err := client.Dial(client.Config{Address: c.addr, ServerName: "ingest.test",
		CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key"), CAFile: filepath.Join(dir, "ca.crt")})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if res, err := cl.Send(ctx, agentEvent("earthworm", "n", "p", events.TrustInternal)); err == nil {
		t.Fatalf("a certificate from another CA was served: %+v", res)
	}
	if s := c.ch.srv.Stats(); s.EventsAccepted != 0 || s.DeliveredToEngine != 0 {
		t.Fatalf("stats: %+v", s)
	}
}

// --- run() -------------------------------------------------------------------------------

func TestRunFailsClosedWhenTheChannelIsEnabledWithBrokenTLS(t *testing.T) {
	t.Setenv("TITANOPS_GATEWAY_AUTH", "disabled")
	t.Setenv("TITANOPS_MODE", "mock")
	t.Setenv("TITANOPS_HTTP_ADDR", "127.0.0.1:0")
	for k, v := range validIngestEnv() { // the files do not exist
		t.Setenv(k, v)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	err := run(context.Background(), ln, runHooks{})
	if err == nil || !strings.Contains(err.Error(), "agent channel") {
		t.Fatalf("run with missing TLS files: %v", err)
	}
	// Enabled with no identity mapping: the configuration step refuses.
	t.Setenv(envIngestIdentities, "")
	ln2, _ := net.Listen("tcp", "127.0.0.1:0")
	if err := run(context.Background(), ln2, runHooks{}); err == nil || !strings.Contains(err.Error(), envIngestIdentities) {
		t.Fatalf("run without a mapping: %v", err)
	}
}

func TestRunServesTheChannelAndStopsItOnShutdown(t *testing.T) {
	ca := newPKI(t)
	srvDir := t.TempDir()
	ca.issue(t, srvDir, "")
	t.Setenv("TITANOPS_GATEWAY_AUTH", "disabled")
	t.Setenv("TITANOPS_MODE", "mock")
	t.Setenv("TITANOPS_HTTP_ADDR", "127.0.0.1:0")
	for k, v := range validIngestEnv() {
		t.Setenv(k, v)
	}
	t.Setenv(envIngestCertFile, filepath.Join(srvDir, "tls.crt"))
	t.Setenv(envIngestKeyFile, filepath.Join(srvDir, "tls.key"))
	t.Setenv(envIngestClientCAFile, filepath.Join(srvDir, "ca.crt"))

	httpLn, _ := net.Listen("tcp", "127.0.0.1:0")
	ingestLn, _ := net.Listen("tcp", "127.0.0.1:0")
	ready := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, httpLn, runHooks{ingestListener: ingestLn, beforeReady: func() { close(ready) }})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("run returned early: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("not ready")
	}

	agentDir := t.TempDir()
	ca.issue(t, agentDir, "spiffe://cluster-a.titanops.local/ns/titanops/sa/earthworm-agent")
	cl, err := client.Dial(client.Config{Address: ingestLn.Addr().String(), ServerName: "ingest.test",
		CertFile: filepath.Join(agentDir, "tls.crt"), KeyFile: filepath.Join(agentDir, "tls.key"), CAFile: filepath.Join(agentDir, "ca.crt")})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	sctx, scancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer scancel()
	if res, err := cl.Send(sctx, agentEvent("tlapix", "node-1", "pod-a", events.TrustInternal)); err != nil || !res.Accepted {
		t.Fatalf("%+v %v", res, err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("run did not return")
	}
	if c, err := net.DialTimeout("tcp", ingestLn.Addr().String(), time.Second); err == nil {
		c.Close()
		t.Fatal("the agent channel still accepts connections after shutdown")
	}
}

func TestIngestGRPCReplayLimitsAndStreamRateDefault(t *testing.T) {
	env := validIngestEnv()
	env[envIngestReplayMax], env[envIngestReplayMaxPerID] = "1000", "100"
	c, err := loadIngestGRPCConfig(envFrom(env))
	if err != nil {
		t.Fatal(err)
	}
	if c.Limits.ReplayMaxEntries != 1000 || c.Limits.ReplayMaxPerIdentity != 100 {
		t.Fatalf("%+v", c.Limits)
	}
	for _, k := range []string{envIngestReplayMax, envIngestReplayMaxPerID} {
		bad := validIngestEnv()
		bad[k] = "0"
		if _, err := loadIngestGRPCConfig(envFrom(bad)); err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=0: %v", k, err)
		}
	}
	// With the rate variables unset, a stream gets the identity budget, not a smaller one.
	got, err := loadIngestGRPCConfig(envFrom(validIngestEnv()))
	if err != nil {
		t.Fatal(err)
	}
	eff := got.Limits
	if eff.StreamRate != 0 || eff.IdentityRate != 0 {
		t.Fatalf("unset variables must stay unset for the library defaults: %+v", eff)
	}
	if l := agentchannel.DefaultLimits(); l.StreamRate != l.IdentityRate || l.StreamBurst != l.IdentityBurst {
		t.Fatalf("stream %g/%g identity %g/%g", l.StreamRate, l.StreamBurst, l.IdentityRate, l.IdentityBurst)
	}
}

// A client that keeps its connection open after the GOAWAY must not hold the shutdown for the
// whole process deadline: the channel stops within ingestStopBudget and the caller keeps the
// rest of its time for the modules and the HTTP server.
func TestAgentChannelStopHasItsOwnBudget(t *testing.T) {
	old := ingestStopBudget
	ingestStopBudget = 700 * time.Millisecond
	defer func() { ingestStopBudget = old }()

	env := startChannel(t)
	dir := t.TempDir()
	env.ca.issue(t, dir, "spiffe://cluster-a.titanops.local/ns/titanops/sa/earthworm-agent")
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(env.ca.pem)
	conn, err := tls.Dial("tcp", env.addr, &tls.Config{RootCAs: pool, ServerName: "ingest.test", MinVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2"}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// HTTP/2 preface and an empty SETTINGS frame, then silence: the connection is never closed.
	if _, err := conn.Write([]byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n\x00\x00\x00\x04\x00\x00\x00\x00\x00")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	err = env.ch.stop(ctx)
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("stop took %s with a 700ms budget", d)
	}
	if err == nil {
		t.Fatal("a forced stop returned no error")
	}
	if ctx.Err() != nil || time.Until(deadlineOf(ctx)) < 20*time.Second {
		t.Fatal("the channel used the caller's whole deadline")
	}
}

func deadlineOf(ctx context.Context) time.Time { d, _ := ctx.Deadline(); return d }
