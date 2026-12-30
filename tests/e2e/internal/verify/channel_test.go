package verify

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

func subject() []string {
	return []string{"--subject-node", "node-e2e-1", "--subject-pod", "pod-e2e-1", "--subject-namespace", "e2e"}
}

func TestEmitAccepted(t *testing.T) {
	c := startChannel(t)
	code, line := run(t, cat([]string{"emit", "--scenario", "emit-earthworm", "--count", "3", "--timeout", "20s"},
		c.agentFlags("titanops", "earthworm-agent"), subject())...)
	wantPass(t, code, line, "emit-earthworm")
	if !strings.Contains(line, "accepted=3 duplicate=0") {
		t.Fatalf("line: %q", line)
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.sink.count() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got, ids := c.sink.snapshot()
	if len(got) != 3 {
		t.Fatalf("the core delivered %d events", len(got))
	}
	for i, ev := range got {
		if ev.Source.Module != "earthworm" || ids[i].Module != "earthworm" || ev.Subject.Node != "node-e2e-1" || ev.Subject.Pod != "pod-e2e-1" {
			t.Errorf("event %d: module %q identity %+v subject %+v", i, ev.Source.Module, ids[i], ev.Subject)
		}
	}
}

// A sender claims another module in the event body. The core takes the module from the
// certificate, so the claim never arrives.
func TestEmitWithSpoofedClaimIsOverriddenByTheCertificate(t *testing.T) {
	c := startChannel(t)
	code, line := run(t, cat([]string{"emit", "--scenario", "spoof", "--claim-module", "tlapix", "--timeout", "20s"},
		c.agentFlags("quack-system", "quack-sa"), subject())...)
	wantPass(t, code, line, "spoof")
	if !strings.Contains(line, `claim="tlapix"`) {
		t.Fatalf("the claim is not in the result line: %q", line)
	}
	deadline := time.Now().Add(5 * time.Second)
	for c.sink.count() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := c.sink.snapshot()
	if len(got) != 1 || got[0].Source.Module != "quack" || got[0].TrustLevel != events.TrustChannelAuthenticated {
		t.Fatalf("delivered: %+v", got)
	}
}

func TestEmitFailsForAnUnknownServiceAccountWithoutRetrying(t *testing.T) {
	c := startChannel(t)
	start := time.Now()
	code, line := run(t, cat([]string{"emit", "--scenario", "emit-intruder", "--timeout", "30s"},
		c.agentFlags("titanops", "intruder"), subject())...)
	wantFail(t, code, line, "emit-intruder", "PERMISSION_DENIED")
	if time.Since(start) > 10*time.Second {
		t.Fatalf("emit retried a permission error for %s", time.Since(start))
	}
	if c.sink.count() != 0 {
		t.Fatal("an event of an unknown identity reached the sink")
	}
}

func TestEmitFailsWhenTheCoreIsDown(t *testing.T) {
	c := startChannel(t)
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().String()
	ln.Close()
	flags := c.agentFlags("titanops", "earthworm-agent")
	for i, f := range flags {
		if f == c.addr {
			flags[i] = dead
		}
	}
	code, line := run(t, cat([]string{"emit", "--timeout", "2s", "--retry-interval", "200ms"}, flags, subject())...)
	wantFail(t, code, line, "emit", "timed out")
}

func TestEmitUsageErrors(t *testing.T) {
	c := startChannel(t)
	for name, args := range map[string][]string{
		"no subject": append([]string{"emit"}, c.agentFlags("titanops", "earthworm-agent")...),
		"no cert":    append([]string{"emit"}, append(c.noCertFlags(), subject()...)...),
		"bad count":  cat([]string{"emit", "--count", "0"}, c.agentFlags("titanops", "earthworm-agent"), subject()),
		"bad flag":   {"emit", "--nope"},
		"extra arg":  cat([]string{"emit", "stray"}, c.agentFlags("titanops", "earthworm-agent"), subject()),
	} {
		if code, line := run(t, args...); code != ExitUsage || !strings.HasPrefix(line, "E2E-FAIL ") {
			t.Errorf("%s: exit %d %q", name, code, line)
		}
	}
	if code, line := run(t); code != ExitUsage || !strings.HasPrefix(line, "E2E-FAIL usage") {
		t.Errorf("no subcommand: %d %q", code, line)
	}
	if code, _ := run(t, "frobnicate"); code != ExitUsage {
		t.Errorf("unknown subcommand: %d", code)
	}
}

func TestExpectRejectWithoutACertificateIsAHandshakeFailure(t *testing.T) {
	c := startChannel(t)
	code, line := run(t, cat([]string{"expect-reject", "--scenario", "no-cert", "--want", "handshake", "--timeout", "20s"}, c.noCertFlags())...)
	wantPass(t, code, line, "no-cert")
	if !strings.Contains(line, "refused as handshake") {
		t.Fatalf("line: %q", line)
	}
	// The same refusal is not a permission_denied: the two classes are told apart.
	// (A usage error here, because permission_denied needs a certificate to be meaningful.)
	code, line = run(t, cat([]string{"expect-reject", "--scenario", "no-cert", "--want", "permission_denied"}, c.noCertFlags())...)
	if code != ExitUsage {
		t.Fatalf("exit %d %q", code, line)
	}
	if c.sink.count() != 0 {
		t.Fatal("an event reached the sink")
	}
}

func TestExpectRejectForACertificateOfAnotherCA(t *testing.T) {
	c := startChannel(t)
	other := newCA(t, "intruder-ca")
	// The right identity name, the wrong CA.
	flags := c.flagsFor(other, "titanops", "earthworm-agent")
	code, line := run(t, cat([]string{"expect-reject", "--scenario", "other-ca", "--want", "handshake", "--timeout", "20s"}, flags)...)
	wantPass(t, code, line, "other-ca")
	// It is a handshake failure, so --want permission_denied must not pass.
	code, line = run(t, cat([]string{"expect-reject", "--scenario", "other-ca", "--want", "permission_denied", "--timeout", "20s"}, flags)...)
	wantFail(t, code, line, "other-ca", "expected permission_denied but got handshake")
	if c.sink.count() != 0 {
		t.Fatal("an event reached the sink")
	}
}

func TestExpectRejectForAnUnknownServiceAccountIsPermissionDenied(t *testing.T) {
	c := startChannel(t)
	// A valid certificate of the right CA: the handshake passes, the identity is not mapped.
	flags := c.agentFlags("titanops", "intruder")
	code, line := run(t, cat([]string{"expect-reject", "--scenario", "unknown-sa", "--want", "permission_denied", "--timeout", "20s"}, flags)...)
	wantPass(t, code, line, "unknown-sa")
	if !strings.Contains(line, "refused as permission_denied") {
		t.Fatalf("line: %q", line)
	}
	code, line = run(t, cat([]string{"expect-reject", "--scenario", "unknown-sa", "--want", "handshake", "--timeout", "20s"}, flags)...)
	wantFail(t, code, line, "unknown-sa", "expected handshake but got permission_denied")
	if c.sink.count() != 0 {
		t.Fatal("an event reached the sink")
	}
}

func TestExpectRejectFailsWhenTheCoreAcceptsTheEvent(t *testing.T) {
	c := startChannel(t)
	for _, want := range []string{"handshake", "permission_denied"} {
		code, line := run(t, cat([]string{"expect-reject", "--scenario", "valid", "--want", want, "--timeout", "20s"},
			c.agentFlags("titanops", "earthworm-agent"))...)
		wantFail(t, code, line, "valid", "accepted")
	}
}

func TestExpectRejectDoesNotPassWhenTheCoreIsUnreachableOrNotTrusted(t *testing.T) {
	c := startChannel(t)
	// Unreachable: a closed port must never look like a refusal.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().String()
	ln.Close()
	flags := c.noCertFlags()
	flags[1] = dead
	code, line := run(t, cat([]string{"expect-reject", "--want", "handshake", "--timeout", "2s", "--retry-interval", "200ms"}, flags)...)
	wantFail(t, code, line, "expect-reject", "not reachable")

	// A client that does not trust the core's certificate fails locally; that is not a
	// refusal by the core either.
	other := newCA(t, "other-trust")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ca.crt"), other.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"expect-reject", "--want", "handshake", "--timeout", "10s", "--addr", c.addr, "--server-name", "ingest.test", "--ca", filepath.Join(dir, "ca.crt")}
	code, line = run(t, args...)
	wantFail(t, code, line, "expect-reject", "server_untrusted")
}

func TestClassify(t *testing.T) {
	for msg, want := range map[string]string{
		"rpc error: code = Unavailable desc = connection error: desc = \"error reading server preface: remote error: tls: certificate required\"": classHandshake,
		"rpc error: code = Unavailable desc = ... remote error: tls: bad certificate":                                                             classHandshake,
		"rpc error: code = Unavailable desc = ... tls: failed to verify certificate: x509: certificate signed by unknown authority":               classServerUntrusted,
		"rpc error: code = Unavailable desc = ... dial tcp 10.0.0.1:9443: connect: connection refused":                                            classUnreachable,
		"rpc error: code = Unavailable desc = write tcp 10.0.0.2:5->10.0.0.1:9443: write: broken pipe":                                            classHandshake,
		"rpc error: code = Unavailable desc = error reading from server: EOF":                                                                     classHandshake,
		"something odd": classOther,
	} {
		if got := classify(errString(msg)); got != want {
			t.Errorf("%q: %s, want %s", msg, got, want)
		}
	}
	if classify(nil) != "" {
		t.Error("nil error has a class")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestTLSSerialPrintsAndDetectsRotation(t *testing.T) {
	c := startChannel(t)
	args := []string{"tls-serial", "--scenario", "serial", "--addr", c.addr, "--server-name", "ingest.test", "--ca", filepath.Join(c.dir, "ca.crt")}
	code, line := run(t, args...)
	wantPass(t, code, line, "serial")
	m := regexp.MustCompile(`serial=([0-9a-f]+) not_after=\S+$`).FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("line: %q", line)
	}
	old := m[1]

	// Unchanged: waiting for a change must time out.
	code, line = run(t, cat(args, []string{"--wait-change-from", old, "--timeout", "1s", "--interval", "200ms"})...)
	wantFail(t, code, line, "serial", "did not change")

	// Rotate the server certificate files, as cert-manager and the kubelet do. The core
	// re-reads them at its reload interval (200 ms here).
	go func() {
		time.Sleep(300 * time.Millisecond)
		c.ca.issue(t, c.dir, "tls", "")
	}()
	code, line = run(t, cat(args, []string{"--wait-change-from", strings.ToUpper(old), "--timeout", "20s", "--interval", "200ms"})...)
	wantPass(t, code, line, "serial")
	if m2 := regexp.MustCompile(`serial=([0-9a-f]+) `).FindStringSubmatch(line); m2 == nil || m2[1] == old || !strings.Contains(line, "previous="+old) {
		t.Fatalf("the serial did not change: %q (old %s)", line, old)
	}
}

// An event that the core refuses for good (here: an invalid type) must fail emit at once,
// not be counted as sent.
func TestEmitFailsWhenTheCoreRefusesTheEvent(t *testing.T) {
	c := startChannel(t)
	code, line := run(t, cat([]string{"emit", "--scenario", "refused", "--type", "NOT A TYPE", "--timeout", "20s"},
		c.agentFlags("titanops", "earthworm-agent"), subject())...)
	wantFail(t, code, line, "refused", "the core refused the event: INVALID_EVENT")
}

// A non-retryable refusal must end emit at once. The context is short on purpose: if the loop
// started to retry a refusal, the run would end at the context deadline and the test fails on
// the elapsed time instead of hanging until the test binary's own timeout.
func TestEmitRefusalFailsFast(t *testing.T) {
	c := startChannel(t)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var out, errb bytes.Buffer
	args := cat([]string{"emit", "--scenario", "refused-fast", "--type", "NOT A TYPE", "--timeout", "60s"},
		c.agentFlags("titanops", "earthworm-agent"), subject())
	start := time.Now()
	code := Run(ctx, args, &out, &errb)
	elapsed := time.Since(start)
	line := strings.TrimSpace(out.String())
	if elapsed > 4*time.Second {
		t.Fatalf("emit took %s to give up on a refused event (it retried?): %q", elapsed, line)
	}
	wantFail(t, code, line, "refused-fast", "the core refused the event: INVALID_EVENT")
}

// The refused-client probe can target a chosen subject, so that a leak of a refused event would
// share a subject with an accepted one. A core that accepted it (the case below) shows the event.
func TestExpectRejectProbeUsesTheGivenSubject(t *testing.T) {
	c := startChannel(t)
	code, line := run(t, cat([]string{"expect-reject", "--scenario", "subject", "--want", "handshake", "--timeout", "20s",
		"--claim-module", "earthworm", "--subject-node", "n-b", "--subject-pod", "p-b", "--subject-namespace", "ns-b"},
		c.agentFlags("titanops", "earthworm-agent"))...)
	wantFail(t, code, line, "subject", "the core accepted the event")
	deadline := time.Now().Add(5 * time.Second)
	for c.sink.count() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got, _ := c.sink.snapshot()
	if len(got) != 1 || got[0].Subject.Node != "n-b" || got[0].Subject.Pod != "p-b" || got[0].Subject.Namespace != "ns-b" {
		t.Fatalf("delivered: %+v", got)
	}
}
