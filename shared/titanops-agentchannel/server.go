// Package agentchannel is the authenticated channel from node agents and sibling modules to
// the TitanOps core (F3.8, docs/agent-channel.md, ADR 0004).
//
// It serves one gRPC service over TLS 1.3 with a required, verified client certificate. The
// module that sent an event is never read from the event: it is derived from the URI SAN of
// the verified certificate (spiffe://<trust-domain>/ns/<namespace>/sa/<serviceaccount>)
// through an allow-list mapping, and every event goes through events.ApplyIdentity and
// events.CheckWire before it is queued for the correlation engine as channel_authenticated.
// Such an event is still untrusted input: the engine does not act on it alone.
package agentchannel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	agentv1 "github.com/mercadoalex/titanops/shared/titanops-agentchannel/gen/titanops/agent/v1"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

// Sink receives accepted events. *correlation.Engine implements it with IngestWire, which
// applies the identity and CheckWire a second time. A Sink must never treat the event as
// trusted beyond the identity it is given.
type Sink interface {
	IngestWire(ctx context.Context, event events.Event, id events.Identity) error
}

// Config configures a Server. Policy and TLS are required and have no defaults: a server
// without them does not start.
type Config struct {
	Policy IdentityPolicy
	TLS    TLSFiles
	Limits Limits
	// Events tunes event validation (module registry and the accepted time window). It
	// should be the same Options the correlation engine uses.
	Events events.Options
	// ReloadInterval is how often the TLS files are re-read. Zero means one minute, a
	// negative value turns the reload off (then a restart is needed to rotate them).
	ReloadInterval time.Duration
	// Logger receives audit and lifecycle records. Nil means slog.Default().
	Logger *slog.Logger
	// Now is the clock. Nil means time.Now. Tests set it.
	Now func() time.Time
}

type queued struct {
	event events.Event
	id    events.Identity
}

// Server is the agent channel server.
type Server struct {
	agentv1.UnimplementedAgentChannelServiceServer

	policy IdentityPolicy
	lim    Limits
	opts   events.Options
	sink   Sink
	log    *slog.Logger
	now    func() time.Time

	tls    *tlsSource
	grpc   *grpc.Server
	replay *replayCache
	global *bucket
	stats  counters

	mu          sync.Mutex // guards the stream counts and closed
	streams     int
	perIdentity map[string]*bucket
	openBy      map[string]int
	connsBy     map[string]int // open connections by module, "" for a certificate that maps to none
	closed      bool
	queue       chan queued

	quit       chan struct{} // closed when shutdown begins
	quitOnce   sync.Once
	workCtx    context.Context
	workCancel context.CancelFunc
	workers    sync.WaitGroup
	bgDone     chan struct{} // reload loop finished
}

