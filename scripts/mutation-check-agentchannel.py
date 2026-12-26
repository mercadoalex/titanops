#!/usr/bin/env python3
"""Mutation checks for the agent channel guards (F3.8). Not run in CI (it takes minutes).

For each mutant it changes one guard in the source, runs the tests of the package, and expects
them to FAIL. A mutant whose tests still pass SURVIVED: the guard has no test that needs it, or
the mutant is equivalent (the line is defense in depth behind another guard, and says so below).
The source file is restored after every mutant, also on Ctrl-C.

    GOTOOLCHAIN=go1.26.12 scripts/mutation-check-agentchannel.py            # all mutants
    scripts/mutation-check-agentchannel.py client-cert-required              # by name
"""
import subprocess, sys, os

root = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
AC = "shared/titanops-agentchannel"
CMD = "cmd/titanops"

# name, file, old text, new text, package dir, test run filter ("" = all), note
M = [
 ("client-cert-required", f"{AC}/tlsconfig.go", "ClientAuth:             tls.RequireAndVerifyClientCert", "ClientAuth:             tls.NoClientCert", AC, "", ""),
 ("client-cert-verified", f"{AC}/tlsconfig.go", "ClientAuth:             tls.RequireAndVerifyClientCert", "ClientAuth:             tls.RequireAnyClientCert", AC, "", ""),
 ("tls13-minimum", f"{AC}/tlsconfig.go", "MinVersion:             tls.VersionTLS13", "MinVersion:             tls.VersionTLS12", AC, "", ""),
 ("session-tickets-off", f"{AC}/tlsconfig.go", "SessionTicketsDisabled: true", "SessionTicketsDisabled: false", AC, "", ""),
 ("reload-config-used", f"{AC}/tlsconfig.go", "return s.cur.Load().cfg, nil", "return s.cur.Load().cfg.Clone(), nil", AC, "", "equivalent: a clone has the same policy"),
 ("san-exactly-one-uri", f"{AC}/identity.go", "len(cert.URIs) != 1 ||", "len(cert.URIs) < 1 ||", AC, "", ""),
 ("san-no-dns", f"{AC}/identity.go", "len(cert.DNSNames) != 0 ||", "false ||", AC, "", ""),
 ("san-no-email", f"{AC}/identity.go", "len(cert.EmailAddresses) != 0 ||", "false ||", AC, "", ""),
 ("san-no-ip", f"{AC}/identity.go", "len(cert.IPAddresses) != 0 {", "false {", AC, "", ""),
 ("leaf-not-ca", f"{AC}/identity.go", "if cert.IsCA {", "if false {", AC, "", ""),
 ("trust-domain-checked", f"{AC}/identity.go", "if td != p.TrustDomain {", "if td != p.TrustDomain && false {", AC, "", ""),
 ("mapping-fail-closed", f"{AC}/identity.go", "if !ok {\n\t\treturn Principal{}, reject(CodeUnmapped)", "if !ok && false {\n\t\treturn Principal{}, reject(CodeUnmapped)", AC, "", ""),
 ("uri-canonical-form", f"{AC}/identity.go", 'if u.String() != "spiffe://"+td+"/ns/"+ns+"/sa/"+name {', "if false {", AC, "", ""),
 ("uri-scheme", f"{AC}/identity.go", 'u.Scheme != "spiffe"', 'u.Scheme == ""', AC, "", "equivalent: the canonical-string check rejects any other scheme too (defense in depth)"),
 ("reserved-modules", f"{AC}/identity.go", "if ReservedModules[mod] {", "if false {", AC, "", ""),
 ("one-identity-per-module", f"{AC}/identity.go", "if other, dup := seen[mod]; dup {", "if other, dup := seen[mod]; dup && false {", AC, "", ""),
 ("module-override", f"{AC}/server.go", "ev = events.ApplyIdentity(ev, id)", "_ = events.ApplyIdentity", AC, "", ""),
 ("instance-cleared", f"{AC}/identity.go", "return events.Identity{Authenticated: true, Module: p.Module}", 'return events.Identity{Authenticated: true, Module: p.Module, Instance: "x"}', AC, "", ""),
 ("checkwire", f"{AC}/server.go", "if err := events.CheckWire(ev, opts); err != nil {", "if err := events.Check(ev, opts); err != nil {", AC, "", "equivalent while ApplyIdentity runs first (CheckWire is defense in depth); Engine.IngestWire also calls CheckWire"),
 ("rate-stream", f"{AC}/server.go", "!streamBucket.allow(now) ||", "false ||", AC, "", ""),
 ("rate-identity", f"{AC}/server.go", "!identBucket.allow(now) ||", "(!identBucket.allow(now) && false) ||", AC, "", ""),
 ("rate-global", f"{AC}/server.go", "|| !s.global.allow(now)", "|| false", AC, "", ""),
 ("replay-dedupe", f"{AC}/server.go", "switch s.replay.add(id.Module, ev.ID, now) {", "switch replayNew {", AC, "", ""),
 ("replay-per-identity", f"{AC}/limits.go", "k := replayKey{module, id}\n\tif _, dup := c.seen[k]; dup {", 'k := replayKey{"", id}\n\tif _, dup := c.seen[k]; dup {', AC, "", ""),
 ("replay-bounded", f"{AC}/limits.go", "if len(c.seen) >= c.maxTotal ||", "if false ||", AC, "", ""),
 ("replay-forget-on-overload", f"{AC}/server.go", "s.replay.forget(id.Module, ev.ID)", "_ = ev", AC, "", ""),
 ("time-window", f"{AC}/server.go", "opts.Now = now", "opts.Now = now.Add(48 * time.Hour)", AC, "", ""),
 ("cert-expiry-closes-stream", f"{AC}/server.go", "if leaf.NotAfter.Before(deadline) {", "if false {", AC, "", ""),
 ("lifetime-from-connection", f"{AC}/server.go", "deadline, byCert := connStarted.Add(s.lim.MaxStreamLifetime), false", "deadline, byCert := s.now().Add(s.lim.MaxStreamLifetime), false; _ = connStarted", AC, "", ""),
 ("idle-timeout", f"{AC}/server.go", "\t\tcase <-idle.C:\n\t\t\ts.stats.closedLimit.Add(1)", "\t\tcase <-s.quit:\n\t\t\ts.stats.closedLimit.Add(1)", AC, "", ""),
 ("max-consecutive-rejects", f"{AC}/server.go", "if consecutive >= s.lim.MaxConsecutiveRejects {", "if false {", AC, "", ""),
 ("stream-cap-per-identity", f"{AC}/server.go", "|| s.openBy[module] >= s.lim.MaxStreamsPerIdentity {", "|| false {", AC, "", ""),
 ("stream-cap-total", f"{AC}/server.go", "if s.streams >= s.lim.MaxStreams ||", "if false ||", AC, "", ""),
 ("queue-never-blocks", f"{AC}/server.go", "\tdefault:\n\t\treturn false\n\t}\n}", "\t}\n}", AC, "", "removes the default branch: the send blocks"),
 ("max-message-size", f"{AC}/server.go", "grpc.MaxRecvMsgSize(lim.MaxMessageBytes)", "grpc.MaxRecvMsgSize(1<<30)", AC, "", ""),
 ("cloudevent-size", f"{AC}/server.go", "if len(p.CloudEventJson) > events.MaxCloudEventBytes {", "if false {", AC, "", "killed: ParseCloudEvent checks the same bound but answers INVALID_EVENT, this guard answers TOO_LARGE (the test pins the reason)"),
 ("shutdown-drains-queue", f"{AC}/server.go", "\t\tclose(s.queue)\n\t}\n\ts.mu.Unlock()\n\tdrained", "\t\tclose(s.queue)\n\t}\n\ts.mu.Unlock()\n\ts.workCancel()\n\tdrained", AC, "", ""),
 ("shutdown-ends-streams", f"{AC}/server.go", "\t\tcase <-s.quit:\n\t\t\treturn status.Error(codes.Unavailable, \"core is shutting down\")\n\t\tcase <-life.C:", "\t\tcase <-life.C:", AC, "", ""),
 ("tls-files-required", f"{AC}/tlsconfig.go", 'if f.CertFile == "" || f.KeyFile == "" || f.ClientCAFile == "" {', "if false {", AC, "", ""),
 ("policy-validated-at-start", f"{AC}/server.go", "if err := cfg.Policy.Validate(cfg.Events.Modules); err != nil {", "if err := cfg.Policy.Validate(cfg.Events.Modules); err != nil && false {", AC, "", ""),
 ("limits-validated-at-start", f"{AC}/server.go", "if err := lim.validate(); err != nil {", "if err := lim.validate(); err != nil && false {", AC, "", ""),
 ("handshake-audit", f"{AC}/server.go", "c.s.stats.handshakeFailures.Add(1)", "_ = c", AC, "", ""),
 ("identity-rejection-audit", f"{AC}/server.go", 's.log.Warn("agent channel: identity rejected"', 's.log.Debug("agent channel: identity rejected"', AC, "", ""),
 ("reload-keeps-old-on-error", f"{AC}/tlsconfig.go", "snap, err := loadTLS(s.files)\n\tif err != nil {\n\t\treturn false, err\n\t}\n\tif snap.digest", "snap, err := loadTLS(s.files)\n\tif err != nil {\n\t\ts.cur.Store(&tlsSnapshot{cfg: &tls.Config{}})\n\t\treturn false, err\n\t}\n\tif snap.digest", AC, "", ""),
 ("cmd-enabled-requires-config", f"{CMD}/ingest_grpc.go", 'if v == "" {\n\t\t\treturn c, fmt.Errorf("%s: required when', 'if v == "" && false {\n\t\t\treturn c, fmt.Errorf("%s: required when', CMD, "", ""),
 ("cmd-policy-validated", f"{CMD}/ingest_grpc.go", "if err := c.Policy.Validate(nil); err != nil {", "if false {", CMD, "", ""),
 ("cmd-off-by-default", f"{CMD}/ingest_grpc.go", 'case "", "false":', 'case "":', CMD, "", ""),
 ("cmd-run-fails-closed", f"{CMD}/main.go", "ingest, err = startIngestGRPC(cfg.IngestGRPC, engine, hooks.ingestListener)\n\t\tif err != nil {\n\t\t\treturn err\n\t\t}", "ingest, err = startIngestGRPC(cfg.IngestGRPC, engine, hooks.ingestListener)\n\t\tif err != nil {\n\t\t\tlog.Printf(\"%v\", err)\n\t\t\tingest = nil\n\t\t}", CMD, "", ""),
]

