# mercadoalex/.github

Shared community-health files and reusable workflows for the TitanOps portfolio
(`titanops`, `earthworm`, `tlapix`, `ebeecontrol`, `quack`, `OllinAI-`) and related projects
(`db-sensor-operator`).

## What GitHub applies automatically

For repositories that do not define their own, GitHub uses these defaults from this repository:

| File | Purpose |
|---|---|
| `SECURITY.md` | How to report a vulnerability |
| `CONTRIBUTING.md` | Contribution rules, status labels, cluster-safety checklist |
| `PULL_REQUEST_TEMPLATE.md` | PR checklist: status impact, cluster safety, security |
| `.github/ISSUE_TEMPLATE/*` | Bug and feature templates |

## Reusable workflows

Call them from a repository's `.github/workflows/ci.yml`. Copy a starting point from `templates/callers/`.

| Workflow | Does |
|---|---|
| `go-ci.yml` | build, vet, test with the race detector, `govulncheck`; supports `go.work` workspaces |
| `rust-ci.yml` | `fmt`, `clippy -D warnings`, test, `cargo audit` |
| `node-ci.yml` | typecheck, lint, test, blocking `npm audit` |
| `secret-scan.yml` | gitleaks over the full history |
| `helm-lint.yml` | `helm dependency update`, `helm lint --strict`, `helm template` |

Conventions:

- Every action is pinned to a full commit SHA, with the version in a comment. Dependabot (see `templates/dependabot.yml`) proposes updates.
- Workflows request `contents: read` only. Callers must grant it explicitly.
- Audit steps are blocking. If you must relax one, raise the `audit-level` input and write down why.
- Inputs reach shell steps through `env:` and are never interpolated into the script, to avoid injection.

## Templates

| File | Purpose |
|---|---|
| `templates/STATUS.template.md` | Measured / Built / Planned status page for a repository |
| `templates/dependabot.yml` | Dependabot configuration |
| `templates/callers/*.yml` | Example CI callers per stack |

## Setup notes

- This repository must be named `.github` and be **public** for other repositories to use its default files and reusable workflows (private reuse needs the Actions access setting).
- Callers use `@main` in the examples. Once this repo stabilizes, pin callers to a commit SHA or a tag.
- Enable **private vulnerability reporting** in each repository's settings so `SECURITY.md` works.
- `gitleaks-action` is free for personal accounts. Organization accounts need a license key.

## Known follow-ups

- `cargo-audit` and `govulncheck` are installed at run time (`govulncheck` is version pinned, `cargo-audit` is `--locked` only). Pin or cache them.
- Image scanning and signing are not included yet.
