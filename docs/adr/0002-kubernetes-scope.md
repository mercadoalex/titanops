# ADR 0002: TitanOps is Kubernetes-only

- Status: **Accepted** by the project owner on 2026-12-08 ("Kubernetes is the specialty"). The open decisions at the end (OpenShift, distributions and versions, arm64, when to revisit) are still open
- Date: 2026-12-08
- Deciders: project owner
- Scope: titanops and its modules (earthworm, tlapix, ebeecontrol, quack, OllinAI). Lactifluus is a sibling Kubernetes operator.

## Context

The README presents TitanOps as "Autonomous AiOps Modules for Kubernetes". The code mostly matches:
the modules read Kubernetes objects (leases, pods, nodes, NetworkPolicies, Secrets) and act through the
Kubernetes API. Two modules are technically wider:

- **OllinAI** receives CI/CD and incident webhooks. Nothing in it needs Kubernetes.
- **eBPF techniques** (TLS observation in Tlapix, probes in Earthworm, sched_ext in Quack) can run on any
  Linux host, not only on Kubernetes nodes.

Without a written decision, each of these becomes a reason to say yes to a customer on a different
runtime, and every yes multiplies the test matrix. The product has not yet been proven end to end on any
cluster, so widening now would spread the proof thin.

## Decision

TitanOps is built, tested and supported for **Kubernetes only**. That is the specialty.

### In scope

- Conformant Kubernetes clusters, managed (EKS, GKE, AKS) and self-managed (kubeadm, k3s, RKE2 and
  similar). OpenShift: **decision pending** (see open decisions).
- **Linux nodes only.** eBPF modules do not support Windows nodes.
- Kubernetes versions: the minor versions the upstream project currently maintains. The exact numbers
  go in the support matrix when it is written, and move with upstream.
- OllinAI as **change intelligence for Kubernetes workloads**. It may keep accepting generic CI/CD
  webhooks, but features, tests and documentation target Kubernetes deployments.

### Out of scope (non-goals)

- Plain VMs and bare-metal hosts outside Kubernetes.
- Other orchestrators (ECS, Nomad, Swarm) and serverless platforms.
- Windows nodes.
- Running the eBPF modules as a general host agent. They may work there. We do not test or support it.

### What this does not restrict

- **Integrations stay neutral** ([ADR 0001](0001-vendor-neutral-integration.md)). A Kubernetes-only product
  can still send data to any observability backend and read from any of them.
- Customers with mixed estates can use TitanOps for their clusters and keep their existing tools for the rest.

## Support matrix (to complete)

The matrix is a document we publish and test against. Initial dimensions, with the values still to fill in:

| Dimension | Values to define |
|---|---|
| Kubernetes version | Supported upstream minors |
| Distribution | EKS, GKE, AKS, k3s, RKE2, kubeadm; OpenShift pending |
| Node OS and kernel | Per module. Known: Quack needs Linux 6.12+. The other modules' minimums have not been established and must be measured |
| CNI | Which ones enforce NetworkPolicy. Pod isolation has no effect on a CNI that does not enforce it |
| Architecture | amd64 first; arm64 to decide |
| Container runtime | containerd first |

A feature that depends on a dimension must say so, and must **refuse to report success** when the cluster
does not meet it (for example, report isolation as "not enforced" if the CNI ignores NetworkPolicy).
Whether eBeeControl can detect this today has not been checked.

## How we test (summary)

"Works on kind" is a start, not evidence about production. Tiers, from cheap to realistic:

| Tier | Environment | Runs | Answers |
|---|---|---|---|
| T0 | Unit, property and mutation tests | every PR | Is the logic right? (exists) |
| T1 | kind in CI, with a CNI that enforces NetworkPolicy | every PR | Does the flow work end to end on a real API server? Shares the runner's kernel |
| T2 | VMs with a kernel and OS matrix running k3s or kubeadm | nightly | Do the eBPF modules work across kernels and distributions? |
| T3 | Ephemeral managed clusters (EKS, GKE, AKS) with a realistic app, load and fault injection | weekly and before release, with a cost cap | Does it hold in a cloud environment close to a customer's? |
| T4 | Design-partner clusters, **observe-only** | continuous | What do real workloads do to it, and it to them? |

A capability is labeled 🟢 Measured only with evidence from T3 or T4. T1 evidence supports 🟡 Built with
a documented end-to-end run.

## Consequences

Good:
- One support matrix and one test matrix. Deeper integration with Kubernetes APIs.
- A clear answer for customers, investors and contributors.

Costs and risks:
- A smaller addressable market than a general-purpose tool. Mixed estates (VMs and Kubernetes) are
  served only for their Kubernetes part.
- Some work that would be cheap on other runtimes is declined on purpose.
- Revisiting the scope later is possible, but it needs a new ADR and a new matrix.

## Open decisions

1. **OpenShift:** in scope or not? It changes security context requirements and the CNI.
2. **Distribution list and version policy:** which exact distributions and how many minors back.
3. **arm64:** in the first matrix or later.
4. **When to revisit** the non-goals, if ever (a trigger such as a paying design partner on another runtime).
