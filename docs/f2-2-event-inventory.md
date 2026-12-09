# F2.2 inventory: event, incident and action types

Scope: every Go module in `go.work`, `proto/` and `dashboard/src`, at main 293fa4d. This is the input for F2.2 (see `plan-security-wiring-apis.md`). Target type: `events.Event` in `shared/titanops-events` (`event.go`).

Decision keys:

- **migrate**: the type is replaced by `events.Event` (or a type built on it).
- **edge**: kept only as a deprecated legacy shape, with converters to and from `events.Event`.
- **separate**: not an event; stays as its own concept.
- **F2.3**: left for the module conversion step.

## Baseline (unchanged branch)

Build, vet and `go test -race -count=1 ./...` are green in all 16 `go.work` modules. `GOWORK=off go test` in `shared/titanops-events`, `scripts/gen-events.sh --check`, `scripts/check-events-breaking.sh` and `scripts/check-chart-rbac.sh` also pass. Wall time per module is 0 to 10 s (slowest: `shared/titanops-export`, 10 s; `shared/titanops-events`, 6 s).

## Event types

| Type | File | Fields | Producers | Consumers | External callers | Decision |
|---|---|---|---|---|---|---|
| `export.Event` | `shared/titanops-export/exporter.go:134` | Namespace, Timestamp, Severity (string), Module, EventType, Payload `[]byte`, Node, Pod, EventID, Labels | earthworm `agent.go`, ebeecontrol `agent.go`, ollinai `poller.go`, `verifier.go`, `webhook.go`, `exporttest/conformance.go`, `eval/runner` | exporter, buffer, multi-exporter, all backends, platform bus, correlation engine | NATS subject `titanops.ollinai.events`; backends (Splunk, Datadog, Dynatrace, webhook) via serialized form | **edge** for in-repo modules (deprecated, removed in F2.3). Pipeline moves to `events.Event` |
| `export.CloudEvent`, `CloudEventData` | `shared/titanops-export/cloudevents.go:21,37` | CloudEvents 1.0 envelope, type `io.titanops.event.v1`, extensions namespace/severity/module | export serializer | CloudEvents-format backends | external receivers of the CloudEvents format | **migrate** to `events.CloudEvent` (`shared/titanops-events/cloudevents.go`). The wire change needs a note in `export-sinks.md` |
| `events.Event` | `shared/titanops-events/event.go:82` | SchemaVersion, ID, Time, Type, Severity, Source{Module,Instance}, TrustLevel, Subject, Evidence[], Labels | none yet in the pipeline | none yet | proto `titanops.events.v1.Event` | **target** |
| `events.CloudEvent`, `CloudEventData` | `shared/titanops-events/cloudevents.go:34,49` | CloudEvents form of `events.Event` | `events` package | none yet | none | **target** |
| `platform.EventHandler`, `EventFilter` | `shared/titanops-platform/platform.go:95,98` | handler takes `export.Event`; filter has Module, EventType, MinSeverity (string) | kernel bus | modules and subscribers | none | **migrate** (handler takes `events.Event`; filter uses `events.Severity.Rank`) |
| `platform.EventEmitter` | `shared/titanops-platform/kernel.go:69` | `Emit(ctx, export.Event)` | kernel | `exporterEmitter` in `cmd/titanops` | none | **migrate** |
| `earthworm.EventEmitter`, `ebeecontrol.EventEmitter`, `ollinai.EventEmitter` | `modules/*/emitter.go` | module-local emitter interfaces taking `export.Event` | module agents | kernel adapters | NATS (ollinai) | **edge** until **F2.3** |
| `ollinai.bufferedEvent`, `export.bufferedEvent` | `modules/ollinai/emitter.go:52`, `shared/titanops-export/buffer.go:48` | internal buffer entries | emitters | emitters | none | export buffer: **migrate**. ollinai buffer: **F2.3** |
| ollinai payloads (`DeploymentRiskPayload`, `DORAMetricsPayload`, `SupplyChainPayload`, ...) and `SerializePayload` | `modules/ollinai/payload.go`, `serialize*.go` | JSON bodies, 64 KB cap | ollinai | carried in `export.Event.Payload` | NATS, webhooks | **F2.3**. Until then they travel as one `legacy_payload` evidence item. For `ollinai.deployment_risk`, `FromLegacy` also parses the JSON payload and adds one `deployment` evidence item (`risk_score` 0 to 100, plus `service`, `commit_sha`, `deployer` when present), which the correlation scorer reads for the risk bonus. A payload that is not JSON (for example cut at 64 KB) or has a score outside 0 to 100 gets no bonus |
| `testutil.Event` | `shared/titanops-config/testutil/generators.go:130` | mirror of `export.Event` for rapid generators | tests | tests | none | **edge** (test mirror, follows `export.Event`; add an `events.Event` generator when needed) |
| `eval.CorrelationEventInput` | `eval/runner/main.go:146` | YAML scenario event (module, event_type, node, pod, namespace, severity, timestamp, payload, labels) | scenario files | eval runner builds `export.Event` | YAML scenarios | **edge**. Runner converts through `export.FromLegacy` |
| `correlation.TimedEvent` | `correlation/engine.go:41` | `export.Event` plus ReceivedAt | engine | engine | none | **migrate** (wraps `events.Event`) |
| `splunkHECEvent`, `dynatraceEvent`, `datadogEvent` | `shared/titanops-export/backends.go:310,390`, `datadog.go:39` | vendor wire shapes | backends | vendor APIs | vendor APIs | **separate** (vendor formats). Inputs change to `events.Event` |
| `ebeecontrol.AccessEvent`, `ForensicAccessEvent`, `TetragonKprobeEvent`, `EventBuffer`, `EventBufferStatus` | `modules/ebeecontrol/types.go:86,173`, `tetragon.go:16,300,307` | sensor observations and a local buffer | Tetragon, agent | agent logic | none | **separate** (module-internal inputs; they become events only at emit time) |
| `ebeecontrol.TrainingLogEvent` | `modules/ebeecontrol/trainer.go:50` | string enum | trainer | trainer | none | **separate** |
| dashboard TS | `dashboard/src/types/index.ts` | no event type, only incident, action and audit types (below) | n/a | n/a | n/a | not changed in F2.2 |
| proto | `proto/titanops/events/v1/events.proto` | messages Source, Subject, Evidence, Event; enums Severity, TrustLevel | codegen | `events` proto helpers | published module `shared/titanops-events/v0.1.0` | **unchanged** (no proto change in F2.2) |

