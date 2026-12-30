package verify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mercadoalex/titanops/shared/titanops-agentchannel/client"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// connFlags are the flags that every command talking to the agent channel shares.
type connFlags struct {
	addr, serverName, cert, key, ca string
	useProxy                        bool
}

func (c *connFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.addr, "addr", "", "host:port of the agent channel Service")
	fs.StringVar(&c.serverName, "server-name", "", "DNS name that the core's server certificate carries")
	fs.StringVar(&c.cert, "cert", "", "client certificate file (PEM)")
	fs.StringVar(&c.key, "key", "", "client private key file (PEM)")
	fs.StringVar(&c.ca, "ca", "", "CA bundle file (PEM) that signed the core's server certificate")
	fs.BoolVar(&c.useProxy, "use-proxy", false, "honor HTTPS_PROXY and friends (default: connect directly)")
}

// serverTLS returns the TLS settings that verify the core, without a client certificate.
func (c *connFlags) serverTLS() (*tls.Config, error) {
	caPEM, err := os.ReadFile(c.ca)
	if err != nil {
		return nil, fmt.Errorf("reading the CA bundle: %w", errors.Unwrap(err))
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("the CA bundle has no certificate")
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: pool, ServerName: c.serverName}, nil
}

// emitCmd sends events as the identity of the client certificate. Every event must end
// ACCEPTED or DUPLICATE (a retry of an event the core already took).
func emitCmd(ctx context.Context, fs *flag.FlagSet, args []string, _ io.Writer) (string, string, error) {
	scenario := scenarioFlag(fs)
	var cf connFlags
	cf.register(fs)
	count := fs.Int("count", 1, "number of events to send")
	evType := fs.String("type", "e2e.anomaly", "event type, dotted lower-case words")
	node := fs.String("subject-node", "", "subject node of the events")
	pod := fs.String("subject-pod", "", "subject pod of the events")
	ns := fs.String("subject-namespace", "", "subject namespace of the events")
	claim := fs.String("claim-module", "", "module name written into source.module (the core must override it)")
	timeout := fs.Duration("timeout", 60*time.Second, "total time for all events, with retries")
	retry := fs.Duration("retry-interval", 500*time.Millisecond, "wait before sending an event again")
	if err := parse(fs, args); err != nil {
		return "", "", err
	}
	name := *scenario
	if cf.addr == "" || cf.serverName == "" || cf.cert == "" || cf.key == "" || cf.ca == "" {
		return name, "", usagef("--addr, --server-name, --cert, --key and --ca are required")
	}
	if *count < 1 {
		return name, "", usagef("--count must be at least 1")
	}
	if *node == "" && *pod == "" && *ns == "" {
		return name, "", usagef("a subject is required (--subject-node, --subject-pod or --subject-namespace)")
	}

	cl, err := client.Dial(client.Config{Address: cf.addr, ServerName: cf.serverName,
		CertFile: cf.cert, KeyFile: cf.key, CAFile: cf.ca, DisableProxy: !cf.useProxy})
	if err != nil {
		return name, "", failf("dial: %v", err)
	}
	defer cl.Close()

	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var accepted, duplicate int
	for i := 0; i < *count; i++ {
		ev := events.Event{
			SchemaVersion: events.SchemaVersion, ID: events.NewUUIDv7(), Time: time.Now(),
			Type: *evType, Severity: events.SeverityHigh,
			Source:  events.Source{Module: moduleClaim(*claim), Instance: "e2e-verifier"},
			Subject: events.Subject{Node: *node, Pod: *pod, Namespace: *ns},
		}
		res, err := sendUntilAnswered(ctx, cl, ev, *retry)
		if err != nil {
			return name, "", failf("event %d of %d: %v", i+1, *count, err)
		}
		if res == "DUPLICATE" {
			duplicate++
		} else {
			accepted++
		}
	}
	return name, fmt.Sprintf("accepted=%d duplicate=%d claim=%q", accepted, duplicate, *claim), nil
}

// moduleClaim is the module the event body claims. The core overwrites it from the
// certificate, so the value only matters when a test sets it to prove that.
func moduleClaim(claim string) string {
	if claim == "" {
		return "e2e"
	}
	return claim
}

// sendUntilAnswered sends one event and, while the failure may be transient, sends the same
// event again (same id: the core answers DUPLICATE if the first try arrived). It returns
// "ACCEPTED" or "DUPLICATE", or an error for a refusal that retrying does not change.
func sendUntilAnswered(ctx context.Context, cl *client.Client, ev events.Event, retry time.Duration) (string, error) {
	var last string
	for {
		res, err := cl.Send(ctx, ev)
		switch {
		case err == nil && res.Accepted:
			return "ACCEPTED", nil
		case err == nil && res.Reason == "DUPLICATE":
			return "DUPLICATE", nil
		case err == nil && !res.Retryable:
			return "", fmt.Errorf("the core refused the event: %s", res.Reason)
		case err == nil:
			last = "the core answered " + res.Reason
		case status.Code(err) == codes.PermissionDenied:
			return "", errors.New("the core answered PERMISSION_DENIED: identity not allowed")
		default:
			last = "stream error: " + status.Convert(err).Message()
		}
		if ctx.Err() != nil {
			return "", fmt.Errorf("timed out, last attempt: %s", last)
		}
		if !sleep(ctx, retry) {
			return "", fmt.Errorf("timed out, last attempt: %s", last)
		}
	}
}
