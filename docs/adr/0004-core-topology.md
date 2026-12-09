# ADR 0004: Core topology. Modular monolith, node agents and actuators by privilege

- Status: **Accepted** by the project owner on 2026-12-08: option C, built in stages, with gRPC and mutual TLS for the agent-to-core channel, and agent identity from cert-manager with SPIFFE-shaped identities (decided the same day)
- Date: 2026-12-08
- Related: [architecture review](../architecture-review-2026-12.md) (sections 5 and 6), [ADR 0003](0003-saas-on-aws-and-tech-alignment.md), [chart RBAC](../chart-rbac.md)

## Context

The umbrella Helm chart describes **microservices**: a gateway, a correlation engine (gRPC on :50051), a NATS
event bus and a dashboard, each its own Deployment. The Go code is **one binary** (`cmd/titanops`) that runs the
kernel, in-process modules, the gateway and an unconnected correlation engine. There is no gRPC server, no NATS
client and no separate correlation binary. So the chart and the code disagree, and one of them has to move.

Separately, the platform needs to act on clusters (cordon, isolate a pod, restart a pod). Today the shared chart
identity held every verb that action needs. Whatever topology we choose must not repeat that.

This ADR gives the options and a recommendation, so the owner can decide.

## What is being decided

1. How many deployable processes the platform has.
2. Where privilege lives (kernel access and Kubernetes write access).
3. How components talk to each other.

## Options

### A. Microservices as the chart describes

Gateway, correlation engine, event bus (NATS), dashboard and each module as separate Deployments, talking by gRPC
and NATS.

| | |
|---|---|
| For | Independent scaling and release per component. Clear failure domains. Familiar pattern |
| Against | Five or more deployables before the first end-to-end flow works. Needs service authentication (mTLS or tokens) between all of them, a versioned internal API for each hop, and a NATS cluster to operate. **None of it exists in code today.** Every network hop adds a failure mode and a latency step. A small team carries all of it |
| Security | More surface, but the processes can hold different privileges |
| Fit | A larger team with proven scale needs. We have neither yet |

### B. One monolith with everything

One binary and one identity, including node-level and cluster-write code.

| | |
|---|---|
| For | Simplest to build and run. Fastest path to a working flow |
| Against | **One compromise reaches everything:** kernel access and Kubernetes write access in one process. Cannot give different components different permissions. This is the shared-ClusterRole problem again, in code |
| Security | Worst blast radius |
| Fit | A prototype only |

### C. Modular monolith core, node agents, and actuators split by privilege (recommended)

- **Node agents** (per node, DaemonSet): privileged enough for eBPF, **no** Kubernetes write permissions. They already
  exist in practice (Tetragon, Quack, Earthworm and Tlapix agents). They send events to the core.
- **Core** (one Deployment, a modular monolith): event ingestion, correlation, policy and guardrails, approval queue,
  API and dashboard, storage in PostgreSQL. **No node privilege and no write verbs on customer workloads.** Modules that
  only read and decide run in-process.
- **Actuators** (one Deployment per class of action, created when that action is first enabled): each has its own
  ServiceAccount with only the verbs and namespaces its action needs. It receives a signed action request from the core
  and **checks the guard again before acting**.

| | |
|---|---|
| For | Separates the privilege to observe from the privilege to act. A compromised core cannot patch nodes or delete pods. Few processes: one core, the agents we already have, and actuators only as actions are enabled. The first working flow needs no internal network hop except agent to core |
| Against | Needs one authenticated, versioned channel for agent to core and one for core to actuator. Actuators add a process each, though only when needed. Modest extra design work up front |
| Security | Best blast-radius containment of the three |
| Fit | Our size and our need to act on clusters safely |

## Side by side

| Criterion | A. Microservices | B. One monolith | C. Core + agents + actuators |
|---|---|---|---|
| Deployables to reach the first working flow | 5 or more | 1 | 1 core + existing agents |
| Deployables when 3 action classes exist | 5+ and growing | 1 | 1 core + agents + 3 actuators |
| Internal network hops on the main path | 3 to 4 | 0 | 1 (agent to core), plus 1 per executed action |
| Service-to-service authentication needed | Everywhere | None | Two channels |
| Blast radius of a compromised core | Depends on wiring | Everything | No node or workload write access |
| Can scale one component alone | Yes | No | Core as a unit. Agents scale with nodes. Actuators separately |
| Failure isolation | Best | Worst | Good. A failed actuator does not stop detection |
| Operational load for a small team | High | Low | Moderate, grows with enabled actions |
| Needs NATS | Yes | No | No at first (see below) |
| Work already in the chart that is wasted | None | Most | Gateway, dashboard and shared parts. Separate correlation and NATS are dropped |
| Reversible | Hard to merge back | Hard to split | Easy either way: a process boundary, not a rewrite |

## Recommendation: C, built in stages

