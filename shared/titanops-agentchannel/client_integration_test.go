package agentchannel

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/mercadoalex/titanops/shared/titanops-agentchannel/client"
)

// writeAgent writes a client certificate and key for a ServiceAccount into dir and returns a
// client config that uses them.
func (e *env) writeAgent(dir, ns, sa string) client.Config {
	e.t.Helper()
	is := e.ca.issue(e.t, certOpts{URIs: []string{spiffe(ns, sa)}})
	cfg := client.Config{
		Address: e.addr, ServerName: "ingest.test",
		CertFile: filepath.Join(dir, "tls.crt"), KeyFile: filepath.Join(dir, "tls.key"), CAFile: filepath.Join(dir, "ca.crt"),
	}
	for p, b := range map[string][]byte{cfg.CertFile: is.certPEM, cfg.KeyFile: is.keyPEM, cfg.CAFile: e.ca.pem} {
		if err := writeFile(p, b); err != nil {
			e.t.Fatal(err)
		}
	}
	return cfg
}

func TestReferenceClientSendsAndTheCoreOverridesTheModule(t *testing.T) {
	e := newEnv(t, nil)
	dir := t.TempDir()
	c, err := client.Dial(e.writeAgent(dir, "titanops", "tlapix-agent"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	ev := goodEvent() // claims module earthworm
	res, err := c.Send(ctx, ev)
	if err != nil || !res.Accepted {
		t.Fatalf("%+v %v", res, err)
	}
	res, err = c.Send(ctx, ev) // the same event id again
	if err != nil || res.Accepted || res.Reason != "DUPLICATE" || res.Retryable {
		t.Fatalf("duplicate: %+v %v", res, err)
	}
	bad := goodEvent()
	bad.Type = "NOT A TYPE"
	res, err = c.Send(ctx, bad)
	if err != nil || res.Accepted || res.Reason != "INVALID_EVENT" || res.Retryable {
		t.Fatalf("invalid: %+v %v", res, err)
	}
	waitFor(t, "delivery", func() bool { return e.sink.count() == 1 })
	if got := e.sink.events()[0]; got.Source.Module != "tlapix" {
		t.Fatalf("module %q: the claim of the event won over the certificate", got.Source.Module)
	}
}

// A renewed certificate in the files is used by the next stream, without restarting the client.
func TestReferenceClientPicksUpARenewedCertificate(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Limits = Limits{MaxStreamLifetime: 600 * time.Millisecond} })
	dir := t.TempDir()
	cfg := e.writeAgent(dir, "titanops", "earthworm-agent")
	c, err := client.Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if res, err := c.Send(ctx, goodEvent()); err != nil || !res.Accepted {
		t.Fatalf("%+v %v", res, err)
	}
	e.writeAgent(dir, "titanops", "tlapix-agent") // "renewal": new certificate, other identity
	// The core ends the old stream at its lifetime limit. The client reconnects on the next Send.
	deadline := time.Now().Add(15 * time.Second)
	for {
		res, err := c.Send(ctx, goodEvent())
		if err == nil && res.Accepted {
			if evs := e.sink.events(); evs[len(evs)-1].Source.Module == "tlapix" {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the client never presented the renewed certificate")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestReferenceClientRefusesAnUnexpectedServerName(t *testing.T) {
	e := newEnv(t, nil)
	cfg := e.writeAgent(t.TempDir(), "titanops", "earthworm-agent")
	cfg.ServerName = "other.example"
	c, err := client.Dial(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if res, err := c.Send(ctx, goodEvent()); err == nil {
		t.Fatalf("a server with another name was trusted: %+v", res)
	}
	if e.sink.count() != 0 {
		t.Fatal("delivered")
	}
}

func TestReferenceClientConfigIsValidated(t *testing.T) {
	if _, err := client.Dial(client.Config{}); err == nil {
		t.Error("empty config accepted")
	}
	dir := t.TempDir()
	e := newEnv(t, nil)
	cfg := e.writeAgent(dir, "titanops", "earthworm-agent")
	cfg.CAFile = cfg.KeyFile
	if _, err := client.Dial(cfg); err == nil {
		t.Error("a CA file that is not a certificate was accepted")
	}
}

func TestReferenceClientHonoursContext(t *testing.T) {
	e := newEnv(t, nil)
	c, err := client.Dial(e.writeAgent(t.TempDir(), "titanops", "earthworm-agent"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Send(ctx, goodEvent()); err == nil {
		t.Fatal("a cancelled context still sent")
	}
	// The client recovers on the next call.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	if res, err := c.Send(ctx2, goodEvent()); err != nil || !res.Accepted {
		t.Fatalf("%+v %v", res, err)
	}
}
