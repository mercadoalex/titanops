// Command chartcheck reads rendered Kubernetes manifests (multi-document YAML) on standard input and
// fails when the RBAC objects break the chart's least-privilege rules:
//
//   - no Role or ClusterRole may reach Secrets or use a wildcard resource;
//   - no Role or ClusterRole may carry a write verb (create, update, patch, delete, deletecollection)
//     or a privilege-escalation verb (escalate, bind, impersonate), or a wildcard verb;
//   - every pod template must set automountServiceAccountToken explicitly;
//   - no workload or Service may be named *-correlation or *-event-bus: the correlation engine runs
//     inside the core process and the chart deploys no event bus (ADR 0004).
//
// With -forbid-roles it also fails if any Role or ClusterRole is present at all (the default values
// render none).
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type doc struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name string `yaml:"name"`
	} `yaml:"metadata"`
	Rules []struct {
		APIGroups []string `yaml:"apiGroups"`
		Resources []string `yaml:"resources"`
		Verbs     []string `yaml:"verbs"`
	} `yaml:"rules"`
	Spec struct {
		Template struct {
			Spec struct {
				AutomountSAToken *bool `yaml:"automountServiceAccountToken"`
			} `yaml:"spec"`
		} `yaml:"template"`
	} `yaml:"spec"`
}

var forbiddenVerbs = map[string]bool{
	"*": true, "create": true, "update": true, "patch": true, "delete": true, "deletecollection": true,
	"escalate": true, "bind": true, "impersonate": true,
}

// removedComponents are name suffixes of components ADR 0004 removed as separate deployments.
var removedComponents = []string{"-correlation", "-event-bus"}

// Check returns every violation found in the manifests, sorted.
func Check(manifests []byte, forbidRoles bool) ([]string, error) {
	dec := yaml.NewDecoder(bytes.NewReader(manifests))
	var out []string
	for {
		var d doc
		if err := dec.Decode(&d); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("parsing manifests: %w", err)
		}
		switch d.Kind {
		case "Deployment", "StatefulSet", "DaemonSet", "Service":
			for _, suffix := range removedComponents {
				if strings.HasSuffix(d.Metadata.Name, suffix) {
					out = append(out, fmt.Sprintf("%s %q: the correlation engine runs in the core process and there is no event bus (ADR 0004)", d.Kind, d.Metadata.Name))
				}
			}
		}
		switch d.Kind {
		case "Role", "ClusterRole":
			if forbidRoles {
				out = append(out, fmt.Sprintf("%s %q: no Role or ClusterRole is allowed with these values", d.Kind, d.Metadata.Name))
			}
			for i, r := range d.Rules {
				for _, res := range r.Resources {
					if res == "secrets" || res == "*" {
						out = append(out, fmt.Sprintf("%s %q rule %d: reaches %q", d.Kind, d.Metadata.Name, i, res))
					}
				}
				for _, v := range r.Verbs {
					if forbiddenVerbs[v] {
						out = append(out, fmt.Sprintf("%s %q rule %d: verb %q is not allowed", d.Kind, d.Metadata.Name, i, v))
					}
				}
			}
		case "Deployment", "StatefulSet", "DaemonSet":
			if d.Spec.Template.Spec.AutomountSAToken == nil {
				out = append(out, fmt.Sprintf("%s %q: automountServiceAccountToken is not set explicitly", d.Kind, d.Metadata.Name))
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func main() {
	forbid := flag.Bool("forbid-roles", false, "fail if any Role or ClusterRole is rendered")
	flag.Parse()
	in, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "reading input:", err)
		os.Exit(2)
	}
	if len(bytes.TrimSpace(in)) == 0 {
		fmt.Fprintln(os.Stderr, "no manifests on standard input")
		os.Exit(2)
	}
	problems, err := Check(in, *forbid)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, "FAIL", p)
		}
		os.Exit(1)
	}
	fmt.Println("chart RBAC check passed")
}
