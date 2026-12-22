# Third-party code policy

TitanOps is licensed under the Apache License 2.0. Code that we did not write must have a known source, a
compatible license and a record. This page says what that means in practice. It is not legal advice. A lawyer should
review it before the first public release.

## The rule

Before third-party code enters a repository, answer three questions in the pull request:

1. **Where does it come from?** Repository, commit or version, author.
2. **Under what license?** An SPDX identifier, taken from the source's own license file or header.
3. **How do we use it?** Depend on it, copy it, or talk to it as a separate program. The answer decides what is allowed.

## Licenses

| Class | Licenses | Rule |
|---|---|---|
| **Allowed** | Apache-2.0, MIT, BSD-2-Clause, BSD-3-Clause, ISC, Unlicense, CC0-1.0, BlueOak-1.0.0 | Use freely. Keep the original copyright and license notice |
| **Allowed with care** | MPL-2.0 (copyleft per file), LGPL (only through dynamic linking, which Go and Rust rarely do) | Ask first. Changes to MPL files must be published under MPL |
| **Kernel-side eBPF only** | GPL-2.0, "GPL-2.0 OR BSD-3-Clause", "Dual BSD/GPL", "Dual MIT/GPL" | The Linux kernel only lets a program use GPL-only helpers if it declares a GPL-compatible license. See the eBPF section |
| **Do not link or copy** | AGPL-3.0, GPL-3.0, SSPL, BSL/BUSL, Commons Clause, any "non-commercial" license | May be run as a **separate program** (below). Never copied, vendored or imported into our code |
| **Unusable** | No license | "No license" means all rights reserved. Do not use it, even if it is public |

## How we use it matters more than the license name

| Use | Meaning | Example | Allowed for copyleft (AGPL, GPL)? |
|---|---|---|---|
| **Depend** | A package manager brings it in, and it is compiled or linked into our binary | A Go module, a Rust crate, an npm package | **No.** It would make our binary a combined work under that license |
| **Copy** | Source files or snippets are placed in our repository | Pasting a function, vendoring a directory | **No** for copyleft. For permissive licenses, keep the header and add a line to `NOTICE` |
| **Talk to** | A separate program in the cluster that we reach through its API, a CRD, HTTP or a queue | Creating a Koney `DeceptionPolicy`, calling Tetragon over gRPC | **Yes**, as long as we do not copy or import its code |

For the third case, write our own minimal types or use a dynamic Kubernetes client. Do not import the other project's Go
packages, and do not copy its CRD schemas or Helm chart into our packages. Tell users to install it from its own
repository.

## Known cases

| Component | License | How we use it | Note |
|---|---|---|---|
| Koney (Dynatrace) | AGPL-3.0 | Talk to, through CRDs | Not imported, not vendored, not redistributed |
| Tetragon (Cilium) | Apache-2.0 (userspace) | Talk to, through its gRPC API | Its eBPF code is GPL; we do not copy it |
| Debezium | Apache-2.0 | Run by the Lactifluus operator | |
| cilium/ebpf | MIT | Depend | |
| Quack | MIT (team "patos"), GPL-2.0 (BPF scheduler), our new code under Apache-2.0 | Separate repository, not relicensed | Provenance is recorded in its `NOTICE`. See below |

## eBPF code

- Every kernel-side eBPF program carries an SPDX header and declares a license string the kernel accepts: `GPL`,
  `Dual BSD/GPL` or `Dual MIT/GPL`. **Apache-2.0 is not accepted by the kernel for programs that use GPL-only
  helpers.** Userspace loaders, agents and the rest of the repository stay Apache-2.0. Tetragon is built the same way.
- Earthworm already does this (SPDX headers and `Dual BSD/GPL` or `GPL`).
- Tlapix's eBPF crate (`crates/tlapix-ebpf`) declares no license section that I could find. This needs checking against a
  real kernel, and fixing if programs that need GPL-only helpers fail to load.
- A CI check will fail any eBPF source file without an SPDX header and a license string.

## Records

- **`NOTICE`** lists the copyright holder and every third-party component we copy or modify, with its license.
- **File headers.** A copied file keeps its original header. A modified copy adds ours.
- **SBOM.** CI generates a CycloneDX software bill of materials and attaches it to each release (titanops: `supply-chain.yml`, see [supply-chain-security](supply-chain-security.md)).
- **License scan.** CI fails on a dependency in the "do not link or copy" or "unusable" classes. Tools: `go-licenses` for
  Go, `cargo deny` for Rust, and a lockfile check for npm. The accepted list is `.github/license-allowlist.txt`.
- **Contributions** should carry a Developer Certificate of Origin sign-off (`Signed-off-by`), so every contributor states
  they have the right to submit the code. CI enforces it on pull requests (`scripts/check-dco.sh`). The text for `CONTRIBUTING.md` is still to be written.

## Code from AI assistants and the web

- Treat code from an AI assistant as unreviewed third-party code. Read it, and do not accept long verbatim passages that
  look copied.
- Code from forums and blogs has the license of the site, often CC BY-SA. Do not paste it. Write our own.

## When the source of existing code is unclear

Do not guess. Find the original repository and commit, record the license, and write what is known and what is not in the
repository's `NOTICE`. If the original author cannot be identified, do not relicense that code.
