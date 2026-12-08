# Feature Status

Last reviewed: YYYY-MM-DD, by reading the code / running the tests.

## Legend

| Label | Meaning | Evidence required |
|---|---|---|
| 🟢 **Measured** | It ran, and there is a result you can reproduce | A documented method and numbers |
| 🟡 **Built** | Code and unit tests exist; not yet shown to work end to end on a real cluster | Source in the repo |
| ⚪ **Planned** | On the roadmap, not implemented (or a stub) | A roadmap entry or issue |

1. A feature moves Planned to Built when working code is merged, and Built to Measured when a reproducible end-to-end run is documented.
2. A stub that reports success counts as Planned.
3. Update this page in the same pull request that changes the status.

## Capabilities

| Capability | Status | Notes |
|---|---|---|
| Example capability | ⚪ Planned | |

## Cluster-safety note (delete if the project never changes cluster state)

Until the guardrails are Built (protected namespaces, rate limits, approval or dry-run mode, authentication, least-privilege RBAC), use test clusters and observe-only settings.
