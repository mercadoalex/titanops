# Chart RBAC

The umbrella chart grants the least privilege it can. A script renders the chart and fails CI if that changes.

## What the chart creates

| Object | Purpose | Permissions |
|---|---|---|
| ServiceAccount `<release>-titanops-sa` | Correlation, dashboard, event bus, OllinAI adapter | **None.** No API token is mounted |
| ServiceAccount `<release>-titanops-core-sa` | The platform core (gateway pod, which hosts the in-process modules) | **None by default.** A token is mounted only when a module's read access is switched on |
| ClusterRole `<release>-titanops-<module>-read` | One per module, created only when `rbac.readOnly.<module>` is `true` and the module is enabled | `get`, `list`, `watch` on the objects listed in `values.yaml`. Never Secrets |

Default values render **no Role and no ClusterRole**. The platform does not call the Kubernetes API yet.

## What changed from the earlier chart

The earlier chart bound one ClusterRole to a single ServiceAccount used by every component. It granted
Secret read in all namespaces, `nodes patch`, `pods delete`, create and update on NetworkPolicies, and
`update` on Deployments and StatefulSets. That undid the least-privilege work in the standalone eBeeControl
and Tlapix charts. All of those permissions are gone. Nothing in the platform used them, because the
Kubernetes client is never set and the production action executor does not exist.

## Write access

This chart never grants a write verb or Secret access. When actuators exist
([ADR 0004](adr/0004-core-topology.md)), each action class gets its own ServiceAccount and a namespaced Role
for the namespaces it may act in, defined with the actuator, not here.

## The check

```bash
scripts/check-chart-rbac.sh        # needs helm and Go
```

It renders the chart twice (defaults, and every module's read access on) and runs `tools/chartcheck`, which fails
when a Role or ClusterRole:

- reaches `secrets` or a wildcard resource;
- carries `create`, `update`, `patch`, `delete`, `deletecollection`, `escalate`, `bind`, `impersonate` or `*`;

or when a workload leaves `automountServiceAccountToken` unset. With default values it also fails if any Role or
ClusterRole is rendered. CI runs it on every pull request.