// New validates the configuration and builds a Server. It fails closed: a missing or invalid
// policy, TLS file, or limit is an error, and there is no plain-text mode.
func New(cfg Config, sink Sink) (*Server, error) {
	if sink == nil {
		return nil, errors.New("agent channel: a sink is required")
	}
	if err := cfg.Policy.Validate(cfg.Events.Modules); err != nil {
		return nil, err
	}
	lim := cfg.Limits.withDefaults()
	if err := lim.validate(); err != nil {
		return nil, err
	}
	src, err := newTLSSource(cfg.TLS)
	if err != nil {
		return nil, err
	}
	s := &Server{
		policy: cfg.Policy, lim: lim, opts: cfg.Events, sink: sink, tls: src,
		log: cfg.Logger, now: cfg.Now,
		perIdentity: map[string]*bucket{}, openBy: map[string]int{}, connsBy: map[string]int{},
		queue: make(chan queued, lim.QueueSize),
		quit:  make(chan struct{}), bgDone: make(chan struct{}),
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.now == nil {
		s.now = time.Now
	}
	maxAge, skew := cfg.Events.MaxAge, cfg.Events.MaxFutureSkew
	if maxAge <= 0 {
		maxAge = events.DefaultMaxAge
	}
	if skew <= 0 {
		skew = events.DefaultMaxFutureSkew
	}
	// An event time in [now-maxAge, now+skew] is accepted, so an id can be seen again until
	// event time + maxAge, at most maxAge + skew from now.
	s.replay = newReplayCache(maxAge+skew, lim.ReplayMaxEntries, lim.ReplayMaxPerIdentity)
	if w := lim.ReplayCapacityWarning(maxAge + skew); w != "" {
		s.log.Warn("agent channel: the rate limits do not fit the replay cache, " + w)
	}
	s.global = newBucket(lim.GlobalRate, lim.GlobalBurst, s.now())
	s.workCtx, s.workCancel = context.WithCancel(context.Background())

	creds := &auditCreds{TransportCredentials: credentials.NewTLS(src.serverConfig()), s: s}
	s.grpc = grpc.NewServer(
		grpc.Creds(creds),
		grpc.MaxRecvMsgSize(lim.MaxMessageBytes),
		grpc.MaxSendMsgSize(4<<10),
		grpc.MaxConcurrentStreams(uint32(lim.MaxStreamsPerIdentity)),
		grpc.MaxHeaderListSize(16<<10),
		grpc.ConnectionTimeout(lim.HandshakeTimeout),
		grpc.WaitForHandlers(true),
		grpc.StatsHandler(connStart{s}),
		grpc.KeepaliveParams(keepalive.ServerParameters{
			// gRPC adds up to 10% of jitter. Recycle the connection before the lifetime ends.
			// A connection without an open stream is closed after the idle timeout, so a
			// certificate holder cannot park connections (the cap counts them).
			MaxConnectionIdle:     lim.IdleTimeout,
			MaxConnectionAge:      lim.MaxStreamLifetime / 10 * 8,
			MaxConnectionAgeGrace: 30 * time.Second,
			Time:                  time.Minute,
			Timeout:               20 * time.Second,
		}),
		grpc.KeepaliveEnforcementPolicy(keepalive.EnforcementPolicy{MinTime: 30 * time.Second}),
	)
	agentv1.RegisterAgentChannelServiceServer(s.grpc, s)

	for i := 0; i < lim.Workers; i++ {
		s.workers.Add(1)
		go s.worker()
	}
	interval := cfg.ReloadInterval
	if interval == 0 {
		interval = time.Minute
	}
	if interval > 0 {
		go s.reloadLoop(interval)
	} else {
		close(s.bgDone)
	}
	return s, nil
}

// Serve accepts connections on lis until Shutdown. It returns nil after a Shutdown.
func (s *Server) Serve(lis net.Listener) error {
	return s.grpc.Serve(newLimitListener(lis, s.lim.MaxConnections))
}

// Reload re-reads the TLS files now. On an error the previous certificate and CA bundle stay
// in force. A change affects new handshakes only; open streams end at their lifetime limit.
func (s *Server) Reload() error {
	changed, err := s.tls.reload()
	if err != nil {
		s.stats.reloadErrors.Add(1)
		s.log.Error("agent channel: TLS reload failed, keeping the previous certificate and CA bundle", "error", err.Error())
		return err
	}
	if changed {
		s.stats.reloads.Add(1)
		s.log.Info("agent channel: TLS certificate or CA bundle reloaded")
	}
	return nil
}

func (s *Server) reloadLoop(every time.Duration) {
	defer close(s.bgDone)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
			_ = s.Reload()
		}
	}
}

// Shutdown stops accepting, tells open streams to end, waits for them and for the queue to
// drain into the sink, and returns when done or when ctx ends (then it forces the rest).
func (s *Server) Shutdown(ctx context.Context) error {
	s.quitOnce.Do(func() { close(s.quit) })
	done := make(chan struct{})
	go func() { s.grpc.GracefulStop(); close(done) }()
	var err error
	select {
	case <-done:
	case <-ctx.Done():
		s.grpc.Stop()
		<-done
		err = ctx.Err()
	}
	// Every handler has returned (WaitForHandlers), so nothing enqueues any more.
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.queue)
	}
	s.mu.Unlock()
	drained := make(chan struct{})
	go func() { s.workers.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-ctx.Done():
		s.workCancel()
		<-drained
		err = ctx.Err()
	}
	s.workCancel()
	<-s.bgDone
	return err
}

