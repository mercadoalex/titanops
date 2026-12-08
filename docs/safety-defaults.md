# Safety Defaults

Modules that can change a cluster must fail safe. This page describes the guardrails that exist today and what is still missing.

## Earthworm (`modules/earthworm`)

### Modes

| Mode | Behavior |
|---|---|
| `observe` (default) | Decides and reports. Never calls the Kubernetes API to change anything. Emits `remediation_recommended`. |
| `enforce` | Executes remediation, subject to the guardrails below. Must be chosen explicitly. |

An empty or missing `Mode` means `observe`. Any other value is a configuration error.

Module configuration is the JSON in `TITANOPS_EARTHWORM_CONFIG`:

```json
{
  "NodeID": "worker-1",
  "Mode": "enforce",
  "ProtectedNamespaces": ["payments"],
  "ProtectedNodes": ["worker-9"],
  "CooldownSeconds": 900,
  "MaxActionsPerHour": 3,
  "MaxPodsPerAction": 1
}
```

### Guardrails (enforce mode)

| Guardrail | Rule |
|---|---|
| Node match | The heartbeat must be for the node this agent monitors (`NodeID`). A signal for another node is refused. |
| Control plane | Nodes with a `node-role.kubernetes.io/control-plane` or `.../master` label are refused. If the Kubernetes client cannot report node roles, or the lookup fails, the action is refused (fail closed). |
| Protected nodes | Nodes in `ProtectedNodes` are refused. |
| Protected namespaces | `kube-system`, `kube-public`, `kube-node-lease`, plus `ProtectedNamespaces`. Pods there are never restarted. |
| Eligible pods | Only running pods with a controller. Bare pods, DaemonSet pods and static (node-owned) pods are excluded. |
| Pod cap | At most `MaxPodsPerAction` pods per action (default 1). Earlier code restarted every pod on the node. |
| Cooldown | At least `CooldownSeconds` (default 900) between actions on the same node. |
| Rate limit | At most `MaxActionsPerHour` (default 3) actions per agent. |

A skipped or failed action does not start the cooldown.

### Outcomes and events

| Event type | Severity | Meaning |
|---|---|---|
| `autonomous_remediation` | high | The cluster **was changed**. `payload.executed` is `true`, `payload.targets` lists what changed. |
| `remediation_recommended` | medium | Observe mode. Nothing changed. |
| `remediation_skipped` | low | A guardrail refused it, or no eligible target existed. `payload.reason` says why. Nothing changed. |
| `remediation_failed` | high | A Kubernetes call failed. |

Only `autonomous_remediation` means a change happened. Consumers must not treat the other types as actions.

### Simulated AI scores

`shared/titanops-ai` currently scores by averaging the input features. It marks its responses `Simulated: true`. Earthworm ignores simulated scores and uses its rule-based detection on the real metrics, and the result says `WasRuleBased`. The flag goes away only when a real ONNX Runtime session replaces the placeholder.

## eBeeControl (Go port, `modules/ebeecontrol`)

Pod isolation and network blocking are not implemented in the Go port. They return `ErrNotImplemented`. The executor reports the action as failed without retrying and raises the critical escalation, instead of recording a successful isolation that did not happen. The TypeScript repository has the NetworkPolicy code to port (it also needs its selector and namespace bugs fixed first, see the portfolio review).

Honeytoken deployment in the Go port uses the in-memory deployer, so tokens are not created in the cluster.

## Platform (`cmd/titanops`)

In live mode there is no production auto-action executor. Recommended actions are reported as failed with the reason "not implemented", so `ActionExecuted` stays `false`. Mock mode uses the no-op executor and dry-run mode logs, as before.

## Not covered yet

- Pod restarts use delete, not the eviction API, so PodDisruptionBudgets are not honored. Pods are limited and cooled down, but not PDB-aware.
- Cordon updates the whole Node object. A patch would avoid overwriting concurrent changes.
- No uncordon or automatic undo.
- No chart grants the RBAC Earthworm's enforce mode needs (`nodes` update, `pods` delete), and the platform does not yet pass a Kubernetes client to modules, so enforce mode cannot run in the platform binary today.
- Gateway has no authentication, and `operator_id` comes from the request body.
- Approval workflow (a human confirms before an action) does not exist.
