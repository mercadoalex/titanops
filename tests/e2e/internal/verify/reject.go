package verify

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	agentv1 "github.com/mercadoalex/titanops/shared/titanops-agentchannel/gen/titanops/agent/v1"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// How the core can refuse a peer. They are the values of --want.
const (
	classHandshake        = "handshake"         // the TLS handshake failed: no certificate, or one from another CA
	classPermissionDenied = "permission_denied" // a valid certificate whose identity maps to no module
	// Not a refusal by the core, so never a pass: something else went wrong.
	classServerUntrusted = "server_untrusted" // this client does not trust the core's certificate
	classUnreachable     = "unreachable"      // nothing answered
	classOther           = "other"
)

// classify says how the core refused a connection, from the error of the first stream
// operation. A TLS 1.3 server verifies the client certificate after the client finished its
// side, so the alert shows up as a "remote error: tls: ..." on the first read.
func classify(err error) string {
	if err == nil {
		return ""
	}
	if status.Code(err) == codes.PermissionDenied {
		return classPermissionDenied
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "remote error: tls:"):
		return classHandshake
	case strings.Contains(msg, "connection reset by peer"), strings.Contains(msg, "broken pipe"), strings.HasSuffix(msg, "EOF"):
		// The core closed the connection before its alert was read. The client had
		// connected and verified the core's certificate (a failure to do that is x509 or
		// unreachable above), so the core dropped it for its client certificate.
		return classHandshake
	case strings.Contains(msg, "x509:"):
		return classServerUntrusted
	case strings.Contains(msg, "connection refused"), strings.Contains(msg, "no such host"),
		strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "context deadline exceeded"),
		strings.Contains(msg, "no route to host"), strings.Contains(msg, "network is unreachable"):
		return classUnreachable
	}
	return classOther
}

// expectRejectCmd opens one stream, sends one event and requires that the core refuses it in
// the wanted way. The event is never accepted by a passing run.
func expectRejectCmd(ctx context.Context, fs *flag.FlagSet, args []string, _ io.Writer) (string, string, error) {
	scenario := scenarioFlag(fs)
	var cf connFlags
	cf.register(fs)
	want := fs.String("want", "", "how the core must refuse: handshake or permission_denied")
	timeout := fs.Duration("timeout", 30*time.Second, "total time, retrying while the core is unreachable")
	retry := fs.Duration("retry-interval", time.Second, "wait before trying again when the core is unreachable")
	node := fs.String("subject-node", "", "subject node of the probe event (default: only the namespace e2e-reject)")
	pod := fs.String("subject-pod", "", "subject pod of the probe event")
	ns := fs.String("subject-namespace", "", "subject namespace of the probe event")
	claim := fs.String("claim-module", "", "module written into source.module of the probe event (default e2e)")
	if err := parse(fs, args); err != nil {
		return "", "", err
	}
	name := *scenario
	if *want != classHandshake && *want != classPermissionDenied {
		return name, "", usagef("--want must be %s or %s", classHandshake, classPermissionDenied)
	}
	if cf.addr == "" || cf.serverName == "" || cf.ca == "" {
		return name, "", usagef("--addr, --server-name and --ca are required")
	}
	if (cf.cert == "") != (cf.key == "") {
		return name, "", usagef("--cert and --key go together; give neither to connect without a client certificate")
	}
	if *want == classPermissionDenied && cf.cert == "" {
		return name, "", usagef("--want permission_denied needs a client certificate")
	}
	subj := events.Subject{Node: *node, Pod: *pod, Namespace: *ns}
	if subj == (events.Subject{}) {
		subj.Namespace = "e2e-reject"
	}
	module := moduleClaim(*claim)
	tlsCfg, err := cf.serverTLS()
	if err != nil {
		return name, "", failf("%v", err)
	}
	if cf.cert != "" {
		// Read the pair once here so that a broken test fixture is a failure of the
		// fixture, not a "handshake" pass. The pair is read again at each handshake.
		if _, err := tls.LoadX509KeyPair(cf.cert, cf.key); err != nil {
			return name, "", failf("the client certificate and key are not a valid pair")
		}
		tlsCfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			c, err := tls.LoadX509KeyPair(cf.cert, cf.key)
			if err != nil {
				return nil, errors.New("cannot load the client certificate")
			}
			return &c, nil
		}
	}

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var last string
	for {
		class, detail, accepted := probeOnce(ctx, cf.addr, tlsCfg, !cf.useProxy, module, subj)
		switch {
		case accepted:
			return name, "", failf("the core accepted the event, expected a %s refusal", *want)
		case class == *want:
			return name, fmt.Sprintf("refused as %s (%s)", class, detail), nil
		case class == classUnreachable:
			last = detail
		default:
			return name, "", failf("expected %s but got %s (%s)", *want, class, detail)
		}
		if !sleep(ctx, *retry) {
			return name, "", failf("the core was not reachable within %s (%s)", *timeout, last)
		}
	}
}

// probeOnce makes one connection, sends one event and returns the class of the refusal.
// accepted is true if the core took the event.
func probeOnce(ctx context.Context, addr string, tlsCfg *tls.Config, direct bool, module string, subj events.Subject) (class, detail string, accepted bool) {
	opts := []grpc.DialOption{grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg))}
	if direct {
		opts = append(opts, grpc.WithNoProxy())
	}
	conn, err := grpc.NewClient(addr, opts...)
	if err != nil {
		return classOther, "dial: " + err.Error(), false
	}
	defer conn.Close()
	sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	stream, err := agentv1.NewAgentChannelServiceClient(conn).Ingest(sctx)
	if err != nil {
		return classify(err), status.Convert(err).Message(), false
	}
	ev := events.Event{
		SchemaVersion: events.SchemaVersion, ID: events.NewUUIDv7(), Time: time.Now(),
		Type: "e2e.rejected", Severity: events.SeverityHigh,
		Source:  events.Source{Module: module, Instance: "e2e-verifier"},
		Subject: subj,
	}
	// A failed Send only says that the stream is gone; Recv has the reason.
	sendErr := stream.Send(&agentv1.IngestRequest{Seq: 1, Payload: &agentv1.IngestRequest_Event{Event: events.ToProto(ev)}})
	resp, err := stream.Recv()
	if err == nil && sendErr != nil && !errors.Is(sendErr, io.EOF) {
		err = sendErr
	}
	if err != nil {
		return classify(err), status.Convert(err).Message(), false
	}
	if resp.GetResult() == agentv1.Result_RESULT_ACCEPTED {
		return "", "", true
	}
	return classOther, "the stream was open and the core answered " + resp.GetReason().String(), false
}