Complexity grows only with real capability.

1. **Stage 1: core and agents.** One core Deployment. No actuator exists yet, so the core has no write access
   (matches the chart RBAC change). Agents send events over one authenticated channel.
2. **Stage 2: first actuator**, for pod isolation, when the eBeeControl wedge reaches approved enforcement. It gets its own
   ServiceAccount and a namespaced Role for the target namespaces.
3. **Stage 3: more actuators** (cordon, certificate renewal) one at a time, each with its own identity.

Dropping the chart's separate correlation Deployment and NATS is part of this. If high availability later needs a
shared event stream, NATS JetStream or PostgreSQL can be added behind the same interface. It is not needed for a
single active core.

### Agent to core channel (decided)

gRPC streaming with mutual TLS, carrying the CloudEvents-compatible event ([ADR 0001](0001-vendor-neutral-integration.md)).
The core takes the emitting module from the client certificate identity, never from the event body.

### Agent identity (decided)

Every agent needs a verifiable identity so the core can fix the `module` field and reject impostors.

| Option | How it works | For | Against |
|---|---|---|---|
| **A. cert-manager with our own CA** | cert-manager issues short-lived client certificates, one per module (or per pod with the csi-driver). The core maps the certificate identity to a module | One well-known component most clusters already run. No new control plane. Works on any Kubernetes and any CNI. Automatic rotation. Easy for open-source users to install | One certificate per module is a **shared** identity across nodes, so a stolen certificate works until it expires. Per-pod certificates need the cert-manager csi-driver, a privileged DaemonSet. We run the CA, so we own the trust root |
| **B. SPIFFE and SPIRE** | SPIRE attests each node and workload and issues short-lived per-workload identities (SVIDs) | Strongest identity: per node and per pod, short-lived, federation across clusters. Cilium can use it for mutual authentication | Adds a server, an agent on every node, and registration entries to operate. Heavy for a small team, and for users who just want to try the project |
| **C. Service mesh mTLS** | The mesh sidecar or node proxy does mutual TLS and gives each workload an identity | Transparent to our code | Assumes the customer runs a mesh and that it covers node agents, many of which use the host network. Ties us to one mesh. We cannot assume it |
| **D. Projected ServiceAccount tokens** | The agent sends a short-lived, audience-bound token. The core validates it | No PKI. Identity is the ServiceAccount. Rotated by the kubelet | Not mutual TLS. The core needs to call `TokenReview` or fetch the cluster's signing keys. `TokenReview` is a `create` on a Kubernetes API, which our chart check forbids unless it gets a named exception |

**Decision (2026-12-08): A now, with SPIFFE-shaped identities, and B (SPIRE) as an upgrade.**

1. Use **cert-manager with a CA we control per installation**. Certificates are short-lived (for example 24 hours) and renewed automatically.
2. Put the identity in the certificate as a **SPIFFE URI SAN** of the form `spiffe://<trust-domain>/ns/<namespace>/sa/<serviceaccount>`, for example
   `spiffe://cluster-a.titanops.local/ns/titanops/sa/earthworm-agent`. The core authorizes on that URI only and maps
   `ServiceAccount → module` in its own configuration. Replacing cert-manager with SPIRE later then changes the issuer, not the core.
   The `/sa/` form is the default SPIRE uses for Kubernetes workloads, so no mapping changes later. (The example first discussed used
   `/module/<name>`. The `/sa/` form replaces it for that reason.)
3. Start with **one identity per module**, not per pod. Because that identity is shared, treat every agent event as **untrusted input**:
   events never trigger an action on their own. A disruptive action needs the context check, the guard, an approval (L3) and,
   for high-impact actions, **corroboration by a second independent signal**.
4. Do not depend on a mesh. If a customer has one, it can run underneath.

Moving to per-pod identities (csi-driver, or SPIRE) is a later hardening step, triggered by the first customer that needs it.

## Consequences

Good:
- A compromise of the core does not become a compromise of nodes or workloads.
- The chart and the code describe the same system.
- Few new moving parts at each stage.

Costs and risks:
- Two authenticated channels to design, build and test.
- Actuators duplicate guard checks on purpose (defense in depth). The checks must share one implementation, or they
  drift (today there are three guard implementations with different keys).
- The in-process module contract (`platform.Module`) stays for core modules. Agents need a separate contract.

## What changes if accepted

- Chart: remove the separate correlation Deployment and the NATS Deployment. Keep gateway and dashboard, and make
  the core one Deployment. The RBAC change already matches.
- Code: wire the correlation engine into the core. Add an ingest endpoint for agents. Define the actuator request
  format.
- Docs: STATUS and the pitch describe this topology.

## Alternatives rejected

- **Sidecar per module.** Adds a process per module without separating privilege.
- **Service mesh first.** Useful for mutual TLS, but not a topology decision. It can be adopted under C.
