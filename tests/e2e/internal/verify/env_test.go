package verify

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	agentchannel "github.com/mercadoalex/titanops/shared/titanops-agentchannel"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Every key and certificate here is generated in memory at test time. Nothing secret is
// committed.

const trustDomain = "e2e.titanops.test"

type testCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  []byte
}

var serialCounter struct {
	sync.Mutex
	n int64
}

func nextSerial() *big.Int {
	serialCounter.Lock()
	defer serialCounter.Unlock()
	serialCounter.n++
	return big.NewInt(1000 + serialCounter.n)
}

func newCA(t testing.TB, cn string) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: nextSerial(), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	return &testCA{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

// issue writes <name>.crt and <name>.key into dir. uri == "" makes a server certificate.
func (ca *testCA) issue(t testing.TB, dir, name, uri string) {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: nextSerial(), Subject: pkix.Name{CommonName: "t"},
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
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	for ext, b := range map[string][]byte{
		".crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		".key": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name+ext), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

type recSink struct {
	mu  sync.Mutex
	got []events.Event
	ids []events.Identity
}

func (r *recSink) IngestWire(_ context.Context, e events.Event, id events.Identity) error {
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

func (r *recSink) snapshot() ([]events.Event, []events.Identity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]events.Event(nil), r.got...), append([]events.Identity(nil), r.ids...)
}

// channel is an in-process agent channel server with two mapped identities:
// titanops/earthworm-agent -> earthworm and quack-system/quack-sa -> quack.
type channel struct {
	t    *testing.T
	ca   *testCA
	dir  string // CA bundle (ca.crt), server files (tls.crt, tls.key)
	sink *recSink
	srv  *agentchannel.Server
	addr string
	tls  agentchannel.TLSFiles
}

func startChannel(t *testing.T) *channel {
	t.Helper()
	c := &channel{t: t, ca: newCA(t, "e2e-ca"), dir: t.TempDir(), sink: &recSink{}}
	c.ca.issue(t, c.dir, "tls", "")
	c.writeCA(c.dir, "ca.crt", c.ca)
	c.tls = agentchannel.TLSFiles{CertFile: filepath.Join(c.dir, "tls.crt"), KeyFile: filepath.Join(c.dir, "tls.key"), ClientCAFile: filepath.Join(c.dir, "ca.crt")}
	srv, err := agentchannel.New(agentchannel.Config{
		Policy: agentchannel.IdentityPolicy{TrustDomain: trustDomain, Modules: map[agentchannel.ServiceAccount]string{
			{Namespace: "titanops", Name: "earthworm-agent"}: "earthworm",
			{Namespace: "quack-system", Name: "quack-sa"}:    "quack",
		}},
		TLS: c.tls, ReloadInterval: 200 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, c.sink)
	if err != nil {
		t.Fatal(err)
	}
	c.srv = srv
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c.addr = ln.Addr().String()
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return c
}

func (c *channel) writeCA(dir, name string, ca *testCA) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), ca.pem, 0o600); err != nil {
		c.t.Fatal(err)
	}
}

// agentFiles issues a client certificate of the core's CA for ns/sa and returns the flags
// that point at it (and at the CA bundle that verifies the core).
func (c *channel) agentFlags(ns, sa string) []string {
	return c.flagsFor(c.ca, ns, sa)
}

// flagsFor issues the client certificate from issuer, which may be another CA, while the
// --ca flag always names the core's CA (the client must still trust the core).
func (c *channel) flagsFor(issuer *testCA, ns, sa string) []string {
	c.t.Helper()
	dir := c.t.TempDir()
	issuer.issue(c.t, dir, "client", "spiffe://"+trustDomain+"/ns/"+ns+"/sa/"+sa)
	return []string{"--addr", c.addr, "--server-name", "ingest.test",
		"--cert", filepath.Join(dir, "client.crt"), "--key", filepath.Join(dir, "client.key"),
		"--ca", filepath.Join(c.dir, "ca.crt")}
}

// noCertFlags connects without a client certificate.
func (c *channel) noCertFlags() []string {
	return []string{"--addr", c.addr, "--server-name", "ingest.test", "--ca", filepath.Join(c.dir, "ca.crt")}
}

// run calls Run and returns the exit code and the stdout line.
func run(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	code := Run(ctx, args, &out, &errb)
	line := strings.TrimSpace(out.String())
	if strings.Count(line, "\n") != 0 {
		t.Fatalf("more than one result line: %q", line)
	}
	return code, line
}

func wantPass(t *testing.T, code int, line, scenario string) {
	t.Helper()
	if code != ExitPass || !strings.HasPrefix(line, "E2E-PASS "+scenario) {
		t.Fatalf("want E2E-PASS %s, got exit %d %q", scenario, code, line)
	}
}

func wantFail(t *testing.T, code int, line, scenario, contains string) {
	t.Helper()
	if code != ExitFail || !strings.HasPrefix(line, "E2E-FAIL "+scenario+": ") || !strings.Contains(line, contains) {
		t.Fatalf("want E2E-FAIL %s containing %q, got exit %d %q", scenario, contains, code, line)
	}
}

func cat(parts ...[]string) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}