// Stats returns a snapshot of the counters.
func (s *Server) Stats() Stats {
	st := Stats{
		StreamsOpen: s.stats.streamsOpen.Load(), StreamsTotal: uint64(s.stats.streamsTotal.Load()),
		StreamsRefused: uint64(s.stats.streamsRefused.Load()), HandshakeFailures: s.stats.handshakeFailures.Load(),
		ConnectionsRefused: s.stats.connsRefused.Load(), IdentityRejected: s.stats.identityRejected.Load(), EventsAccepted: s.stats.accepted.Load(),
		EventsRejected: map[string]uint64{}, AcceptedByModule: s.stats.byModule.snapshot(),
		OversizeMessages: s.stats.oversize.Load(), StreamsClosedLimit: s.stats.closedLimit.Load(),
		DeliveredToEngine: s.stats.delivered.Load(), SinkErrors: s.stats.sinkErrors.Load(),
		QueueDepth: len(s.queue), ReplayEntries: s.replay.size(),
		TLSReloads: s.stats.reloads.Load(), TLSReloadErrors: s.stats.reloadErrors.Load(),
		ServerCertNotAfter: s.tls.cur.Load().notAfter.Unix(),
	}
	for i := range s.stats.rejected {
		if n := s.stats.rejected[i].Load(); n > 0 {
			st.EventsRejected[reasonName(agentv1.RejectReason(i))] = n
		}
	}
	return st
}

func (s *Server) worker() {
	defer s.workers.Done()
	for q := range s.queue {
		s.deliver(q)
	}
}

func (s *Server) deliver(q queued) {
	defer func() {
		if r := recover(); r != nil {
			s.stats.sinkErrors.Add(1)
			s.log.Error("agent channel: the sink panicked on an event", "module", q.id.Module)
		}
	}()
	if err := s.sink.IngestWire(s.workCtx, q.event, q.id); err != nil {
		s.stats.sinkErrors.Add(1)
		// The error text can name rule violations, never the rejected values.
		s.log.Warn("agent channel: the engine refused a queued event", "module", q.id.Module, "error", err.Error())
		return
	}
	s.stats.delivered.Add(1)
}

type connStartKey struct{}

// connStart is a gRPC stats handler that records when each connection began.
type connStart struct{ s *Server }

func (h connStart) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return context.WithValue(ctx, connStartKey{}, h.s.now())
}
func (connStart) HandleConn(context.Context, stats.ConnStats)                     {}
func (connStart) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context { return ctx }
func (connStart) HandleRPC(context.Context, stats.RPCStats)                       {}

// auditCreds wraps the TLS credentials to count and log handshakes that fail, which is where
// a peer without a certificate, with a certificate from the wrong CA, an expired one, or an
// old TLS version, is stopped. gRPC never calls a handler for them.
type auditCreds struct {
	credentials.TransportCredentials
	s *Server
}

func (c *auditCreds) ServerHandshake(conn net.Conn) (net.Conn, credentials.AuthInfo, error) {
	nc, ai, err := c.TransportCredentials.ServerHandshake(conn)
	if err != nil {
		c.s.stats.handshakeFailures.Add(1)
		c.s.log.Warn("agent channel: authentication failed at the TLS handshake",
			"peer", conn.RemoteAddr().String(), "class", handshakeClass(err))
		return nc, ai, err
	}
	// The certificate is verified. Count the connection against its module.
	release, ok := c.s.acquireConn(connModule(c.s.policy, ai))
	if !ok {
		c.s.stats.connsRefused.Add(1)
		c.s.log.Warn("agent channel: connection refused, too many open connections for one identity",
			"peer", conn.RemoteAddr().String())
		_ = nc.Close()
		return nil, nil, errors.New("too many connections for this identity")
	}
	return &countedConn{Conn: nc, release: release}, ai, nil
}

