# End-to-end test of the agent channel on kind

Status: 🟢 **Measured, for what the runs below showed.** Two runs on GitHub Actions passed (2026-12-30):

| Run | Trigger | Result |
|---|---|---|
| [run 52680738155](https://github.com/mercadoalex/titanops/actions/runs/52680738155) | `push`, default inputs | Success, about 6 minutes. S1 to S7 PASS. S8 SKIP (not requested) |
| [run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699) | `workflow_dispatch`, `network_policy=true` | Success. S1 to S8 PASS |

Versions in both runs (`tests/e2e/kind/versions.env`): kind v0.33.0, kubectl v1.35.12, helm v3.17.3, cert-manager v1.22.0, node image `kindest/node:v1.35.8`. One node, one core replica, kind's default CNI (kindnet).

What the runs showed, and nothing more: the core starts from the chart with the agent channel on and cert-manager v1.22.0 issuing the certificates, and becomes Ready; the module name comes from the certificate, not from the event body; two modules on one subject give one incident; a client with no certificate, a certificate of another CA and an unknown ServiceAccount are refused for the right reason; one module alone gives no incident and no action; the client certificate and the server certificate were rotated and accepted afterwards; with S8, kindnet enforced the NetworkPolicy. Everything else stays 🟡 or ⚪, see [What it does not prove](#what-it-proves-and-what-it-does-not). The workflow ran green on the first try after the chart fix below. A green first run is a reason to check that the test is not vacuous, see [Evidence that the run is not vacuous](#evidence-that-the-run-is-not-vacuous).

This is the first half of plan row F3.10 ([plan-security-wiring-apis.md](plan-security-wiring-apis.md)): a test event goes through the agent channel to an incident and out through the incident API. Approvals, the test executor, signed events and audit verification (F4, F3.7) are not part of it.

## What it proves and what it does not

It proved, in the two runs above:

- The core, built from `cmd/titanops`, starts in kind from the Helm chart with `ingest.grpc` and cert-manager enabled, and reports Ready.
- cert-manager issues the server certificate and the client certificates that the chart describes, and the core accepts them.
- The module name of an event comes from the client certificate, not from the event body.
- Two modules on the same subject produce one incident that `GET /v1/incidents` returns.
- A client without a certificate, a certificate of another CA and an unknown ServiceAccount are refused. One module alone gives no incident and no action.
- Client and server certificates can be rotated.
- With the optional scenario S8 (only in the second run), a NetworkPolicy limits the ingest port. The control step showed first that kindnet enforces it.

It does **not** prove:

- Any code of quack or earthworm. The clients are a verifier in this repository that uses the reference client `shared/titanops-agentchannel/client`. The real clients exist now (see below) and are not deployed in this workflow.
- Behavior on more than one node, with another CNI than kind's default (kindnet), with more than one core replica, or under load.
- The stolen-certificate residual risk, approvals, undo, the second signal or the audit chain (F4, F3.7).
- Trust level on the cluster. `GET /v1/incidents` returns `id`, `modules`, `confidence`, `narrative`, `matched_attributes`, `detected_at`, `action_taken` and `action_outcome`. It does not return the subject, the events or the trust level. Only the in-process unit tests assert `trust_level`.
- Anything on other Kubernetes or cert-manager versions than the pinned ones, or the chart on a real cloud cluster.
- PostgreSQL as the store (the run uses the defaults of `values-e2e.yaml`).
- Load behavior. Each scenario sends a handful of events.

## Decision: a verifier image, not the real modules

Option (B) is implemented. Option (A) is deferred.

**(B) In-repo verifier.** `tests/e2e` is a Go module with one binary, `verifier`, built into an image by `tests/e2e/Dockerfile`. It runs as Kubernetes Jobs, one certificate per module identity:

| Identity | How the certificate is issued |
|---|---|
| `titanops/earthworm-agent`, module `earthworm` | The chart's `ingest.grpc.certManager.clientCertificates` entry, in namespace `titanops` |
| `quack-system/quack-sa`, module `quack` | A Certificate applied by the test in namespace `quack-system`, through a ClusterIssuer built on a copy of the chart's CA key pair |
| `titanops/intruder` | Same ClusterIssuer, a ServiceAccount that is not in the allow list (S5) |
| `titanops/earthworm-agent` signed by another CA | A second self-signed CA, ClusterIssuer `e2e-other-ca` (S4) |

The chart's Issuer is namespaced, so a client in another namespace cannot use it. The test copies the CA key pair Secret into the `cert-manager` namespace as `e2e-titanops-ca` for the ClusterIssuer. **This copy is a test-only shortcut.** It is exactly the risk described in [agent-channel.md, Who can mint an identity](agent-channel.md#who-can-mint-an-identity): whoever can issue from the CA can speak as any module. Do not copy it into a real installation.

**(A) Real quack and earthworm, deferred.** Reasons, checked against the sibling repositories:

- earthworm `main` had no gRPC client when this workflow was written. It has one now (earthworm PR #24, merged). Deploying the real earthworm server image as a client in this workflow is the natural next step. **Not done.**
- quack `main` (PR #20, merged) has `neutral/grpc.go` and `docs/examples/quack-client-certificate.yaml`, but its runtime needs a privileged BPF loader DaemonSet, and its service emits decision events only on metrics queries (that needs Splunk).

There is no `real_modules` workflow input. Add option (A) as an extra job, starting with earthworm, and keep (B) as the fast default. Quack still needs a way to run without BPF.

## How to trigger it

The workflow is `.github/workflows/e2e-kind.yml`, named **E2E kind (agent channel)**, one job `e2e`.

| Trigger | Detail |
|---|---|
| Manual (`workflow_dispatch`) | Input `network_policy` (boolean, default false): also run S8. Input `allow_skip_network_policy` (boolean, default false): with `network_policy`, a SKIP of S8 does not fail the run. Input `keep_cluster` (boolean, default false): do not delete the kind cluster at the end. Useful on self-hosted runners only, a hosted runner is discarded anyway |
| Push | Branch `feat/e2e-kind-agent-channel`, only when files change under `.github/workflows/e2e-kind.yml`, `tests/e2e/**`, `helm/titanops/**`, `shared/titanops-agentchannel/**`, `cmd/titanops/**`, `scripts/e2e-kind.sh` or `scripts/install-verified.sh` |
| Schedule | Every day at 04:07 UTC |

There is no `pull_request` trigger on purpose. Add one after about a week of green nightly runs.

On a hosted runner the sequence is: Go unit tests of the verifier, install kind, kubectl and helm (pinned, checksum verified), create the cluster, build the two images and load them, install cert-manager, install the chart, run the scenarios, collect diagnostics, upload them, delete the cluster.

### Run it locally

```bash
scripts/e2e-kind.sh                    # delete the cluster at the end
scripts/e2e-kind.sh --keep             # keep it for inspection
scripts/e2e-kind.sh --network-policy   # also S8
```

`--network-policy` exits 1 when the cluster does not enforce NetworkPolicy (the control pod can connect, so S8 would be a SKIP). The only way around it is `E2E_ALLOW_SKIP_NETWORK_POLICY=true`, which turns the failure into a warning and leaves S8 as SKIP in the table:

```bash
E2E_ALLOW_SKIP_NETWORK_POLICY=true scripts/e2e-kind.sh --network-policy
```

In CI this variable is set from the input `allow_skip_network_policy`. Use it only on a CNI known not to enforce NetworkPolicy. A SKIP claims nothing about enforcement.

It needs `docker`, `kind`, `kubectl`, `helm`, `jq`, `openssl`, `envsubst` and `curl`. It uses the same `tests/e2e/kind/versions.env` and the same scenario script as CI. The cluster is named `titanops-e2e` (override with `E2E_CLUSTER`). Output goes to `./e2e-out` (override with `E2E_OUT`). Local tool versions other than the pinned ones may work and are not tested.

## Cost and time

Measured once: run 52680738155 took about 6 minutes on a hosted runner (one sample, not an average). The job timeout is 40 minutes. One run a day is about 180 runner minutes a month, which is free for public repositories and a small charge for private ones. The per-step split and the S7 wait were not recorded here, read them from the run log.

## How to read a failure

1. **The log of the step "Run the scenarios".** Each scenario prints `PASS`, `FAIL` or `SKIP` with a reason. The verifier prints one result line per Job: `E2E-PASS name: detail` or `E2E-FAIL name: reason`. Search for `E2E-FAIL` first. The runner continues after a failure and ends with a table, also written to the Actions step summary. The job fails if any scenario failed. A `SKIP` does not fail the job.
2. **The core log classes.** The core logs a class for each failed handshake (`class=no_client_certificate`, `class=unknown_authority`) and `identity rejected` for a wrong identity. S3, S4 and S5 check that these lines exist, so a refusal for the wrong reason fails the scenario. If the text of the core log changes, those checks fail: update the patterns in `tests/e2e/kind/run-scenarios.sh`.
3. **The artifact `e2e-kind-diagnostics`** (kept 14 days, uploaded even after a failure). Written by `tests/e2e/kind/collect-diagnostics.sh`. It never contains Secret data. Contents:
   - `nodes.txt`, `all.txt`, `events.txt`, `networkpolicy.txt`
   - `certmanager.txt` and `describe-certificates.txt` (Certificates, CertificateRequests, Issuers, ClusterIssuers)
   - `secrets-names-types.txt` (namespace, name and type only)
   - `describe-pods.txt`
   - `core.log` (the core, last 5000 lines) and `logs/<namespace>.<pod>.log`, plus `.previous.log` for restarted containers
   - `helm-values.yaml` and `helm-manifest.yaml` (the manifest is dropped if it contains a Secret)
   - `e2e-out/` (rendered Jobs, Job logs, `results.tsv`, `summary.md`)
   - `kind-logs/` (from `kind export logs`)

## Scenarios

Subjects are separate per scenario. The incident API cannot filter by subject, so scenarios are isolated with `--detected-after` timestamps. Correlation uses a 120 s window, a 2 s interval and a confidence threshold of 80 (`tests/e2e/kind/values-e2e.yaml`).

| ID | What it does | Passes when |
|---|---|---|
| S1 | Waits for the core rollout, then asks `/readyz` | The rollout finishes within 180 s and `/readyz` answers within 90 s |
| S2 | earthworm and quack each send one event for subject A. Both claim `tlapix` in the event body, a module that is neither identity | `GET /v1/incidents` returns, within 90 s, an incident detected after the start with the module set exactly `earthworm,quack`, and no incident contains `tlapix` (`--claimed-module tlapix`). A core that trusted the body claim would see one module, form no incident or one with `tlapix`, and S2 would fail |
| S3 | A client with no certificate connects | Refused at the handshake, and the core log has `class=no_client_certificate` |
| S4 | A client with a certificate for the earthworm identity signed by another CA | Refused at the handshake, and the core log has `class=unknown_authority` |
| S5 | A valid certificate of the right CA for `titanops/intruder` | `PERMISSION_DENIED`, and the core log has `identity rejected` |
| S6 | The three refused clients (no certificate, other CA, unknown ServiceAccount) each send an event for subject B that claims `earthworm`, then quack, accepted, sends an event for the same subject B, then the test watches for 20 s | Each probe is refused as in S3 to S5. No incident and no action (`/v1/actions`) appeared since the start of S3. A refused event kept by the core would sit in the 120 s window with quack's event for subject B and form an incident `earthworm,quack`. S3 to S5 use the same subject and claim. A listing error counts as a failure, not as silence |
| S7 | Delete the quack client Secret, wait for cert-manager to reissue (up to 180 s), send an event. Then delete the server Secret `titanops-ingest-tls` and poll the serial that a handshake presents (up to 240 s), then send an event again | The client serial changes and the new certificate is accepted. The server serial changes (the core reloads within `reloadInterval`, 15 s, after the kubelet projects the Secret) and a client is still accepted |
| S8 | Only with `network_policy` or `--network-policy`. Upgrade the release with `values-networkpolicy.yaml`. Control first: a pod without the allowed label tries to reach the ingest port | **PASS** only if the unlabelled pod is blocked, a labelled pod connects and an earthworm event from a labelled pod is accepted. **SKIP** if the unlabelled pod can connect, because then the cluster does not enforce NetworkPolicy and nothing is claimed. Without the input, S8 is also reported as SKIP. With the input and a SKIP because the cluster does not enforce NetworkPolicy, the run fails (`::error::`), unless `allow_skip_network_policy` is true (then `::warning::` and the SKIP stays in the table) |

## Evidence that the run is not vacuous

The first run passed without a fix to the test itself, so these checks were built in and are visible in the logs:

- **S2 fails if the core trusted the body claim.** Both events claim module `tlapix`. The incident had `modules=earthworm,quack`, confidence 80 (id `01a2c542-fcfa-7063-9ba8-51cddadf35c4`), and the assertion also fails if any incident contains `tlapix`.
- **Refusals are checked for their reason.** S3 saw `class=no_client_certificate` in the core log, S4 saw `unknown certificate authority` on the client and `class=unknown_authority` in the core log, S5 got `PERMISSION_DENIED` and the core logged `identity rejected`. A refusal for another reason would fail.
- **S6 would fail on a leak.** Refused probes sent events for the same subject as quack's accepted event. No incident and no action appeared during 20 s (10 polls), so none of the three refused events was kept.
- **S7 compares serials.** The client serial changed from 3e079cf9... to 643afa39... and the new certificate was accepted. The server certificate rotation was accepted too.
- **S8 has a control.** In the second run the unlabelled pod got `dial tcp ...:9443: i/o timeout`, the labelled pod connected and its event was accepted. The assertion runs only after the control shows enforcement.

Limits of this evidence: the verifier is our own code on the reference client, and the incident API hides the subject and the trust level.

## Chart change: `gateway.podSecurityContext`

The core image runs as uid 65532 and the chart mounts the token and TLS Secrets with `defaultMode: 0440`. The kubelet creates those files as root:root, so without `fsGroup` the process is in the "other" class and cannot read them, and the core would fail at start. The chart had no pod `securityContext`. The new value `gateway.podSecurityContext` (default `{}`, rendered with `with`, so the default render is byte-identical) fills it. `values-e2e.yaml` sets `runAsNonRoot`, `runAsUser`, `runAsGroup` and `fsGroup` to 65532 (`values-networkpolicy.yaml` is applied on top of it and inherits this). A chart test proves the default render has no `securityContext` and that setting the value renders it. The verifier Jobs do not need it: their Secret volumes use the default mode 0644 and the pod runs as 65532.

## Pins and supply chain

Versions are in `tests/e2e/kind/versions.env`, each with the source of its checksum: kind v0.33.0, kubectl v1.35.12, helm v3.17.3, cert-manager v1.22.0, node image `kindest/node:v1.35.8` pinned by digest, `actions/upload-artifact` v4.6.2 by commit SHA. Only `linux/amd64`. See [supply-chain-security.md](supply-chain-security.md).

## Known risks and unproven items

Resolved by the two runs: both Docker builds, the core log patterns of S3 to S5, the Secret projection and reload in S7 (within the 240 s budget, the exact delay was not recorded in this page), the pinned tool combination, and the chart against cert-manager v1.22.0. One fix was needed before the core became Ready: `gateway.podSecurityContext` (see above).

Still unproven:

- Other cert-manager versions, other Kubernetes versions, other CNIs than kindnet, the chart on a real cloud cluster.
- Real quack and earthworm code against the core.
- Multi-replica, PostgreSQL and load behavior.
- Trust level on the cluster (the API does not expose it).
- Approvals and F4.

Known weaknesses:

- The CA key pair copy in the `cert-manager` namespace is a test shortcut (see above).
- The S8 self-check depends on the CNI. kindnet enforced NetworkPolicy in run 52685492699, which is one observation. If the control shows no enforcement, S8 reports SKIP, and the run fails when S8 was requested, unless `allow_skip_network_policy` (CI) or `E2E_ALLOW_SKIP_NETWORK_POLICY=true` (local) is set.
- One node, one core replica, 2 s correlation interval. This is faster than a real installation.
- The incident API hides the subject and the trust level, so a wrong subject match or trust level would not fail the run. The module set is the strongest check available there.
