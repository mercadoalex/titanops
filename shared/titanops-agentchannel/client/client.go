// Package client is the reference Go client of the agent channel (docs/agent-channel.md).
//
// A module or node agent in Go uses it to send events to the core over gRPC with mutual TLS.
// It sends one event at a time and waits for the core's answer, which keeps the contract
// simple and the ordering obvious. A client that needs more throughput can open several
// Clients, up to the per-identity stream limit of the core.
//
// The client certificate and key are read from files at every new connection, so a
// certificate that cert-manager renews is picked up without a restart. The CA bundle that
// signs the core's server certificate is read once, in Dial.
package client

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	agentv1 "github.com/mercadoalex/titanops/shared/titanops-agentchannel/gen/titanops/agent/v1"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Config configures a Client. Every field except DisableProxy is required.
type Config struct {
	// Address is host:port of the core's agent channel Service.
	Address string
	// ServerName is the DNS name that the core's server certificate carries, for example
	// "titanops-ingest.titanops.svc". It is always verified.
	ServerName string
	// CertFile and KeyFile are this agent's client certificate (URI SAN
	// spiffe://<trust-domain>/ns/<namespace>/sa/<serviceaccount>) and its private key.
	CertFile, KeyFile string
	// CAFile is the CA bundle that signed the core's server certificate.
	CAFile string
	// DisableProxy makes the client connect straight to Address and ignore the proxy
	// environment variables (HTTPS_PROXY, ALL_PROXY, NO_PROXY). By default grpc-go honors them.
	// Use it in a cluster where the proxy variables are set but the core must be reached directly.
	DisableProxy bool
}

// Result is the core's answer to one event.
type Result struct {
	// Accepted is true if the core queued the event.
	Accepted bool
	// Reason is the stable reject reason, for example "RATE_LIMITED", when Accepted is false.
	Reason string
	// Retryable says that the same event may be sent again later: RATE_LIMITED, OVERLOADED and
	// UNAVAILABLE. Any other reason will not change by retrying.
	Retryable bool
}

// Client sends events to the core. It is safe for concurrent use; calls are serialized.
type Client struct {
	cfg    Config
	conn   *grpc.ClientConn
	api    agentv1.AgentChannelServiceClient
	mu     sync.Mutex
	stream agentv1.AgentChannelService_IngestClient
	cancel context.CancelFunc
	seq    uint64
}

// Dial builds a Client. It reads the CA bundle and checks the files exist, but it does not
// connect until the first Send.
func Dial(cfg Config) (*Client, error) {
	if cfg.Address == "" || cfg.ServerName == "" || cfg.CertFile == "" || cfg.KeyFile == "" || cfg.CAFile == "" {
		return nil, errors.New("agent client: address, server name, certificate, key and CA files are required")
	}
	caPEM, err := os.ReadFile(cfg.CAFile)
	if err != nil {
		return nil, fmt.Errorf("agent client: reading CA bundle: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, errors.New("agent client: the CA bundle has no certificate")
	}
	if _, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile); err != nil {
		return nil, errors.New("agent client: the client certificate and key are not a valid pair")
	}
	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    pool,
		ServerName: cfg.ServerName,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			c, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
			if err != nil {
				return nil, errors.New("agent client: cannot load the client certificate")
			}
			return &c, nil
		},
	}
	opts := []grpc.DialOption{grpc.WithTransportCredentials(credentials.NewTLS(tlsCfg))}
	if cfg.DisableProxy {
		opts = append(opts, grpc.WithNoProxy())
	}
	conn, err := grpc.NewClient(cfg.Address, opts...)
	if err != nil {
		return nil, fmt.Errorf("agent client: %w", err)
	}
	return &Client{cfg: cfg, conn: conn, api: agentv1.NewAgentChannelServiceClient(conn)}, nil
}

// Close ends the stream and the connection.
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resetLocked()
	return c.conn.Close()
}

func (c *Client) resetLocked() {
	if c.cancel != nil {
		c.cancel()
	}
	c.stream, c.cancel = nil, nil
}

// Send sends one event and waits for the answer. source.module and trust_level of the event
// do not matter: the core overwrites both from the client certificate. An error means the
// stream failed (the core closed it, the certificate was refused, the network broke or ctx
// ended). The next Send opens a new stream, which presents the current certificate files.
// After an error the caller does not know whether the core got the event: sending it again
// is safe, the core answers DUPLICATE for an event id it already accepted.
func (c *Client) Send(ctx context.Context, ev events.Event) (Result, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stream == nil {
		sctx, cancel := context.WithCancel(context.Background())
		c.cancel = cancel
		// The stream outlives this call, but this call must end when ctx ends.
		stop := context.AfterFunc(ctx, cancel)
		stream, err := c.api.Ingest(sctx)
		stop()
		if err != nil {
			c.resetLocked()
			return Result{}, c.errOr(ctx, err)
		}
		c.stream = stream
	}
	cancel := c.cancel
	stop := context.AfterFunc(ctx, cancel)
	defer func() {
		if !stop() { // ctx ended while the call was finishing: the stream is cancelled
			c.resetLocked()
		}
	}()

	c.seq++
	req := &agentv1.IngestRequest{Seq: c.seq, Payload: &agentv1.IngestRequest_Event{Event: events.ToProto(ev)}}
	if err := c.stream.Send(req); err != nil {
		c.resetLocked()
		return Result{}, c.errOr(ctx, err)
	}
	resp, err := c.stream.Recv()
	if err != nil {
		c.resetLocked()
		return Result{}, c.errOr(ctx, err)
	}
	if resp.GetSeq() != req.Seq {
		c.resetLocked()
		return Result{}, errors.New("agent client: the core answered a different request")
	}
	if resp.GetResult() == agentv1.Result_RESULT_ACCEPTED {
		return Result{Accepted: true}, nil
	}
	reason := resp.GetReason()
	name := reason.String()
	if len(name) > len("REJECT_REASON_") {
		name = name[len("REJECT_REASON_"):]
	}
	switch reason {
	case agentv1.RejectReason_REJECT_REASON_RATE_LIMITED, agentv1.RejectReason_REJECT_REASON_OVERLOADED, agentv1.RejectReason_REJECT_REASON_UNAVAILABLE:
		return Result{Reason: name, Retryable: true}, nil
	}
	return Result{Reason: name}, nil
}

func (c *Client) errOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