// connModule returns the module a verified connection maps to, or "" if its certificate maps
// to none (those share one key, so they are capped too).
func connModule(policy IdentityPolicy, ai credentials.AuthInfo) string {
	ti, ok := ai.(credentials.TLSInfo)
	if !ok || len(ti.State.VerifiedChains) == 0 || len(ti.State.VerifiedChains[0]) == 0 {
		return ""
	}
	p, err := policy.FromCertificate(ti.State.VerifiedChains[0][0])
	if err != nil {
		return ""
	}
	return p.Module
}

func (s *Server) acquireConn(module string) (release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.connsBy[module] >= s.lim.MaxConnectionsPerIdentity {
		return nil, false
	}
	s.connsBy[module]++
	return func() {
		s.mu.Lock()
		if s.connsBy[module]--; s.connsBy[module] <= 0 {
			delete(s.connsBy, module)
		}
		s.mu.Unlock()
	}, true
}

// countedConn releases its per-identity connection slot once, when the connection closes.
type countedConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *countedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

func (c *auditCreds) Clone() credentials.TransportCredentials {
	return &auditCreds{TransportCredentials: c.TransportCredentials.Clone(), s: c.s}
}

// handshakeClass names why a handshake failed, from a closed set. The raw error is not logged
// because it can carry text the peer chose (for example a certificate subject).
func handshakeClass(err error) string {
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var record tls.RecordHeaderError
	msg := err.Error()
	switch {
	case errors.As(err, &unknown):
		return "unknown_authority"
	case errors.As(err, &invalid):
		if invalid.Reason == x509.Expired {
			return "certificate_expired_or_not_yet_valid"
		}
		return "certificate_invalid"
	case errors.As(err, &record):
		return "not_tls"
	case strings.Contains(msg, "didn't provide a certificate"):
		return "no_client_certificate"
	case strings.Contains(msg, "protocol version"), strings.Contains(msg, "unsupported versions"):
		return "tls_version_too_low"
	case strings.Contains(msg, "no application protocol"), strings.Contains(msg, "ALPN"):
		return "no_h2"
	case errors.Is(err, io.EOF), strings.Contains(msg, "EOF"):
		return "closed_during_handshake"
	}
	return "other"
}

// authenticate derives the principal from the verified peer certificate of the stream. The
// returned certificate is the leaf.
func (s *Server) authenticate(ctx context.Context) (Principal, *x509.Certificate, string, error) {
	pr, ok := peer.FromContext(ctx)
	addr := ""
	if ok && pr.Addr != nil {
		addr = pr.Addr.String()
	}
	var ti credentials.TLSInfo
	if ok {
		ti, ok = pr.AuthInfo.(credentials.TLSInfo)
	}
	if !ok {
		return Principal{}, nil, addr, reject(CodeNoCertificate)
	}
	st := ti.State
	if st.Version < tls.VersionTLS13 || len(st.VerifiedChains) == 0 || len(st.VerifiedChains[0]) == 0 {
		return Principal{}, nil, addr, reject(CodeNoCertificate)
	}
	leaf := st.VerifiedChains[0][0]
	now := s.now()
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return Principal{}, leaf, addr, reject(CodeNoCertificate)
	}
	p, err := s.policy.FromCertificate(leaf)
	return p, leaf, addr, err
}

func (s *Server) acquire(module string) (release func(), ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streams >= s.lim.MaxStreams || s.openBy[module] >= s.lim.MaxStreamsPerIdentity {
		return nil, false
	}
	s.streams++
	s.openBy[module]++
	if _, has := s.perIdentity[module]; !has {
		s.perIdentity[module] = newBucket(s.lim.IdentityRate, s.lim.IdentityBurst, s.now())
	}
	s.stats.streamsOpen.Add(1)
	s.stats.streamsTotal.Add(1)
	return func() {
		s.mu.Lock()
		s.streams--
		s.openBy[module]--
		s.mu.Unlock()
		s.stats.streamsOpen.Add(-1)
	}, true
}

type recvResult struct {
	req *agentv1.IngestRequest
	err error
}

