# Nightly Integration Build

Workflow: `.github/workflows/integration-nightly.yml`. Registry: `integration/registry.yaml`. Validator: `integration/validator`.

Purpose: catch cross-repository breakage within a day, using pinned commits so a result is reproducible. This follows the release-builder pattern described in [multi-repo-integration.md](multi-repo-integration.md).

## What it does

| Stage | Checks | Failure fails the run? |
|---|---|---|
| **plan** | Validates `integration/registry.yaml` (schema, full-SHA pins, toolchains, commands) and builds the module matrix. The validator has unit tests. | Yes |
| **platform** | Builds, vets and tests every Go module in `go.work` with the race detector. Lints (`--strict`) and renders the umbrella Helm chart. Starts the platform binary in mock mode and checks that its HTTP routes answer with valid JSON. | Yes |
| **modules** | Checks out each registry repository at its pinned commit, installs its toolchain, and runs its `commands`. | Only for modules with `gate: true` |
| **kind** | End-to-end install on a kind cluster. | Disabled (see below) |
| **summary** | Writes a results table to the run summary. | Yes, if a required stage failed |

The schedule runs the `pinned` channel at 03:17 UTC. A manual run can choose the `head` channel, which tests each module's branch tip and shows drift before you bump a pin.

## What it does not prove

Be careful reading a green run:

- The smoke test checks that the binary starts and its routes respond. It does **not** show that correlation is fed, that exporters send data, or that module health is real. Gateway health comes from the kernel since F3.3, but the in-repo modules run on simulated data and the exporters are placeholders today ([STATUS](STATUS.md)). The smoke test therefore asserts status codes and valid JSON only, and never "operational".
- Module commands are each repository's own build and tests. They show a module still builds and its tests pass at that commit. They do not show the module works inside a cluster.
- Nothing here exercises eBPF, Tetragon, ACME or sched_ext. Those need kernel features and real clusters.

## Gates

`gate: true` means a failing module fails the nightly. `gate: false` means the module is advisory. It is still checked out and run, and the job appears in the Actions list, but the workflow stays green.

State at creation (2026-12-08), from running the commands locally:

| Module | Commands | Gate | Evidence |
|---|---|---|---|
| earthworm | `go build`, `go test` | true | Passed locally |
| ebeecontrol | `npm ci`, `tsc --noEmit`, `vitest run` | true | 728 tests passed locally |
| ollinai | `npm ci`, `vitest run` | true | 1106 tests passed locally. `tsc --noEmit` reports type errors in test files, so it is not run |
| quack | `go build`, `go vet` | true | Passed locally. The repository has no tests, so this is a build check only |
| tlapix | `cargo test --workspace` | false | 331 tests passed, 0 failed locally (default features). Kept advisory until its first runs on a GitHub runner show the build is stable |
| lactifluus (related) | `go build`, `go test` without `internal/controller` and `test/e2e` | false | Passed locally. The controller suite needs envtest binaries |

Promote an advisory module to `gate: true` when it is green and you want regressions to page you.

## Updating a pin

1. Run the workflow manually with channel `head`. If a module is green at its branch tip, the pin can move.
2. Open a pull request that changes that module's `ref` in `integration/registry.yaml`. Use the full 40-character SHA. The validator rejects branch names and short SHAs.
3. The pull request's own checks run the validator tests, so a malformed registry cannot merge.

## Adding a module

Add an entry to `integration/registry.yaml` with `ref`, `branch`, `toolchain`, `commands`, and `gate: false`. Run `go run ./integration/validator -registry integration/registry.yaml -matrix` locally to check it. Promote it to `gate: true` after a few green nights.

Commands are plain shell lines, run in order from the repository root with `set -euo pipefail`. They come from this repository's registry, so changing them needs a reviewed pull request. Do not put secrets in them; the job has `contents: read` only and no secrets.

## Run it locally

```bash
# Validate the registry and print the matrix
cd integration/validator
go test ./...
go run . -registry ../registry.yaml
go run . -registry ../registry.yaml -matrix -channel head

# Platform smoke test (mock mode)
cd ../../cmd/titanops && go build -o /tmp/titanops .
# The gateway refuses to start without auth. For a local run, disable it (loopback only):
TITANOPS_MODE=mock TITANOPS_GATEWAY_AUTH=disabled TITANOPS_HTTP_ADDR=127.0.0.1:18080 /tmp/titanops &
curl -s http://127.0.0.1:18080/api/info
```

The nightly smoke test does not disable auth. It generates a throwaway viewer token, checks that a
request without a token and one with a wrong token both get `401`, then calls each route with the
token. See [gateway-auth](gateway-auth.md).

## Enabling the kind stage

> The end-to-end test of the agent channel on kind now has its own workflow, `E2E kind (agent channel)` (`.github/workflows/e2e-kind.yml`, [e2e-kind](e2e-kind.md)). It builds the core and a verifier image, installs cert-manager and the chart, and runs scenarios. It passed on GitHub Actions on 2026-12-30 ([run 52680738155](https://github.com/mercadoalex/titanops/actions/runs/52680738155), [run 52685492699](https://github.com/mercadoalex/titanops/actions/runs/52685492699)), for the agent channel only. The `kind` job below stays disabled: it is the placeholder for the whole-platform install, and the new workflow does not replace it.

The `kind` job exists but is skipped. If the repository variable `TITANOPS_KIND_ENABLED` is set to `true` before the prerequisites exist, the job fails with an explanatory error, so it cannot silently pass.

Prerequisites, in order:

1. **Container images.** There is no Dockerfile in this repository. The umbrella chart references `titanops/gateway`, `titanops/correlation-engine` and `titanops/dashboard`, which are not published. Either add Dockerfiles and a build step that loads images into kind, or change the chart to run the single `cmd/titanops` binary, which already serves the gateway.
2. **A chart that installs in mock mode.** Set `TITANOPS_MODE=mock` through values so nothing acts on the cluster.
3. **Module charts.** `helm/charts/quack` and `helm/charts/tlapix` are placeholders (a `Chart.yaml` and values only).
4. **A real assertion.** Choose the end-to-end check. The first recommended slice is a honeytoken access producing an incident and a pending approval (see the [portfolio review](portfolio-review-2026-12.md), Phase 1). That needs correlation to be fed and an action broker, which are Planned.
5. **Then** implement the steps (`helm/kind-action`, image load, `helm install`, rollout wait, assertions) and set the variable.

## Security notes

- Actions are pinned to full commit SHAs, with the version in a comment.
- The workflow requests `contents: read` per job and has no secrets.
- Registry values reach shell steps through `env:` and are never interpolated into the script text.
- Only public repositories are checked out. A private module would need a read-only token stored as a secret, which this workflow deliberately does not have.
- `persist-credentials: false` on every checkout.