M += [
 ("max-connections", f"{AC}/server.go", "newLimitListener(lis, s.lim.MaxConnections)", "newLimitListener(lis, 1<<20)", AC, "", ""),
 ("max-connections-per-identity", f"{AC}/server.go", "if s.connsBy[module] >= s.lim.MaxConnectionsPerIdentity {", "if false {", AC, "", ""),
 ("connection-slot-released", f"{AC}/server.go", "return &countedConn{Conn: nc, release: release}, ai, nil", "_ = release\n\treturn nc, ai, nil", AC, "", ""),
 ("max-connection-idle", f"{AC}/server.go", "MaxConnectionIdle:     lim.IdleTimeout,", "", AC, "", ""),
 ("replay-order-compaction", f"{AC}/limits.go", "if c.dead > 1024 && c.dead*2 > len(c.order)-c.head {", "if false {", AC, "", ""),
 ("default-identity-rate-fits-replay", f"{AC}/limits.go", "defF(&l.IdentityRate, 16)", "defF(&l.IdentityRate, 100)", AC, "", ""),
 ("default-global-rate-fits-replay", f"{AC}/limits.go", "defF(&l.GlobalRate, 64)", "defF(&l.GlobalRate, 500)", AC, "", ""),
 ("stream-rate-follows-identity", f"{AC}/limits.go", "defF(&l.StreamRate, l.IdentityRate)", "defF(&l.StreamRate, 50)", AC, "", ""),
 ("replay-capacity-warning", f"{AC}/server.go", 'if w := lim.ReplayCapacityWarning(maxAge + skew); w != "" {', 'if w := ""; w != "" {', AC, "", ""),
 ("cmd-stop-budget", f"{CMD}/ingest_grpc.go", "context.WithTimeout(ctx, ingestStopBudget)", "context.WithTimeout(ctx, time.Hour)", CMD, "", ""),
 ("chart-ca-keeps-key", "helm/titanops/templates/ingest-grpc.yaml", "rotationPolicy: Never", "rotationPolicy: Always", CMD, "", "needs helm: run with HELM=... TITANOPS_REQUIRE_HELM=1, else the chart tests skip and this survives"),
]

