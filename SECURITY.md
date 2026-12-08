# Security Policy

## Reporting a vulnerability

Please do not open a public issue for a security problem.

Use GitHub's private vulnerability reporting on the affected repository:
**Security tab, then "Report a vulnerability"**. If that option is not available on a repository, open an issue titled "Security contact request" without any details, and the maintainer will arrange a private channel.

Include what you found, how to reproduce it, the affected version or commit, and the impact you expect.

## What to expect

- Acknowledgement of your report as soon as the maintainer can respond. This is a small project, so there is no guaranteed response time yet.
- A fix or mitigation plan, and credit in the release notes if you want it.

## Scope and maturity

These projects are in early development and are not production ready. Several components can change a Kubernetes cluster (cordon nodes, delete pods, create NetworkPolicies, read or write Secrets). Run them on test clusters, use observe-only or dry-run settings where available, and review the RBAC a chart installs before applying it. Each repository's `docs/STATUS.md` or README says what is implemented today.

Findings about known gaps that are already listed as Planned are still welcome, but they may already be tracked.
