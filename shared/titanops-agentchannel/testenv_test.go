package agentchannel

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	agentv1 "github.com/mercadoalex/titanops/shared/titanops-agentchannel/gen/titanops/agent/v1"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Every key and certificate in these tests is generated in memory at run time. Nothing
// secret is committed.

const testTrustDomain = "cluster-a.titanops.local"

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

func newCA(t testing.TB, cn string) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

type certOpts struct {
	URIs       []string
	DNS        []string
	Emails     []string
	IPs        []net.IP
	NotBefore  time.Time
	NotAfter   time.Time
	IsCA       bool
	ExtUsage   []x509.ExtKeyUsage // nil means client auth
	ServerCert bool
}

type issued struct {
	tls     tls.Certificate
	certPEM []byte
	keyPEM  []byte
}

func (ca *testCA) issue(t testing.TB, o certOpts) issued {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if o.NotBefore.IsZero() {
		o.NotBefore = time.Now().Add(-time.Hour)
	}
	if o.NotAfter.IsZero() {
		o.NotAfter = time.Now().Add(time.Hour)
	}
	if o.ExtUsage == nil {
		o.ExtUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	tmpl := &x509.Certificate{
		SerialNumber: new(big.Int).SetUint64(uint64(time.Now().UnixNano())), Subject: pkix.Name{CommonName: "test"},
		NotBefore: o.NotBefore, NotAfter: o.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: o.ExtUsage, DNSNames: o.DNS, EmailAddresses: o.Emails, IPAddresses: o.IPs,
	}
	if o.IsCA {
		tmpl.IsCA, tmpl.BasicConstraintsValid = true, true
		tmpl.KeyUsage |= x509.KeyUsageCertSign
	}
	for _, u := range o.URIs {
		pu, err := url.Parse(u)
		if err != nil {
			t.Fatal(err)
		}
		tmpl.URIs = append(tmpl.URIs, pu)
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return issued{tls: pair, certPEM: certPEM, keyPEM: keyPEM}
}

func (ca *testCA) serverCert(t testing.TB) issued {
	return ca.issue(t, certOpts{DNS: []string{"ingest.test"}, IPs: []net.IP{net.ParseIP("127.0.0.1")},
		ExtUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
}

func spiffe(ns, sa string) string { return "spiffe://" + testTrustDomain + "/ns/" + ns + "/sa/" + sa }

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// recSink records the events that reach the engine side.
type recSink struct {
	mu      sync.Mutex
	got     []events.Event
	ids     []events.Identity
	block   chan struct{} // if set, IngestWire waits for it to close
	entered chan struct{} // receives one value per call, if set
}

func (r *recSink) IngestWire(ctx context.Context, e events.Event, id events.Identity) error {
	if r.entered != nil {
		select {
		case r.entered <- struct{}{}:
		default:
		}
	}
	if r.block != nil {
		select {
		case <-r.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, e)
	r.ids = append(r.ids, id)
	return nil
}

func (r *recSink) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.got)
}

func (r *recSink) events() []events.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.Event(nil), r.got...)
}

type env struct {
	t      *testing.T
	ca     *testCA
	dir    string
	files  TLSFiles
	sink   *recSink
	srv    *Server
	addr   string
	logs   *syncBuf
	srvErr chan error
}

// newEnv starts a server on a loopback port with a mapping for two modules:
// titanops/earthworm-agent -> earthworm and titanops/tlapix-agent -> tlapix.
func newEnv(t *testing.T, mutate func(*Config)) *env {
	t.Helper()
	return startEnv(t, &recSink{}, mutate)
}

// startEnv is newEnv with a sink chosen by the test.
func startEnv(t *testing.T, sink *recSink, mutate func(*Config)) *env {
	t.Helper()
	e := &env{t: t, ca: newCA(t, "test-ca"), dir: t.TempDir(), sink: sink, logs: &syncBuf{}, srvErr: make(chan error, 1)}
	sc := e.ca.serverCert(t)
	e.files = TLSFiles{
		CertFile: filepath.Join(e.dir, "tls.crt"), KeyFile: filepath.Join(e.dir, "tls.key"), ClientCAFile: filepath.Join(e.dir, "ca.crt"),
	}
	e.writeFiles(sc, e.ca.pem)
	cfg := Config{
		Policy: IdentityPolicy{TrustDomain: testTrustDomain, Modules: map[ServiceAccount]string{
			{Namespace: "titanops", Name: "earthworm-agent"}: "earthworm",
			{Namespace: "titanops", Name: "tlapix-agent"}:    "tlapix",
		}},
		TLS:            e.files,
		ReloadInterval: -1,
		Logger:         slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelInfo})),
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv, err := New(cfg, e.sink)
	if err != nil {
		t.Fatal(err)
	}
	e.srv = srv
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.addr = lis.Addr().String()
	go func() { e.srvErr <- srv.Serve(lis) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return e
}

