package main

import (
	"bytes"
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// Tests of the agent channel objects in the chart (F3.8). They need helm like the other chart
// tests (TITANOPS_REQUIRE_HELM=1 makes a missing helm a failure).

var ingestOn = []string{
	"--namespace", "titanops",
	"--set", "ingest.grpc.enabled=true",
	"--set", "ingest.grpc.trustDomain=cluster-a.titanops.local",
	"--set", "ingest.grpc.identities[0].namespace=titanops",
	"--set", "ingest.grpc.identities[0].serviceAccount=earthworm-agent",
	"--set", "ingest.grpc.identities[0].module=earthworm",
	"--set", "ingest.grpc.identities[1].namespace=titanops",
	"--set", "ingest.grpc.identities[1].serviceAccount=tlapix-agent",
	"--set", "ingest.grpc.identities[1].module=tlapix",
}

func withCertManager() []string {
	return append(append([]string{}, ingestOn...),
		"--set", "ingest.grpc.certManager.enabled=true",
		"--set", "ingest.grpc.certManager.clientCertificates[0].name=earthworm-agent",
		"--set", "ingest.grpc.certManager.clientCertificates[0].serviceAccount=earthworm-agent",
		"--set", "ingest.grpc.certManager.clientCertificates[0].secretName=earthworm-agent-ingest-tls",
	)
}

func renderAny(t *testing.T, args ...string) []map[string]any {
	t.Helper()
	cmd := exec.Command(helmBinary(t), append([]string{"template", "check", chartDir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("helm template: %v: %s", err, stderr.String())
	}
	var docs []map[string]any
	dec := yaml.NewDecoder(bytes.NewReader(out))
	for {
		var d map[string]any
		if err := dec.Decode(&d); err != nil {
			if errors.Is(err, io.EOF) {
				return docs
			}
			t.Fatalf("parsing helm output: %v", err)
		}
		if d != nil {
			docs = append(docs, d)
		}
	}
}

func kindsOf(docs []map[string]any) map[string][]map[string]any {
	m := map[string][]map[string]any{}
	for _, d := range docs {
		k, _ := d["kind"].(string)
		m[k] = append(m[k], d)
	}
	return m
}

func get2(m map[string]any, path ...string) any {
	var cur any = m
	for _, p := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[p]
	}
	return cur
}

func TestChartAgentChannelIsOffByDefault(t *testing.T) {
	for _, d := range renderAny(t) {
		name, _ := get2(d, "metadata", "name").(string)
		if strings.Contains(name, "ingest") || d["kind"] == "Certificate" || d["kind"] == "NetworkPolicy" {
			t.Errorf("%v %s is rendered by default", d["kind"], name)
		}
	}
	_, _, dep := gatewayEnv(t, renderChart(t))
	for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
		if strings.HasPrefix(e.Name, "TITANOPS_INGEST_") {
			t.Errorf("%s is set by default", e.Name)
		}
	}
}

// gateway.podSecurityContext is empty by default, which renders no pod securityContext. When set
// (the Secret volumes are 0440 and the image runs as 65532, so fsGroup is needed) it is rendered
// on the gateway pod.
func TestChartGatewayPodSecurityContext(t *testing.T) {
	podSpec := func(docs []map[string]any) map[string]any {
		for _, d := range docs {
			if d["kind"] == "Deployment" && strings.HasSuffix(get2(d, "metadata", "name").(string), "-gateway") {
				m, _ := get2(d, "spec", "template", "spec").(map[string]any)
				return m
			}
		}
		t.Fatal("no gateway Deployment")
		return nil
	}
	if sc, ok := podSpec(renderAny(t))["securityContext"]; ok {
		t.Errorf("the default render has a pod securityContext: %v", sc)
	}
	set := podSpec(renderAny(t, "--set", "gateway.podSecurityContext.fsGroup=65532", "--set", "gateway.podSecurityContext.runAsUser=65532"))
	sc, _ := set["securityContext"].(map[string]any)
	if sc["fsGroup"] != 65532 || sc["runAsUser"] != 65532 {
		t.Errorf("securityContext = %v, want fsGroup and runAsUser 65532", sc)
	}
}

func TestChartAgentChannelEnvIsReadByTheBinaryAndStartsIt(t *testing.T) {
	known := knownEnvNames(t)
	for _, args := range [][]string{append(append([]string{}, ingestOn...), "--set", "ingest.grpc.tls.existingSecret=my-tls"), withCertManager()} {
		docs := renderChart(t, args...)
		env, _, dep := gatewayEnv(t, docs)
		var names []string
		got := map[string]string{}
		for _, e := range env {
			names = append(names, e.Name)
			got[e.Name] = e.Value
		}
		if bad := unreadNames(names, known); len(bad) > 0 {
			t.Errorf("the chart sets names the binary never reads: %v", bad)
		}
		// The rendered env must load into a valid configuration (the pod would start).
		cfg, err := loadConfig(func(k string) string { return got[k] })
		if err != nil {
			t.Fatalf("the rendered env does not load: %v", err)
		}
		g := cfg.IngestGRPC
		if !g.Enabled || g.Addr != ":9443" || g.Policy.TrustDomain != "cluster-a.titanops.local" || len(g.Policy.Modules) != 2 {
			t.Errorf("config from the chart: %+v", g)
		}
		if g.Limits.IdentityRate != 16 || g.Limits.GlobalRate != 64 || g.Limits.ReplayMaxPerIdentity != 65536 || g.Limits.ReplayMaxEntries != 262144 || g.Limits.QueueSize != 1024 || g.ReloadInterval.String() != "1m0s" {
			t.Errorf("limits from the chart: %+v", g.Limits)
		}
		c := dep.Spec.Template.Spec.Containers[0]
		var port bool
		for _, p := range c.Ports {
			if p.Name == "ingest-grpc" && p.ContainerPort == 9443 {
				port = true
			}
		}
		if !port {
			t.Error("the gateway container does not declare the ingest port")
		}
		// The probes still target the HTTP port: they are unaffected by the channel.
		if c.LivenessProbe.HTTPGet.Path != "/livez" || c.ReadinessProbe.HTTPGet.Path != "/readyz" {
			t.Error("probes changed")
		}
	}
}

func TestChartAgentChannelRendersFailClosed(t *testing.T) {
	bin := helmBinary(t)
	run := func(args ...string) string {
		out, err := exec.Command(bin, append([]string{"template", "check", chartDir}, args...)...).CombinedOutput()
		if err == nil {
			t.Errorf("helm template %v succeeded", args)
		}
		return string(out)
	}
	if o := run("--set", "ingest.grpc.enabled=true"); !strings.Contains(o, "ingest.grpc") {
		t.Errorf("no TLS source: %s", o)
	}
	if o := run("--set", "ingest.grpc.enabled=true", "--set", "ingest.grpc.tls.existingSecret=x", "--set", "ingest.grpc.trustDomain=a.local"); !strings.Contains(o, "identities") {
		t.Errorf("no identities: %s", o)
	}
	if o := run(append(append([]string{}, ingestOn...), "--set", "ingest.grpc.trustDomain=", "--set", "ingest.grpc.tls.existingSecret=x")...); !strings.Contains(o, "trustDomain") {
		t.Errorf("no trust domain: %s", o)
	}
	both := append(append([]string{}, ingestOn...), "--set", "ingest.grpc.certManager.enabled=true", "--set", "ingest.grpc.tls.existingSecret=x")
	if o := run(both...); !strings.Contains(o, "not both") {
		t.Errorf("both TLS sources: %s", o)
	}
	np := append(append([]string{}, ingestOn...), "--set", "ingest.grpc.tls.existingSecret=x", "--set", "ingest.grpc.networkPolicy.enabled=true")
	if o := run(np...); !strings.Contains(o, "networkPolicy.from") {
		t.Errorf("empty network policy: %s", o)
	}
}

func TestChartAgentChannelObjects(t *testing.T) {
	args := append(withCertManager(),
		"--set", "ingest.grpc.networkPolicy.enabled=true",
		"--set", "ingest.grpc.networkPolicy.from[0].podSelector.matchLabels.titanops-ingest-client=true")
	docs := renderAny(t, args...)
	k := kindsOf(docs)

	// No Role, ClusterRole or binding: the chart gains no rights.
	for _, kind := range []string{"Role", "ClusterRole", "RoleBinding", "ClusterRoleBinding"} {
		if len(k[kind]) != 0 {
			t.Errorf("%s rendered with the agent channel on", kind)
		}
	}
	// The ingest Service is ClusterIP and targets the ingest port only.
	var svc map[string]any
	for _, s := range k["Service"] {
		if strings.HasSuffix(get2(s, "metadata", "name").(string), "-ingest") {
			svc = s
		}
	}
	if svc == nil || get2(svc, "spec", "type") != "ClusterIP" {
		t.Fatalf("ingest Service: %v", svc)
	}
	ports := get2(svc, "spec", "ports").([]any)
	if len(ports) != 1 || ports[0].(map[string]any)["targetPort"] != "ingest-grpc" {
		t.Errorf("ingest Service ports: %v", ports)
	}

	// cert-manager objects.
	byName := map[string]map[string]any{}
	for _, kind := range []string{"Issuer", "Certificate"} {
		for _, o := range k[kind] {
			byName[kind+"/"+get2(o, "metadata", "name").(string)] = o
		}
	}
	for _, want := range []string{
		"Issuer/check-titanops-ingest-bootstrap", "Certificate/check-titanops-ingest-ca", "Issuer/check-titanops-ingest-ca",
		"Certificate/check-titanops-ingest-server", "Certificate/earthworm-agent",
	} {
		if byName[want] == nil {
			t.Errorf("missing %s (have %v)", want, keys(byName))
		}
	}
	if get2(byName["Certificate/check-titanops-ingest-ca"], "spec", "isCA") != true {
		t.Error("the CA certificate is not isCA")
	}
	// The CA keeps its key when it renews, so client certificates issued before the renewal
	// still verify (rotationPolicy Always would leave only the new CA in the server Secret).
	if got := get2(byName["Certificate/check-titanops-ingest-ca"], "spec", "privateKey", "rotationPolicy"); got != "Never" {
		t.Errorf("the CA rotationPolicy is %v, want Never", got)
	}
	// The module client certificate: exactly one URI SAN with the expected form, no other SAN.
	cc := byName["Certificate/earthworm-agent"]
	uris, _ := get2(cc, "spec", "uris").([]any)
	if len(uris) != 1 || uris[0] != "spiffe://cluster-a.titanops.local/ns/titanops/sa/earthworm-agent" {
		t.Errorf("client certificate URIs: %v", uris)
	}
	for _, f := range []string{"dnsNames", "emailAddresses", "ipAddresses", "commonName"} {
		if get2(cc, "spec", f) != nil {
			t.Errorf("client certificate sets %s: the core refuses other SAN types", f)
		}
	}
	if !contains(get2(cc, "spec", "usages"), "client auth") || contains(get2(cc, "spec", "usages"), "server auth") {
		t.Errorf("client certificate usages: %v", get2(cc, "spec", "usages"))
	}
	srv := byName["Certificate/check-titanops-ingest-server"]
	if !contains(get2(srv, "spec", "usages"), "server auth") || get2(srv, "spec", "secretName") != "check-titanops-ingest-tls" {
		t.Errorf("server certificate: %v", srv["spec"])
	}
	// The gateway Deployment mounts that Secret, read-only.
	var mounted bool
	for _, d := range k["Deployment"] {
		if !strings.HasSuffix(get2(d, "metadata", "name").(string), "-gateway") {
			continue
		}
		for _, v := range get2(d, "spec", "template", "spec", "volumes").([]any) {
			if get2(v.(map[string]any), "secret", "secretName") == "check-titanops-ingest-tls" {
				mounted = true
			}
		}
	}
	if !mounted {
		t.Error("the gateway Deployment does not mount the ingest TLS Secret")
	}

	// NetworkPolicy: gateway HTTP stays open, the ingest port is limited to the listed pods.
	np := k["NetworkPolicy"]
	if len(np) != 1 {
		t.Fatalf("NetworkPolicy objects: %d", len(np))
	}
	rules := get2(np[0], "spec", "ingress").([]any)
	if len(rules) != 2 {
		t.Fatalf("ingress rules: %v", rules)
	}
	open := rules[0].(map[string]any)
	if open["from"] != nil || open["ports"].([]any)[0].(map[string]any)["port"] != 8080 {
		t.Errorf("the HTTP rule: %v", open)
	}
	limited := rules[1].(map[string]any)
	if limited["from"] == nil || limited["ports"].([]any)[0].(map[string]any)["port"] != 9443 {
		t.Errorf("the ingest rule: %v", limited)
	}
}

func keys[V any](m map[string]V) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func contains(v any, want string) bool {
	l, _ := v.([]any)
	for _, x := range l {
		if x == want {
			return true
		}
	}
	return false
}
