# Contributing

Thank you for helping. A few rules keep the portfolio honest and safe.

## Before you open a pull request

1. Open or find an issue first for anything larger than a typo or a small fix.
2. Work on a branch, never directly on `main`.
3. Run the repository's tests locally (`go test -race ./...`, `cargo test`, or `npm test`, as the repository documents).
4. Keep the change focused. Do not mix refactors with features.

## Status labels

Every capability in a README or `docs/STATUS.md` is one of:

| Label | Meaning |
|---|---|
| 🟢 Measured | It ran and there is a reproducible result |
| 🟡 Built | Code and tests exist; not yet proven end to end on a real cluster |
| ⚪ Planned | Roadmap only, or a stub |

If your change moves a capability between labels, update the status page in the same pull request. A stub that reports success counts as Planned.

## Changes that act on a cluster

If your change can modify cluster state (delete, cordon, evict, create policies, write Secrets), the pull request must say:

- what protects protected namespaces and control-plane nodes
- the default mode (it should be observe-only or dry-run)
- the rate limit or cooldown
- what the audit trail records, including failures
- how to undo it

A failed or skipped action must never be recorded as a success.

## Security

- No secrets in code, logs, or fixtures.
- Pin GitHub Actions to a full commit SHA, with the version in a comment.
- Request least-privilege RBAC: namespaced Roles over ClusterRoles, no wildcard verbs, no cluster-wide Secret access unless justified in the pull request.
- Validate input at trust boundaries, and bound request body sizes.

Report vulnerabilities as described in [SECURITY.md](SECURITY.md).
