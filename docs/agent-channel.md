# Agent channel

How node agents and sibling modules send events to the core. Status: 🟡 **Built.** 🟢 for what the kind workflow measured, see [e2e-kind](e2e-kind.md): [run 52680738155](https://github.com/mercadoalex/titanops/actions/runs/52680738155) (S1 to S7) and [run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699) (S1 to S8), 2026-12-30. They showed mTLS with real cert-manager v1.22.0 on kind, identity from the certificate, refusal of no certificate, another CA and an unknown ServiceAccount, two modules correlated into one incident, one module alone giving none, client and server certificate rotation, and NetworkPolicy enforcement on kindnet. They used the reference client in a verifier image, not real module code. Everything else on this page stays 🟡 or ⚪. See [What is not proven](#what-is-not-proven).

Decision: [ADR 0004](adr/0004-core-topology.md) (gRPC with mutual TLS, certificates from cert-manager, SPIFFE-shaped identities). Threat model: [B1](threat-model.md#3-b1-node-agent-to-core). Trust boundaries: [architecture §3](architecture.md#3-trust-boundaries-and-agent-identity). Settings: [configuration](configuration.md#agent-channel). Event contract: [f2-contract-plan](f2-contract-plan.md) and [proto/README.md](../proto/README.md). Module authors: [module-integration-guide](module-integration-guide.md) describes the older module-side steps and does not cover this channel.

## What it is

One gRPC service, `titanops.agent.v1.AgentChannelService`, with one method, `Ingest`, a bidirectional stream. The agent sends events. The core answers each one. The server is the Go module `shared/titanops-agentchannel`. The core starts it from `cmd/titanops` when `TITANOPS_INGEST_GRPC_ENABLED=true`. It is **off by default**, and when on it **fails closed**: a missing or invalid setting stops the process at start. There is no plain gRPC mode.

```mermaid
flowchart LR
  AG["Agent or module<br/>client certificate"] -->|"TLS 1.3, client cert required"| TLS["Handshake<br/>CA bundle check"]
  TLS --> ID["Identity<br/>URI SAN, trust domain,<br/>allow-list to module"]
  ID --> LIM["Limits<br/>rates, caps, size"]
  LIM --> EV["events: module from certificate,<br/>CheckWire, replay check"]
  EV --> Q["Bounded queue"]
  Q --> ENG["Engine.IngestWire<br/>correlation"]
  ENG -.->|"never alone"| ACT["Guard, approval, actuator (F4)"]
```

Each step can reject. A failure at the TLS handshake, or in the identity step, ends the connection or the stream. A failure in the later steps rejects one event and keeps the stream open.

## What the channel proves and what it does not

| It proves | It does not prove |
|---|---|
| The sender holds a private key whose certificate was signed by the CA bundle the core trusts | That the event is true. Content is untrusted input |
| The certificate has one URI SAN that maps to one module, so `source.module` is set by the core, not by the sender | Which pod or node sent it. One identity belongs to a module and is shared by all its pods |
| The event passed `events.CheckWire` (shape, size, time window, secret screening) | That a sender is not compromised. A stolen certificate works until it expires or is removed |

Rules that follow:

- `ACCEPTED` means the event is in the core's bounded queue. It does not mean the core believed it or did anything about it. It also does not mean the engine has it yet: if the core stops and the shutdown deadline for the channel (10 s of the 30 s process deadline) ends before the queue is drained, queued events that were answered `ACCEPTED` are lost. After a stream error the agent resends, but an event whose `ACCEPTED` arrived before a forced stop is not resent. The channel gets its own 10 s budget so that one client holding a connection open after the GOAWAY cannot use the whole deadline and leave nothing for the modules and the HTTP server.
- An event never triggers an action alone. The channel calls `Engine.IngestWire`, never `Engine.Ingest` (which still accepts only `internal` events). Channel events carry `trust_level: channel_authenticated`.
- **Residual risk, not solved here.** The engine's spoofing guard needs events from at least 2 distinct trusted modules (`MinTrustedModules = 2`). With one identity per module, **two stolen module certificates are enough** to satisfy it. Once an executor exists, that is enough for the engine to recommend and run an action. Today the production executor is `correlation.FailingExecutor`, so no action runs. The ADR 0004 rule that a high-impact action needs a second independent signal and approval (L3) is F4 and is ⚪ planned. The test `TestTwoAuthenticatedModulesSatisfyTheEngineGuard` in `cmd/titanops` pins this behavior. One authenticated module alone cannot trigger an action or form an incident group (`cmd/titanops/ingest_grpc_test.go`).

## Protocol

Source: `proto/titanops/agent/v1/agent.proto`. Generated Go code is in `shared/titanops-agentchannel/gen`, checked in CI by `scripts/gen-agentchannel.sh --check` (job `events-codegen`).

| Item | Rule |
|---|---|
| Service and method | `AgentChannelService.Ingest(stream IngestRequest) returns (stream IngestResponse)` |
| Request | `seq` (chosen by the agent) and exactly one of `event` (`titanops.events.v1.Event`) or `cloud_event_json` (bytes, a structured-mode CloudEvents JSON document). Neither or both is `MALFORMED` |
| Response | `seq` (echo), `result` (`ACCEPTED` or `REJECTED`) and, when rejected, `reason` |
| Ordering | One response per request, in request order, with the same `seq`. The core does not use `seq` for anything else |
| Transport | TLS 1.3 only, client certificate required, ALPN `h2`, session tickets off |
| Reasons | `INVALID_EVENT`, `MALFORMED`, `OUT_OF_WINDOW`, `DUPLICATE`, `RATE_LIMITED`, `OVERLOADED`, `TOO_LARGE`. `UNAVAILABLE` exists in the schema but is reserved: the core never sends it |

What the core does with each event, in order:

1. Rate check: stream bucket, identity bucket (shared by the identity's streams), global bucket.
2. Decode. A protobuf `trust_level` claim is cleared and ignored. CloudEvents JSON is parsed with the codec of `shared/titanops-events`.
3. `events.ApplyIdentity`: `source.module` is set from the certificate, `source.instance` is always cleared, `trust_level` is set to `channel_authenticated`. Whatever the body claimed for these fields is gone, including claims of `tlapix`, `correlation`, `titanops` or `internal`.
4. `events.CheckWire`: shape, limits, time window, secret screening. It also rejects `internal`.
5. Replay check: the event id must not have been accepted from this identity within the window.
6. Non-blocking enqueue to the bounded queue. A full queue gives `OVERLOADED` and the id is forgotten so the agent can retry. The kernel is never blocked.
7. One worker takes events from the queue and calls `Engine.IngestWire`.

A rejection carries a stable code and never echoes the rejected value.

## Identity

The identity is the **single URI SAN** of the leaf certificate:

```
spiffe://<trust-domain>/ns/<namespace>/sa/<serviceaccount>
```

| Rule | Detail |
|---|---|
| Exactly one SAN | A DNS, e-mail or IP SAN, a second URI, or no SAN is rejected |
| Canonical form | Lower-case DNS characters. No user info, port, query, fragment, escapes, extra segments or empty segments. Scheme `spiffe`. The path is `/ns/<namespace>/sa/<serviceaccount>` and nothing else |
| Trust domain | Must equal `TITANOPS_INGEST_GRPC_TRUST_DOMAIN` |
| Leaf, not CA | A leaf certificate that says it is a CA is rejected |
| Allow-list | `(namespace, serviceaccount)` must be in `TITANOPS_INGEST_GRPC_IDENTITIES`, which maps it to a module |
| Unknown identity | `PERMISSION_DENIED` "identity not allowed". The identity is not echoed to the client. It is logged in the audit record |

Mapping format: `namespace/serviceaccount=module`, comma separated. Example: `titanops/earthworm-agent=earthworm,titanops/quack-agent=quack`.

Mapping rules, checked at start:

- **One identity per module.** A second mapping to the same module is refused.
- The module must be in the module registry (`events.DefaultModules`).
- `correlation` and `titanops` are **reserved** and refused. The engine's spoofing guard counts distinct trusted modules, and those two names are the core's own events.
- The trust domain is a DNS-style name, for example `cluster-a.titanops.local`. Choose one per installation and never reuse it across clusters, so a certificate from one cluster is useless in another.

Granularity today is per module, not per pod. Per-pod identity needs SPIRE (ADR 0004, upgrade path) and is ⚪ planned.

## Limits

Every limit has a finite default in `shared/titanops-agentchannel/limits.go`. There is no "unlimited". These are **starting values, not tuned by a load test**.

| Limit | Default | Environment variable | Chart value |
|---|---|---|---|
| Largest gRPC message | 160 KiB | none | none |
| Open connections | 256, counted from the TCP accept, so before the TLS handshake | none | none |
| Open connections per identity | 8, counted after the handshake. A certificate that maps to no module shares one key | none | none |
| Idle connection (no stream open) | closed after the idle timeout (5m) | `TITANOPS_INGEST_GRPC_IDLE_TIMEOUT` | `ingest.grpc.limits.idleTimeout` |
| Open streams, all identities | 128 | none | none |
| Open streams per identity | 4 | `TITANOPS_INGEST_GRPC_MAX_STREAMS_PER_IDENTITY` | `ingest.grpc.limits.maxStreamsPerIdentity` |
| Events per second per stream | The identity rate and burst (16, burst 200), also when the variables are unset | none | none |
| Events per second per identity | 16, burst 200 | `TITANOPS_INGEST_GRPC_IDENTITY_RATE`, `_IDENTITY_BURST` | `ingest.grpc.limits.identityRate`, `identityBurst` |
| Events per second, all identities | 64, burst 1000 | `TITANOPS_INGEST_GRPC_GLOBAL_RATE`, `_GLOBAL_BURST` | `ingest.grpc.limits.globalRate`, `globalBurst` |
| Stream lifetime | 1h, counted from the **connection** start | `TITANOPS_INGEST_GRPC_MAX_STREAM_LIFETIME` | `ingest.grpc.limits.maxStreamLifetime` |
| Idle timeout | 5m | `TITANOPS_INGEST_GRPC_IDLE_TIMEOUT` | `ingest.grpc.limits.idleTimeout` |
| TLS handshake timeout | 10s | none | none |
| Consecutive rejected events before the stream is closed | 100 | none | none |
| Queue to the engine | 1024 events, 1 worker | `TITANOPS_INGEST_GRPC_QUEUE_SIZE` | `ingest.grpc.limits.queueSize` |
| Replay memory | 262144 ids, 65536 per identity | `TITANOPS_INGEST_GRPC_REPLAY_MAX_ENTRIES`, `_REPLAY_MAX_PER_IDENTITY` | `ingest.grpc.limits.replayMaxEntries`, `replayMaxPerIdentity` |
| Replay window (TTL of an id) | 65 minutes | none | none |
| TLS file reload | 1m | `TITANOPS_INGEST_GRPC_RELOAD_INTERVAL` | `ingest.grpc.reloadInterval` |

Notes:

- **Sustained rate and the replay cache.** An accepted event id is remembered for the replay window (65 minutes, 3900 s). A module that sends at rate R fills R x 3900 entries, so the sustained rate must satisfy `identityRate x 3900 <= replayMaxPerIdentity` and `globalRate x 3900 <= replayMaxEntries`. The defaults are chosen to fit: 16/s x 3900 = 62400 of 65536 per module, and 64/s x 3900 = 249600 of 262144 in total. A burst above the sustained rate is fine while it lasts (burst 200). Earlier defaults (100/s and 500/s) did not fit: a module at its limit would fill its share after about 11 minutes and then be refused with `OVERLOADED` for most of an hour, and retries keep the cache full. If you raise a rate, raise the matching cache size (about 150 bytes per entry, to be confirmed with a load test), or lower the rate. The core logs a warning at start when a configuration does not fit. The sizes of the entries (not the rates) are the memory bound: 262144 entries is the cost of the default.
- A refused event is forgotten again (`OVERLOADED` from a full queue), so the agent can retry it. The bookkeeping for forgotten ids is compacted, so it stays within about twice the live entries.
- **Connections.** The 256 connection slots are taken when the TCP connection is accepted, before the TLS handshake, so an unauthenticated source that opens 256 connections and renews them every handshake timeout (10 s) can keep agents from connecting. The core has no per-source limit (it does not know the source behind a Service or NAT). The mitigation is the NetworkPolicy (`ingest.grpc.networkPolicy`, off by default, untested) or a network control in front of the port. This is a residual risk, listed in the threat model (D row). After the handshake, one module can hold at most 8 connections and a connection with no stream is closed after the idle timeout, so one valid certificate cannot use every slot or park connections.
- The core closes a connection at 80 percent of the stream lifetime (gRPC max connection age) so well-behaved clients reconnect before the hard limit.
- The stream is closed at the client certificate's expiry (`UNAUTHENTICATED` "client certificate expired").
- The replay window is as long as an event can stay valid: `MaxAge` 1h plus `MaxFutureSkew` 5m = 65 minutes. When the replay memory is full, the core refuses new events with `OVERLOADED` instead of forgetting ids.
- With `gateway.replicas` above 1, each replica has its own replay cache, queue and engine window. Keep 1 replica for now.

## Error and reject codes

Per-event results (the stream stays open):

| `reason` | Meaning | Who retries |
|---|---|---|
| `INVALID_EVENT` | Does not match the v1 contract: shape, limits, secret screening, unknown values, `internal` claimed | Nobody. Fix the sender |
| `MALFORMED` | No payload, both payloads, or an empty event | Nobody. Fix the sender |
| `OUT_OF_WINDOW` | Event time older than 1h or more than 5m ahead of the core's clock | Nobody. Check the clock. Do not resend an old event with a new time and the same id |
| `DUPLICATE` | This identity already got this event id within the window | Nobody. Treat as success: the first copy was accepted |
| `RATE_LIMITED` | Stream, identity or global bucket is empty | The agent, later, with backoff |
| `OVERLOADED` | Queue or replay memory is full | The agent, later, with backoff |
| `TOO_LARGE` | The event or the CloudEvents JSON is over the size limit | Nobody. Shrink the event |
| `UNAVAILABLE` | **Reserved. The core never sends it** (the value stays so that number 8 is not reused). A shutting-down core ends the stream with gRPC status `UNAVAILABLE` instead | n/a |

Stream closes (gRPC status):

| Status | Cause | Who retries |
|---|---|---|
| `PERMISSION_DENIED` "identity not allowed" | The certificate is valid but the identity is not allowed (wrong trust domain, unknown ServiceAccount, bad SAN shape) | Nobody until the mapping or certificate is fixed |
| `RESOURCE_EXHAUSTED` | Too many open streams (total or per identity), message over the size limit, or 100 rejected events in a row | The agent, after backoff, and after fixing the cause for the last two |
| `DEADLINE_EXCEEDED` | Stream lifetime reached, or idle for 5 minutes | The agent, at once: open a new connection |
| `UNAUTHENTICATED` "client certificate expired" | The certificate expired during the stream | The agent, after it has a new certificate |
| `UNAVAILABLE` | The core is shutting down, or the network broke | The agent, with backoff |

A client that fails the **TLS handshake** (no certificate, certificate from another CA, expired, server-only usage, TLS below 1.3, plain TCP or plain gRPC) gets a transport error and no gRPC status. See [Troubleshooting](#troubleshooting).

## Contract for module authors

What to send:

- An event in the v1 contract: either `titanops.events.v1.Event` or CloudEvents JSON. Do not put secrets, tokens or credentials in any field. The screening is a safety net and rejects obvious cases only.
- A fresh **UUID v7** id for every event (`events.NewUUIDv7()`). Keep the id when you resend the same event.
- `time` set from the sender's clock, in UTC. The core accepts 1 hour old and 5 minutes ahead of its own clock. Keep node clocks synced.
- At most 64 KiB encoded for a protobuf event. CloudEvents JSON may reach 144 KiB (`events.MaxCloudEventBytes`). The gRPC message limit is 160 KiB.

What the core ignores or overwrites: `source.module`, `source.instance` and `trust_level`, whatever you put there. Your module name comes from your certificate. If you need to say which pod emitted the event, use `subject.pod` or a label.

How to handle each outcome:

| Outcome | Do |
|---|---|
| `ACCEPTED` | Done. Do not send it again |
| `DUPLICATE` | Done. Same as accepted |
| `RATE_LIMITED`, `OVERLOADED` | Wait, then resend the same event with the same id. Use exponential backoff with jitter (for example 1s, 2s, 4s up to 60s). Drop the event after its time window (1h) |
| Other reasons | Do not resend. Log the code, fix the sender |
| Any stream error (a gRPC status, a broken connection, a timeout) | The outcome of the last event is unknown. Reconnect with backoff, then **resend the same event with the same id**. This is safe because the core answers `DUPLICATE` for an id it already accepted |

Other rules:

- Read the certificate and key files **at each new connection**, not once at start, so renewed certificates are picked up. The reference client does this. Read the CA bundle that signs the core's server certificate once, or at each connection.
- Verify the server certificate against `ca.crt` and the server name `<fullname>-ingest.<namespace>.svc` (a DNS name the chart puts in the server certificate).
- Send one event at a time per stream, or pipeline and match answers by `seq`. Use more streams only up to the per-identity limit (4).
- The replay cache is in memory. After a core restart an id from the last 65 minutes can be accepted once more. The engine has its own dedup window ([configuration](configuration.md): `TITANOPS_DEDUP_WINDOW`), which is separate.

### Go example

`shared/titanops-agentchannel/client` is the reference client. It sends one event at a time and waits for the answer. It reads the certificate and key files at every new connection and the CA file once, in `Dial`. After an error the next `Send` opens a new stream. This example compiles against the current API (checked with `go vet`; it was not run against a core).

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/mercadoalex/titanops/shared/titanops-agentchannel/client"
	events "github.com/mercadoalex/titanops/shared/titanops-events"
)

func main() {
	c, err := client.Dial(client.Config{
		Address:    "titanops-ingest.titanops.svc:9443",
		ServerName: "titanops-ingest.titanops.svc",
		CertFile:   "/etc/titanops/client-tls/tls.crt",
		KeyFile:    "/etc/titanops/client-tls/tls.key",
		CAFile:     "/etc/titanops/client-tls/ca.crt",
	})
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()

	ev := events.Event{
		SchemaVersion: 1,
		ID:            events.NewUUIDv7(), // keep this id if you send the event again
		Time:          time.Now().UTC(),
		Type:          "earthworm.heartbeat.gap",
		Severity:      events.SeverityMedium,
		Subject:       events.Subject{Namespace: "payments", Node: "node-a"},
		Evidence: []events.Evidence{{
			Kind:       "heartbeat",
			Summary:    "no heartbeat for 90 seconds",
			Attributes: map[string]string{"gap_seconds": "90"},
		}},
	}
	// source.module and trust_level are set by the core from the certificate.

	for attempt := 0; attempt < 5; attempt++ {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		res, err := c.Send(ctx, ev)
		cancel()
		switch {
		case err != nil:
			// Outcome unknown. Sending the same id again is safe (DUPLICATE).
			log.Printf("stream error, retrying: %v", err)
		case res.Accepted || res.Reason == "DUPLICATE":
			return
		case res.Retryable:
			log.Printf("rejected %s, retrying", res.Reason)
		default:
			log.Fatal(errors.New("rejected " + res.Reason + ", do not retry"))
		}
		time.Sleep(time.Duration(1<<attempt) * time.Second) // add jitter in real code
	}
	fmt.Println("gave up")
}
```

`Result.Retryable` is true for `RATE_LIMITED` and `OVERLOADED` (and for the reserved `UNAVAILABLE` reason, which the core never sends). A shutdown or a broken connection is a stream error: reconnect and resend.

### Use the client from another repository

The reference client is a published Go module. Another repository (quack, earthworm, db-sensor-operator) imports it like this:

```sh
GOWORK=off go get github.com/mercadoalex/titanops/shared/titanops-agentchannel@v0.1.0
```

- Module path: `github.com/mercadoalex/titanops/shared/titanops-agentchannel`. Import `.../client`.
- Tag: `shared/titanops-agentchannel/v0.1.0`. The tag name is the module directory plus the version, which is how Go finds a module in a subdirectory.
- The module requires `shared/titanops-events` at a tagged version (`v0.2.0` or later) and has no `replace` directive. Go ignores `replace` directives of dependencies, so a relative `replace` would stop every consumer from building. `scripts/check-published-modules.sh` (CI job `published-modules`) fails if that comes back.
- Build the consumer with `GOWORK=off` unless it is meant to use local sources, so that a stray `go.work` does not hide a resolution problem.
- Proxies: grpc-go honors `HTTPS_PROXY`, `ALL_PROXY` and `NO_PROXY`. In a cluster with these set, add the core's Service name (for example `.svc`) to `NO_PROXY`, or set `client.Config.DisableProxy` to `true`. `DisableProxy` connects straight to `Address` and ignores the proxy variables. The default (`false`) keeps the proxy behavior.

### Note for Rust (tlapix)

Tlapix needs its own client. It must follow the same contract: gRPC over TLS 1.3 with a client certificate, the protobuf in `proto/titanops/agent/v1/agent.proto` (generate with `tonic`/`prost`), the same retry rules, and its own port of the event validation rules. No Rust client exists yet. The clients of tlapix, quack, earthworm and db-sensor-operator are separate later pull requests in their own repositories.

## Operations

### Enable it with cert-manager

Needs cert-manager in the cluster. `helm lint` and `helm template` do not need its CRDs.

```yaml
# values.yaml
ingest:
  grpc:
    enabled: true
    trustDomain: cluster-a.titanops.local
    identities:
      - namespace: titanops
        serviceAccount: earthworm-agent
        module: earthworm
    certManager:
      enabled: true
      clientCertificates:
        - name: earthworm-agent
          serviceAccount: earthworm-agent
          secretName: earthworm-agent-ingest-tls
```

The chart then renders:

- A ClusterIP Service `<fullname>-ingest` on port 9443 to the container port `ingest-grpc`.
- A self-signed bootstrap Issuer, a CA Certificate, a CA Issuer `<fullname>-ingest-ca`, and the server Certificate (Secret `<fullname>-ingest-tls` with `tls.crt`, `tls.key`, `ca.crt`).
- One client Certificate per `clientCertificates` entry, with one URI SAN `spiffe://<trustDomain>/ns/<release namespace>/sa/<serviceAccount>`, usages `digital signature` and `client auth`, duration 24h, renew before 8h. The Secret has `tls.crt`, `tls.key` and `ca.crt`.

The `ca.crt` of the Secret is the CA the client uses to verify the server and the CA the core uses to verify clients.

The same client Certificate, applied by hand (for a module in another release or namespace), looks like this. The URI namespace must be the namespace of the module's ServiceAccount, and the mapping must list it:

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: quack-agent
  namespace: quack
spec:
  secretName: quack-agent-ingest-tls
  duration: 24h
  renewBefore: 8h
  uris:
    - spiffe://cluster-a.titanops.local/ns/quack/sa/quack-agent
  usages: [digital signature, client auth]
  privateKey: {algorithm: ECDSA, size: 256, rotationPolicy: Always}
  issuerRef: {name: <fullname>-ingest-ca, kind: Issuer, group: cert-manager.io}
```

An `Issuer` is namespaced and can only be referenced from its own namespace. A module in another namespace needs a `ClusterIssuer` or a copy of the CA there. The chart does not create either. The field names above follow the cert-manager v1 API and **have not been validated against the CRDs**: the YAML is rendered by the chart test, not applied.

### Enable it with your own PKI

Set `ingest.grpc.tls.existingSecret` to a Secret you manage with keys `tls.crt`, `tls.key` and `ca.crt`. Set exactly one of `tls.existingSecret` and `certManager.enabled`. The render fails if both or neither is set. Requirements:

- Server certificate: usage `server auth`, DNS names that include `<fullname>-ingest.<namespace>.svc`.
- Client certificates: usage `client auth`, exactly one URI SAN in the canonical form above, and nothing else in the SAN extension.
- `ca.crt` is the bundle that signs the client certificates.

### Who can mint an identity

Anyone who can create a cert-manager `Certificate` that references the chart's CA Issuer (`<fullname>-ingest-ca`) can mint **any** identity, including the identity of any mapped module. The mapping does not check who asked. Restrict this:

- Kubernetes RBAC: only the platform team may create `certificates.cert-manager.io` in the release namespace, or anywhere an Issuer reference can resolve.
- An admission policy (for example Kyverno or ValidatingAdmissionPolicy) that limits which `uris` a Certificate may request, and by whom.
- Cert-manager's approver policy, if you run it, instead of auto-approval.

The chart adds no Role or ClusterRole. `scripts/check-chart-rbac.sh` checks that with the channel on.

### NetworkPolicy

Off by default (`ingest.grpc.networkPolicy.enabled: false`). It needs a CNI that enforces NetworkPolicy and labels that match your module pods. Enforcement is untested. When on, `from` is required (an empty list fails the render). The policy allows the gateway HTTP port from everywhere (otherwise selecting the pod would block it) and the ingest port only from the `from` peers.

```yaml
ingest:
  grpc:
    networkPolicy:
      enabled: true
      from:
        - namespaceSelector:
            matchLabels: {kubernetes.io/metadata.name: titanops}
          podSelector:
            matchLabels: {titanops.io/ingest-client: "true"}
```

The probes use the HTTP port and are not affected. The ingest port has no probe.

### Rotation

| What | How | Needs restart |
|---|---|---|
| Server certificate | cert-manager renews the Secret. The core re-reads `tls.crt`, `tls.key` and `ca.crt` every `reloadInterval` (1m). A change applies to **new handshakes** only. Kubelet takes about a minute to project a changed Secret (assumed, not measured) | No |
| Client certificate | cert-manager renews the module's Secret. The reference client reads the files at every new connection. Connections are recycled at 80 percent of the stream lifetime (48 minutes by default) and certificates last 24h, so the new one is used well before expiry | No |
| A bad file | The core keeps the previous configuration and counts a reload error. Look for the log line "TLS reload failed" | No |

**Automatic CA renewal.** The chart's CA Certificate renews itself (`caRenewBefore`, 720h before the end of `caDuration`). It uses `rotationPolicy: Never`, so a renewed CA keeps its private key and subject: client certificates issued before the renewal still verify against the new CA certificate, and the `ca.crt` that cert-manager copies into the Secrets stays valid for them. With `Always`, the next server certificate renewal would have put only the new CA into `ca.crt` and every client certificate signed by the old key would have been refused until reissued. That follows from how X.509 chains are verified (issuer name and signature key), **it has not been run with a real cert-manager**. Changing the CA key is not automatic. Use the manual procedure below.

**CA rotation, step by step** (overlapping bundle, a new CA key):

1. Create the new CA. Build a bundle with the old and the new CA in `ca.crt` of the core's Secret. The core re-reads it and trusts both for client certificates. Clients verify the server with their own `ca.crt`, so give them the combined bundle as well.
2. Issue the new server certificate and new client certificates from the new CA. Wait until every module client has reconnected with its new certificate (at most the stream lifetime plus the Secret projection delay).
3. Remove the old CA from the bundle. Open streams that were authenticated with an old certificate end at the stream lifetime. New handshakes with an old certificate fail.
4. To cut off old connections now, restart the pod.

### Emergency revocation

There is no CRL and no OCSP. To revoke:

- **A stolen certificate**: remove the CA that signed it from the bundle (this revokes every certificate from that CA), or remove the identity from `ingest.grpc.identities`, then restart the pod. Without a restart the change applies to new connections, and open streams end within `maxStreamLifetime` (1h by default). A restart cuts them at once.
- Short certificate life (24h) is the second control. A stolen certificate cannot outlive its expiry, and the core closes a stream at certificate expiry.

### Audit logs

The core writes `slog` records. No secret or key material is logged.

| Event | Fields |
|---|---|
| Handshake failure | peer address, `class` from a closed set. The raw TLS error is not logged because it can contain text the peer chose. The claimed identity is not available: the handshake failed before any handler ran |
| Identity rejected after the handshake | peer address, a code, the claimed identity URI (bounded and quoted) |
| Stream opened | peer, module, ServiceAccount |
| Stream refused or closed by a limit | peer, module |
| TLS reload success or failure | the error text of the failure |
| Engine refused a queued event | module, error |

At shutdown the core logs the totals of the counters.

### Troubleshooting

| What you see | Meaning |
|---|---|
| Log: "authentication failed at the TLS handshake", `class=no_client_certificate` | The client sent no certificate (a fake agent, or a client that did not load its files) |
| `class=unknown_authority` | The client certificate was not signed by a CA in the core's bundle |
| `class=certificate_expired_or_not_yet_valid` | The client certificate is expired or its start is in the future (check clocks) |
| `class=certificate_invalid` | Another certificate problem, for example the wrong key usage (a server-only certificate used as a client) |
| `class=tls_version_too_low` | The client offered TLS 1.2 or lower |
| `class=not_tls` | Plain TCP, HTTP or plain gRPC on the TLS port |
| `class=no_h2` | The client did not offer ALPN `h2` |
| `class=closed_during_handshake`, `class=other` | The peer left, or an error not in the list. Compare with the client's log |
| Log: "identity rejected", with a code and `claimed_identity` | The certificate is valid but the identity is wrong: trust domain, namespace, ServiceAccount, or SAN shape. Compare with the mapping |
| Client gets `PERMISSION_DENIED` | Same as above. The client never sees the identity text |
| Client gets `RESOURCE_EXHAUSTED` | Too many streams, an oversize message, or 100 rejected events in a row. Check the reject reasons |
| Client gets `DEADLINE_EXCEEDED` | The stream lived 1h or was idle 5 minutes. Reconnect |
| Client gets `UNAUTHENTICATED` "client certificate expired" | The certificate expired. Check that cert-manager renewed it and the file was reloaded |
| Many `OVERLOADED` | The queue is full, or the replay memory is full. The engine may be slow. There is no metrics endpoint yet, so read the log |
| Process exits at start with `TITANOPS_INGEST_GRPC_...: ...` | A missing or invalid setting. The message names the variable |
| Log: "TLS reload failed, keeping the previous certificate and CA bundle" | A bad file in the Secret. The old files stay in use |

## Known limitations

- **No metrics endpoint.** Counters exist in memory (`agentchannel.Server.Stats`): streams, handshake failures, identity rejected, events accepted and rejected by reason, accepted by module, oversize, closed by limit, delivered to the engine, sink errors, queue depth, replay entries, TLS reloads and errors, server certificate `NotAfter`. Exposition belongs to F3.5. Only the shutdown log line prints totals.
- **One replica.** Each replica has its own replay cache, queue and engine window.
- **No per-pod identity.** One identity per module. A stolen certificate can speak as the module from anywhere until it expires or is removed.
- **No revocation list.** See [Emergency revocation](#emergency-revocation). Removing a CA or an identity applies to new connections. Open streams end within `maxStreamLifetime`.
- **Handshake failures lack the claimed identity.** Only the peer address and a class are logged.
- **The replay cache is in memory.** A restarted core accepts a replayed event once within the window. The engine's dedup window is separate.
- **Two stolen certificates satisfy the engine guard.** See [the trust section](#what-the-channel-proves-and-what-it-does-not). The second signal and approval are F4.
- The audit hash chain is F3.7 and ⚪ planned.

## What is not proven

- **Cluster run: one node, one replica, reference client only.** The kind workflow passed ([run 52680738155](https://github.com/mercadoalex/titanops/actions/runs/52680738155), [run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699)). It did not cover several replicas, PostgreSQL, load, a cloud cluster or other Kubernetes versions.
- **cert-manager v1.22.0 only.** The Issuer and Certificate YAML was applied and issued working certificates in the kind runs, including reissue after Secret deletion. Other cert-manager versions are not tested.
- **No real module client.** The clients of tlapix, quack, earthworm and db-sensor-operator do not exist yet. Only the reference Go client was tested. The kind workflow also uses only the reference client, in a verifier image. Earthworm (PR #24) and quack (PR #20) have gRPC clients on their `main` branches now. Deploying the real earthworm server image as a client in the workflow is the next step and is not done. Quack's runtime needs privileged BPF.
- **No load test.** The defaults are starting values.
- **NetworkPolicy enforcement** depends on the CNI. Scenario S8 passed on kindnet ([run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699)): an unlabelled pod got `i/o timeout`, a labelled pod connected and its event was accepted, after a control step showed enforcement. Other CNIs are untested. S8 reports SKIP if the cluster does not enforce it.
- **Secret projection delay** for rotation: S7 passed in both runs (client serial 3e079cf9... to 643afa39..., server rotation accepted within the 240 s budget). The delay itself was not recorded as a number.
- **Metrics** are counters in memory with no endpoint.

What is tested (unit and integration tests under `-race`, in `shared/titanops-agentchannel` and `cmd/titanops`): a fake agent without a certificate is rejected at the TLS handshake (the plan's acceptance criterion for F3.8); a certificate from another CA, an expired one and a server-only one are rejected; 16 identity policy cases; module, instance and trust overrides; replay; oversize; flood; rate buckets; full queue without blocking; stream caps, idle and lifetime limits; TLS 1.2, plain TCP and plain gRPC rejected; graceful and forced shutdown; TLS reload including CA added and removed; fail-closed start; a fuzz test of the SAN parser; the reference client; the end-to-end path with the real correlation engine; the chart render. A mutation script (`scripts/mutation-check-agentchannel.py`, not in CI, about 10 minutes) ran 59 mutants of the guards: 56 were killed and 3 survive as documented equivalents (`reload-config-used`, `uri-scheme`, `checkwire`). The 11 added after the first review cover the connection caps, the idle connection, the replay cache bookkeeping, the default rates against the replay cache, the stream rate default, the capacity warning, the shutdown budget and the CA rotation policy of the chart.