def run_tests(pkg, flt):
    env = dict(os.environ)
    env.setdefault("GOTOOLCHAIN", "go1.26.12")
    cmd = ["go", "test", "-count=1", "-timeout", "240s"]
    if flt:
        cmd += ["-run", flt]
    cmd.append(".")
    p = subprocess.run(cmd, cwd=os.path.join(root, pkg), env=env, capture_output=True, text=True)
    return p.returncode, p.stdout + p.stderr

def main():
    only = set(sys.argv[1:])
    survived, killed, skipped = [], [], []
    for name, f, old, new, pkg, flt, note in M:
        if only and name not in only:
            continue
        path = os.path.join(root, f)
        src = open(path).read()
        if src.count(old) != 1:
            print(f"SKIP     {name}: pattern found {src.count(old)} times in {f}")
            skipped.append(name)
            continue
        try:
            open(path, "w").write(src.replace(old, new))
            rc, out = run_tests(pkg, flt)
        finally:
            open(path, "w").write(src)
        if rc != 0:
            how = "build error" if "[build failed]" in out else "tests failed"
            print(f"KILLED   {name} ({how})")
            killed.append(name)
        else:
            print(f"SURVIVED {name}" + (f"  note: {note}" if note else ""))
            survived.append(name)
    print(f"\n{len(killed)} killed, {len(survived)} survived, {len(skipped)} skipped")
    sys.exit(1 if skipped else 0)

if __name__ == "__main__":
    main()