// Ingest implements the agent channel.
func (s *Server) Ingest(stream agentv1.AgentChannelService_IngestServer) (err error) {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("agent channel: panic in the stream handler", "panic", fmt.Sprint(r))
			err = status.Error(codes.Internal, "internal error")
		}
	}()
	ctx := stream.Context()
	select {
	case <-s.quit:
		return status.Error(codes.Unavailable, "core is shutting down")
	default:
	}

	principal, leaf, addr, aerr := s.authenticate(ctx)
	if aerr != nil {
		s.stats.identityRejected.Add(1)
		code := CodeNoCertificate
		var ie *IdentityError
		if errors.As(aerr, &ie) {
			code = ie.Code
		}
		s.log.Warn("agent channel: identity rejected", "peer", addr, "code", code, "claimed_identity", claimedIdentity(leaf))
		return status.Error(codes.PermissionDenied, "identity not allowed")
	}
	release, ok := s.acquire(principal.Module)
	if !ok {
		s.stats.streamsRefused.Add(1)
		s.log.Warn("agent channel: stream refused, too many open streams", "peer", addr, "module", principal.Module)
		return status.Error(codes.ResourceExhausted, "too many open streams")
	}
	defer release()
	s.log.Info("agent channel: stream opened", "peer", addr, "module", principal.Module, "serviceaccount", principal.ServiceAccount.String())

	// The identity was verified when the connection was made, so the lifetime counts from
	// then, not from the start of this stream: a new stream on an old connection does not
	// extend how long a certificate, CA bundle or mapping is trusted.
	connStarted, hasStart := ctx.Value(connStartKey{}).(time.Time)
	if !hasStart {
		connStarted = s.now()
	}
	deadline, byCert := connStarted.Add(s.lim.MaxStreamLifetime), false
	if leaf.NotAfter.Before(deadline) {
		deadline, byCert = leaf.NotAfter, true
	}
	life := time.NewTimer(deadline.Sub(s.now()))
	defer life.Stop()
	idle := time.NewTimer(s.lim.IdleTimeout)
	defer idle.Stop()

	done := make(chan struct{})
	defer close(done)
	recv := make(chan recvResult)
	go func() {
		for {
			req, err := stream.Recv()
			select {
			case recv <- recvResult{req, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	streamBucket := newBucket(s.lim.StreamRate, s.lim.StreamBurst, s.now())
	id := principal.EventsIdentity()
	consecutive := 0
	for {
		select {
		case <-s.quit:
			return status.Error(codes.Unavailable, "core is shutting down")
		case <-life.C:
			s.stats.closedLimit.Add(1)
			if byCert {
				s.log.Info("agent channel: stream closed, client certificate expired", "peer", addr, "module", principal.Module)
				return status.Error(codes.Unauthenticated, "client certificate expired")
			}
			return status.Error(codes.DeadlineExceeded, "maximum stream lifetime reached, reconnect")
		case <-idle.C:
			s.stats.closedLimit.Add(1)
			return status.Error(codes.DeadlineExceeded, "idle timeout")
		case r := <-recv:
			if r.err != nil {
				if errors.Is(r.err, io.EOF) {
					return nil
				}
				if status.Code(r.err) == codes.ResourceExhausted {
					s.stats.oversize.Add(1)
				}
				return r.err
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(s.lim.IdleTimeout)

			reason := s.process(principal.Module, id, streamBucket, r.req)
			resp := &agentv1.IngestResponse{Seq: r.req.GetSeq(), Result: agentv1.Result_RESULT_ACCEPTED}
			if reason != agentv1.RejectReason_REJECT_REASON_UNSPECIFIED {
				resp.Result, resp.Reason = agentv1.Result_RESULT_REJECTED, reason
				s.stats.rejected[reason].Add(1)
				consecutive++
			} else {
				s.stats.accepted.Add(1)
				s.stats.byModule.inc(principal.Module)
				consecutive = 0
			}
			if err := stream.Send(resp); err != nil {
				return err
			}
			if consecutive >= s.lim.MaxConsecutiveRejects {
				s.stats.closedLimit.Add(1)
				s.log.Warn("agent channel: stream closed, too many rejected events in a row", "peer", addr, "module", principal.Module)
				return status.Error(codes.ResourceExhausted, "too many rejected events")
			}
		}
	}
}

// process runs every check on one request and queues the event. It returns
// REJECT_REASON_UNSPECIFIED if the event was queued.
func (s *Server) process(module string, id events.Identity, streamBucket *bucket, req *agentv1.IngestRequest) agentv1.RejectReason {
	now := s.now()
	// Rates first: the cheapest check, before any decoding.
	s.mu.Lock()
	identBucket := s.perIdentity[module]
	s.mu.Unlock()
	if !streamBucket.allow(now) || !identBucket.allow(now) || !s.global.allow(now) {
		return agentv1.RejectReason_REJECT_REASON_RATE_LIMITED
	}

	var ev events.Event
	var err error
	switch p := req.GetPayload().(type) {
	case *agentv1.IngestRequest_Event:
		if p.Event == nil {
			return agentv1.RejectReason_REJECT_REASON_MALFORMED
		}
		// The sender's trust level claim is ignored. Clearing it also stops an unknown enum
		// value from failing the conversion: the claim is overwritten below anyway.
		p.Event.TrustLevel = 0
		ev, err = events.FromProto(p.Event)
	case *agentv1.IngestRequest_CloudEventJson:
		if len(p.CloudEventJson) > events.MaxCloudEventBytes {
			return agentv1.RejectReason_REJECT_REASON_TOO_LARGE
		}
		ev, err = events.ParseCloudEvent(p.CloudEventJson)
	default:
		return agentv1.RejectReason_REJECT_REASON_MALFORMED
	}
	if err != nil {
		return agentv1.RejectReason_REJECT_REASON_INVALID_EVENT
	}

	// The module, instance and trust level come from the channel, never from the event.
	ev = events.ApplyIdentity(ev, id)
	opts := s.opts
	opts.Now = now
	if err := events.CheckWire(ev, opts); err != nil {
		return classify(err)
	}

	switch s.replay.add(id.Module, ev.ID, now) {
	case replayDuplicate:
		return agentv1.RejectReason_REJECT_REASON_DUPLICATE
	case replayFull:
		return agentv1.RejectReason_REJECT_REASON_OVERLOADED
	}
	if !s.enqueue(queued{event: ev, id: id}) {
		s.replay.forget(id.Module, ev.ID)
		return agentv1.RejectReason_REJECT_REASON_OVERLOADED
	}
	return agentv1.RejectReason_REJECT_REASON_UNSPECIFIED
}

// enqueue never blocks: a full queue refuses the event.
func (s *Server) enqueue(q queued) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.queue <- q:
		return true
	default:
		return false
	}
}

// classify maps a validation error to a stable reason code.
func classify(err error) agentv1.RejectReason {
	var ve *events.ValidationError
	if !errors.As(err, &ve) || len(ve.Violations) == 0 {
		return agentv1.RejectReason_REJECT_REASON_INVALID_EVENT
	}
	onlyTime := true
	for _, v := range ve.Violations {
		if v.Code == events.CodeTooLarge {
			return agentv1.RejectReason_REJECT_REASON_TOO_LARGE
		}
		if v.Code != events.CodeTimeSkew {
			onlyTime = false
		}
	}
	if onlyTime {
		return agentv1.RejectReason_REJECT_REASON_OUT_OF_WINDOW
	}
	return agentv1.RejectReason_REJECT_REASON_INVALID_EVENT
}

// limitListener caps the number of open connections.
type limitListener struct {
	net.Listener
	sem       chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
}

func newLimitListener(l net.Listener, n int) net.Listener {
	return &limitListener{Listener: l, sem: make(chan struct{}, n), closed: make(chan struct{})}
}

func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case l.sem <- struct{}{}:
	case <-l.closed:
		return nil, net.ErrClosed
	}
	c, err := l.Listener.Accept()
	if err != nil {
		<-l.sem
		return nil, err
	}
	return &limitConn{Conn: c, release: func() { <-l.sem }}, nil
}

func (l *limitListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

type limitConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}
