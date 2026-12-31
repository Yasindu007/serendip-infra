// Package helmtest renders the charts the platform installs, so a test can
// say what their pods ask for (spec 041 plan decision 14).
package helmtest

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// Workload is a pod template a chart makes.
type Workload struct {
	Kind, Name string
	Pod        Pod
}

// Pod is what the tests read of a pod's spec.
type Pod struct {
	Affinity    map[string]any   `json:"affinity"`
	Tolerations []map[string]any `json:"tolerations"`
	Containers  []struct {
		Name      string `json:"name"`
		Resources struct {
			Requests map[string]any `json:"requests"`
		} `json:"resources"`
	} `json:"containers"`
}

// Rendered is what the install args would make, by `helm template`. It
// downloads the chart, so it's for tests run with SERENDIP_CHARTS_LIVE=1.
func Rendered(t *testing.T, args []string) []Workload {
	t.Helper()
	if os.Getenv("SERENDIP_CHARTS_LIVE") == "" {
		t.Skip("SERENDIP_CHARTS_LIVE isn't set")
	}
	cmd := []string{"template", "--kube-version", "1.36.4"}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "upgrade", "--install", "--create-namespace", "--wait":
		case "--timeout":
			i++
		default:
			cmd = append(cmd, args[i])
		}
	}
	out, err := exec.Command("helm", cmd...).Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Fatalf("helm %s: %v\n%s", strings.Join(cmd[:3], " "), err, e.Stderr)
		}
		t.Fatal(err)
	}
	var ws []Workload
	for doc := range strings.SplitSeq(string(out), "\n---") {
		var o struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Template struct {
					Spec Pod `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
		}
		if err := yaml.Unmarshal([]byte(doc), &o); err != nil {
			t.Fatalf("decode a rendered object: %v", err)
		}
		if slices.Contains([]string{"Deployment", "DaemonSet", "StatefulSet", "Job"}, o.Kind) {
			ws = append(ws, Workload{Kind: o.Kind, Name: o.Metadata.Name, Pod: o.Spec.Template.Spec})
		}
	}
	if len(ws) == 0 {
		t.Fatal("the chart makes no pods")
	}
	return ws
}

// Requests fails the test for a container that asks for no processor or no
// memory: the scheduler would count it as nothing, and fill its machine. A
// Job runs once, at the install.
func Requests(t *testing.T, ws []Workload) {
	t.Helper()
	for _, w := range ws {
		if w.Kind == "Job" {
			continue
		}
		for _, c := range w.Pod.Containers {
			for _, r := range []string{"cpu", "memory"} {
				if _, ok := c.Resources.Requests[r]; !ok {
					t.Errorf("%s %s: container %s requests no %s", w.Kind, w.Name, c.Name, r)
				}
			}
		}
	}
}