## Incident types

| Type | File | Fields | Producers | Consumers | External callers | Decision |
|---|---|---|---|---|---|---|
| `correlation.CorrelatedIncident` | `correlation/engine.go:49` | IncidentID, ContributingEvents `[]export.Event`, ConfidenceScore 0-100, Narrative, MatchedAttributes, DetectedAt, RecommendedAction `*AutoAction`, ActionExecuted, ActionError | correlation engine | engine, `ActionExecutor`, tests | none. The engine has no caller (`_ = engine` in `cmd/titanops/main.go`) | **migrate**: new `Incident` domain type (confidence 0-100, UUID v7 id, contributing events as `events.Event`) with an edge converter to an ordinary `events.Event` |
| `gateway.CorrelatedIncident` | `gateway/types.go:85` | incident_id, modules, confidence int, narrative, matched_attributes, detected_at, action_taken, action_outcome | gateway store (in-memory) | `/api/correlations` handler | REST JSON, dashboard | **edge**: JSON shape is unchanged; built from the new `Incident` by a converter |
| `ollinai.IncidentCorrelationPayload` | `modules/ollinai/payload.go:28` | deployment_id, incident_id, service, confidence, summary | ollinai | `export.Event.Payload` | NATS, webhooks | **F2.3** |
| dashboard `CorrelatedIncident` | `dashboard/src/types/index.ts:50` | hand-copied mirror of the gateway JSON | none | dashboard components | n/a | **separate**, unchanged (mirrors the REST JSON) |
| `correlation.IncidentFilter` | `correlation/engine.go:71` | query filter | callers of the engine | engine | none | **migrate** only if its fields change (expected: no) |

## Action types

| Type | File | Fields | Producers | Consumers | External callers | Decision |
|---|---|---|---|---|---|---|
| `correlation.AutoAction`, `AutoActionConfig`, `ExecutedAction`, `ActionError`, `ActionExecutor` | `correlation/actions.go:10-78`, `engine.go:31` | Type (`isolate_pod`, `alert_operator`, `forensic_report`), Parameters | engine scoring | executor implementations | none | **separate** (action is not an event). `ActionExecutor.Execute` takes the new `Incident` |
| `gateway.AutonomousAction`, `ReasoningChain`, `AuditEntry`, `AuditFilter`, `ActionStore`, `AuditStore` | `gateway/types.go:13-45`, `stores.go:53`, `audit.go:10` | REST action and audit records | modules via gateway stores | REST handlers | REST JSON, dashboard | **separate**, unchanged |
| dashboard `AutonomousAction`, `AuditEntry`, `AuditFilter` | `dashboard/src/types/index.ts:17,29,41` | mirrors of the gateway JSON | none | dashboard | n/a | **separate**, unchanged |
| `ebeecontrol.ActionType`, `ActionResult`, `PlannedAction`, `ResponseAction`, `ForensicAction`, `AuditLog`, `AuditLogEntry`, `AuditLogConfig` | `modules/ebeecontrol/types.go`, `planner.go`, `agent.go:482`, `config.go:82` | module action model | ebeecontrol | ebeecontrol, emitted as payload | via payload | **separate**; the emitted event is built in F2.3 |
| `earthworm.ActionResult` | `modules/earthworm/remediation.go:14` | ActionType, NodeID, Confidence, Heartbeat, Timestamp, Outcome, ... | earthworm | earthworm, emitted as payload | via payload | **separate**; the emitted event is built in F2.3 |