func (e *env) writeFiles(server issued, caPEM []byte) {
	e.t.Helper()
	for path, data := range map[string][]byte{e.files.CertFile: server.certPEM, e.files.KeyFile: server.keyPEM, e.files.ClientCAFile: caPEM} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			e.t.Fatal(err)
		}
	}
}

// clientTLS returns a TLS config that trusts the test CA. cert may be nil (no client cert).
func (e *env) clientTLS(cert *tls.Certificate) *tls.Config {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(e.ca.pem)
	cfg := &tls.Config{RootCAs: pool, ServerName: "ingest.test", MinVersion: tls.VersionTLS12}
	if cert != nil {
		cfg.Certificates = []tls.Certificate{*cert}
	}
	return cfg
}

func (e *env) dial(cfg *tls.Config) agentv1.AgentChannelServiceClient {
	e.t.Helper()
	conn, err := grpc.NewClient(e.addr, grpc.WithTransportCredentials(credentials.NewTLS(cfg)))
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { conn.Close() })
	return agentv1.NewAgentChannelServiceClient(conn)
}

// agent issues a valid client certificate for a ServiceAccount of the trust domain.
func (e *env) agent(ns, sa string) tls.Certificate {
	return e.ca.issue(e.t, certOpts{URIs: []string{spiffe(ns, sa)}}).tls
}

// openStream opens an Ingest stream and returns it with a cancel func.
func openStream(t *testing.T, c agentv1.AgentChannelServiceClient) (agentv1.AgentChannelService_IngestClient, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	s, err := c.Ingest(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	return s, cancel
}

// roundTrip sends one request and returns the response, or the stream error.
func roundTrip(s agentv1.AgentChannelService_IngestClient, req *agentv1.IngestRequest) (*agentv1.IngestResponse, error) {
	if err := s.Send(req); err != nil {
		// The real reason is on Recv.
		if _, rerr := s.Recv(); rerr != nil {
			return nil, rerr
		}
		return nil, err
	}
	return s.Recv()
}

func goodEvent() events.Event {
	return events.Event{
		SchemaVersion: events.SchemaVersion, ID: events.NewUUIDv7(), Time: time.Now().Add(-time.Second),
		Type: "earthworm.heartbeat.missed", Severity: events.SeverityHigh,
		Source:  Source0("earthworm"),
		Subject: events.Subject{Namespace: "payments", Node: "node-a", Pod: "api-7d9f"},
		Evidence: []events.Evidence{{Kind: "heartbeat_gap", Summary: "no heartbeat for 45s",
			Attributes: map[string]string{"gap_seconds": "45"}}},
	}
}

// Source0 builds a Source with a module claim and no instance.
func Source0(module string) events.Source { return events.Source{Module: module} }

func reqOf(seq uint64, e events.Event) *agentv1.IngestRequest {
	return &agentv1.IngestRequest{Seq: seq, Payload: &agentv1.IngestRequest_Event{Event: events.ToProto(e)}}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func writeFile(path string, data []byte) error { return os.WriteFile(path, data, 0o600) }
