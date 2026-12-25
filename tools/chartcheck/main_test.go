package main

import (
	"strings"
	"testing"
)

const okRole = `
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: {name: ok}
rules:
  - apiGroups: [""]
    resources: ["nodes", "pods"]
    verbs: ["get", "list", "watch"]
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: d}
spec:
  template:
    spec:
      automountServiceAccountToken: false
`

func TestCheckPassesReadOnly(t *testing.T) {
	got, err := Check([]byte(okRole), false)
	if err != nil || len(got) != 0 {
		t.Fatalf("want no problems, got %v %v", got, err)
	}
}

func TestCheckFlagsViolations(t *testing.T) {
	cases := map[string]string{
		"secrets":           `{kind: ClusterRole, metadata: {name: x}, rules: [{apiGroups: [""], resources: [secrets], verbs: [get]}]}`,
		"wildcard resource": `{kind: Role, metadata: {name: x}, rules: [{apiGroups: [""], resources: ["*"], verbs: [get]}]}`,
		"wildcard verb":     `{kind: Role, metadata: {name: x}, rules: [{apiGroups: [""], resources: [pods], verbs: ["*"]}]}`,
		"patch":             `{kind: ClusterRole, metadata: {name: x}, rules: [{apiGroups: [""], resources: [nodes], verbs: [get, patch]}]}`,
		"delete":            `{kind: ClusterRole, metadata: {name: x}, rules: [{apiGroups: [""], resources: [pods], verbs: [delete]}]}`,
		"create":            `{kind: Role, metadata: {name: x}, rules: [{apiGroups: [networking.k8s.io], resources: [networkpolicies], verbs: [create]}]}`,
		"escalate":          `{kind: ClusterRole, metadata: {name: x}, rules: [{apiGroups: [rbac.authorization.k8s.io], resources: [clusterroles], verbs: [escalate]}]}`,
		"impersonate":       `{kind: ClusterRole, metadata: {name: x}, rules: [{apiGroups: [""], resources: [users], verbs: [impersonate]}]}`,
		"automount unset":   `{kind: Deployment, metadata: {name: x}, spec: {template: {spec: {}}}}`,
	}
	for name, y := range cases {
		got, err := Check([]byte(y), false)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(got) == 0 {
			t.Errorf("%s: want a violation, got none", name)
		}
	}
}

func TestForbidRoles(t *testing.T) {
	got, _ := Check([]byte(okRole), true)
	if len(got) != 1 || !strings.Contains(got[0], "no Role or ClusterRole is allowed") {
		t.Fatalf("want one forbid-roles violation, got %v", got)
	}
	got, _ = Check([]byte(`{kind: ServiceAccount, metadata: {name: s}}`), true)
	if len(got) != 0 {
		t.Errorf("ServiceAccounts are fine: %v", got)
	}
}

func TestBadYAML(t *testing.T) {
	if _, err := Check([]byte("kind: [unterminated"), false); err == nil {
		t.Fatal("want a parse error")
	}
}

func TestRemovedComponentsAreFlagged(t *testing.T) {
	for _, y := range []string{
		`{kind: Deployment, metadata: {name: r-titanops-correlation}, spec: {template: {spec: {automountServiceAccountToken: false}}}}`,
		`{kind: Service, metadata: {name: r-titanops-event-bus}}`,
		`{kind: StatefulSet, metadata: {name: r-event-bus}, spec: {template: {spec: {automountServiceAccountToken: false}}}}`,
	} {
		got, err := Check([]byte(y), false)
		if err != nil || len(got) != 1 || !strings.Contains(got[0], "ADR 0004") {
			t.Errorf("%s: want one ADR 0004 violation, got %v %v", y, got, err)
		}
	}
	// The gateway keeps passing.
	if got, _ := Check([]byte(`{kind: Service, metadata: {name: r-titanops-gateway}}`), false); len(got) != 0 {
		t.Errorf("gateway Service flagged: %v", got)
	}
}
