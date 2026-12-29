{{/*
TitanOps Helm Chart - Shared Template Functions
*/}}

{{/*
Expand the name of the chart.
*/}}
{{- define "titanops.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "titanops.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "titanops.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels for all resources.
*/}}
{{- define "titanops.labels" -}}
helm.sh/chart: {{ include "titanops.chart" . }}
{{ include "titanops.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: titanops
{{- end }}

{{/*
Selector labels used in matchLabels.
*/}}
{{- define "titanops.selectorLabels" -}}
app.kubernetes.io/name: {{ include "titanops.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Component-specific labels.
Usage: {{ include "titanops.componentLabels" (dict "component" "gateway" "context" .) }}
*/}}
{{- define "titanops.componentLabels" -}}
helm.sh/chart: {{ include "titanops.chart" .context }}
app.kubernetes.io/name: {{ include "titanops.name" .context }}
app.kubernetes.io/instance: {{ .context.Release.Name }}
app.kubernetes.io/version: {{ .context.Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .context.Release.Service }}
app.kubernetes.io/part-of: titanops
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{/*
Component-specific selector labels.
Usage: {{ include "titanops.componentSelectorLabels" (dict "component" "gateway" "context" .) }}
*/}}
{{- define "titanops.componentSelectorLabels" -}}
app.kubernetes.io/name: {{ include "titanops.name" .context }}
app.kubernetes.io/instance: {{ .context.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{/*
Shared ServiceAccount name.
*/}}
{{- define "titanops.serviceAccountName" -}}
{{- printf "%s-sa" (include "titanops.fullname" .) }}
{{- end }}

{{/*
ServiceAccount of the platform core (the gateway pod, which hosts the in-process modules).
It is the only identity that may be given Kubernetes API access, and only read-only (see rbac.readOnly).
*/}}
{{- define "titanops.coreServiceAccountName" -}}
{{- printf "%s-core-sa" (include "titanops.fullname" .) }}
{{- end }}

{{/*
True when a module is enabled AND its read-only Kubernetes access is switched on.
Usage: {{ include "titanops.readOnlyOn" (dict "module" "earthworm" "context" .) }}
*/}}
{{- define "titanops.readOnlyOn" -}}
{{- $m := .module -}}
{{- $ctx := .context -}}
{{- if and (index $ctx.Values $m "enabled") (index $ctx.Values "rbac" "readOnly" $m) -}}
true
{{- end -}}
{{- end }}

{{/*
True when the core needs a Kubernetes API token at all.
*/}}
{{- define "titanops.coreNeedsApiToken" -}}
{{- if or (include "titanops.readOnlyOn" (dict "module" "earthworm" "context" .)) (include "titanops.readOnlyOn" (dict "module" "ebeecontrol" "context" .)) (include "titanops.readOnlyOn" (dict "module" "quack" "context" .)) (include "titanops.readOnlyOn" (dict "module" "tlapix" "context" .)) -}}
true
{{- end -}}
{{- end }}

{{/*
Shared ConfigMap name.
*/}}
{{- define "titanops.configMapName" -}}
{{- printf "%s-config" (include "titanops.fullname" .) }}
{{- end }}

{{/*
Check if any module is enabled.
*/}}
{{- define "titanops.anyModuleEnabled" -}}
{{- if or .Values.tlapix.enabled .Values.earthworm.enabled .Values.ebeecontrol.enabled .Values.quack.enabled -}}
true
{{- end -}}
{{- end }}

{{/*
Check if any platform component is enabled.
*/}}
{{- define "titanops.anyComponentEnabled" -}}
{{- if or (include "titanops.anyModuleEnabled" .) .Values.gateway.enabled .Values.dashboard.enabled -}}
true
{{- end -}}
{{- end }}

{{/*
Namespace for deployment.
*/}}
{{- define "titanops.namespace" -}}
{{- default .Release.Namespace .Values.namespaceOverride }}
{{- end }}

{{/*
True when the agent channel is enabled.
*/}}
{{- define "titanops.ingestEnabled" -}}
{{- if and .Values.gateway.enabled .Values.ingest.grpc.enabled -}}
true
{{- end -}}
{{- end }}

{{/*
Name of the Secret that holds the agent channel server certificate, key and client CA bundle.
Fails the render if the choice is not exactly one of certManager.enabled or tls.existingSecret.
*/}}
{{- define "titanops.ingestTLSSecret" -}}
{{- $g := .Values.ingest.grpc -}}
{{- if and $g.certManager.enabled $g.tls.existingSecret -}}
{{- fail "ingest.grpc: set either certManager.enabled or tls.existingSecret, not both" -}}
{{- else if $g.certManager.enabled -}}
{{- printf "%s-ingest-tls" (include "titanops.fullname" .) -}}
{{- else if $g.tls.existingSecret -}}
{{- $g.tls.existingSecret -}}
{{- else -}}
{{- fail "ingest.grpc.enabled needs ingest.grpc.certManager.enabled=true or ingest.grpc.tls.existingSecret (the channel never runs without mutual TLS)" -}}
{{- end -}}
{{- end }}

{{/*
The identity mapping as the binary reads it: namespace/serviceaccount=module,...
Fails the render when it is empty.
*/}}
{{- define "titanops.ingestIdentities" -}}
{{- $items := list -}}
{{- range .Values.ingest.grpc.identities -}}
{{- $items = append $items (printf "%s/%s=%s" (required "ingest.grpc.identities[].namespace is required" .namespace) (required "ingest.grpc.identities[].serviceAccount is required" .serviceAccount) (required "ingest.grpc.identities[].module is required" .module)) -}}
{{- end -}}
{{- if not $items -}}
{{- fail "ingest.grpc.enabled needs at least one entry in ingest.grpc.identities (there is no default identity)" -}}
{{- end -}}
{{- join "," $items -}}
{{- end }}

{{/*
Name of the agent channel Service.
*/}}
{{- define "titanops.ingestServiceName" -}}
{{- printf "%s-ingest" (include "titanops.fullname" .) -}}
{{- end }}