## Boundary design

These rules guide FEAT-002 to FEAT-005. Reading the code did not give a cheaper correct design, so (a) to (d) stand with the additions marked below.

a. **Pipeline types use `events.Event`.** This covers `export.Exporter`, `Backend.Send`, buffer, multi-exporter, serializers, CloudEvents output, correlation and the kernel bus (`EventHandler`, `EventEmitter`, `EventFilter`).

b. **`export.Event` stays only as a deprecated legacy edge shape** for the in-repo modules (earthworm, ebeecontrol, ollinai) until F2.3. Converters `export.FromLegacy` and `export.ToLegacy` live in `shared/titanops-export`, because `titanops-events` is a published module and must not learn the legacy shape.

   Additions found while reading the code:
   - `EventType` is a bare name today (`deployment_risk`, `honeytoken_access_response`). The `events.Event.Type` regex requires 2 to 6 dotted segments, so `FromLegacy` builds `<module>.<event_type>` (for example `ollinai.deployment_risk`) and `ToLegacy` strips the module prefix.
   - `EventID` is not always a UUID (earthworm uses `ew-<unixnano>`). `FromLegacy` keeps a valid UUID v4 or v7 and otherwise generates a UUID v7, putting the original value in the label `legacy_event_id`.
   - Legacy severity strings equal the `events.Severity` values. Unknown severities fail the conversion with an error, not a silent default.
   - `Namespace`, `Node` and `Pod` map to `Subject`; `Module` maps to `Source.Module` (must be in the module registry).

c. **Trust.** Code in the core process that builds events sets `TrustInternal`. Wire input never does: the real ingest path runs `events.ApplyIdentity` and then `events.CheckWire`, which rejects a wire event claiming `internal`. `FromLegacy` is called only from in-core adapters, so it sets `TrustInternal`.

d. **Legacy payload.** `Payload []byte` becomes one Evidence item of kind `legacy_payload`. The summary is the payload truncated to 1024 bytes at a valid UTF-8 boundary, with control characters stripped. Attributes are `payload_bytes` (original length) and `payload_truncated` (`true` or `false`). The conversion is **lossy**: the full payload cannot be recovered, and `ToLegacy` returns only the truncated summary. Modules that need the full body keep using their own payload types until F2.3.

## Second schema still in use after F2.2

Final state of the branch (🟡 built; `go vet` and `go test -race -count=1` pass in all 16 modules, not run end to end).
**H1 ("one event schema") is not met.** What remains:

- `export.Event` as the legacy edge shape: built by earthworm, ebeecontrol and ollinai (in this repo), `eval/runner` and
  `testutil.Event`, converted by `export.FromLegacy` at `kernel.Emit`. Moving the modules is F2.3.
- The module repos tlapix, quack, earthworm (own repo) and db-sensor-operator (F2.3, after the `titanops-events` tag).
- Module payload structs inside `legacy_payload` evidence (ollinai payloads, earthworm and ebeecontrol action results).
- NATS subject `titanops.ollinai.events` bodies (ollinai wire format).
- Gateway REST JSON: `AutonomousAction`, `AuditEntry` (confidence float 0 to 1) and `CorrelatedIncident` (confidence
  integer 0 to 100, built from `events.Incident` by `gateway.FromIncident`), and their dashboard TS copies (F2.4b, F2.4c).
- Vendor shapes in the Splunk, Datadog and Dynatrace backends (rendered from `events.Event` through `ToLegacy`).
- Wiring: the gateway has no event ingest endpoint (F2.4b / F3.8) and `cmd/titanops` does not call `Engine.Ingest` or
  `CorrelationStore.AddIncident` (F3).

### Emit error handling in the in-repo modules

`kernel.Emit` returns an error for an event it drops. Traced callers: earthworm returns the error to its caller (`agent.go`), ebeecontrol logs it (`agent.go`), ollinai logs it in the poller, retries it in the webhook handler (3 attempts, then answers 202) and returns it from the verifier. No caller ignores the error silently, but a dropped event is lost after the log line. The kernel log line carries violation fields only.
