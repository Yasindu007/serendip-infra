package catalog

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Spec 041 T007: the flags for pools, copies and recovery.
func TestPlacementEdits(t *testing.T) {
	for name, tt := range map[string]struct {
		op, doc string
		args    map[string]any
		want    string // "" for a refusal
	}{
		"one copy":         {"deployments_update", `{"spec":{"component":"c"}}`, map[string]any{"replicas": 1}, `{"spec":{"component":"c","overrides":{"config":{"replicas":1}}}}`},
		"instead of two":   {"deployments_update", `{"spec":{"overrides":{"config":{"replicas":2,"x":"y"}}}}`, map[string]any{"replicas": 1}, `{"spec":{"overrides":{"config":{"replicas":1,"x":"y"}}}}`},
		"none":             {"deployments_update", `{"spec":{}}`, map[string]any{"replicas": 0}, ``},
		"with an identity": {"deployments_update", `{"spec":{}}`, map[string]any{"replicas": 1, "identity": "none"}, `{"spec":{"identity":{"type":"None"},"overrides":{"config":{"replicas":1}}}}`},
		"fast":             {"components_update", `{"spec":{"image":"i"}}`, map[string]any{"recovery": "fast"}, `{"spec":{"image":"i","recovery":"fast"}}`},
		"not fast again":   {"components_update", `{"spec":{"recovery":"fast"}}`, map[string]any{"recovery": "default"}, `{"spec":{}}`},
		"another recovery": {"components_update", `{"spec":{}}`, map[string]any{"recovery": "now"}, ``},
		"an app's pool":    {"components_update", `{"spec":{}}`, map[string]any{"pool": "p1"}, `{"spec":{"pool":"p1"}}`},
		"no pool":          {"environments_update", `{"spec":{"pool":"p1","production":true}}`, map[string]any{"pool": ""}, `{"spec":{"production":true}}`},
		"waits":            {"nodepools_update", `{"spec":{"role":"apps","borrows":true}}`, map[string]any{"borrows": false}, `{"spec":{"role":"apps","borrows":false}}`},
		"nothing said":     {"components_update", `{"spec":{"recovery":"fast","pool":"p1"}}`, nil, `{"spec":{"recovery":"fast","pool":"p1"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			op, ok := Lookup(tt.op)
			if !ok {
				t.Fatal("no such operation")
			}
			var doc map[string]any
			if err := json.Unmarshal([]byte(tt.doc), &doc); err != nil {
				t.Fatal(err)
			}
			args := map[string]any{"id": "x", "resource": doc}
			for k, v := range tt.args {
				args[k] = v
			}
			req, err := op.Request(args)
			if tt.want == "" {
				if err == nil {
					t.Errorf("accepted: %s", req.Body)
				} else if tt.args["replicas"] != nil && !strings.Contains(err.Error(), "must be 1 or more") {
					t.Errorf("the refusal: %v", err)
				}
				return
			}
			var got, want any
			if err != nil || json.Unmarshal(req.Body, &got) != nil || json.Unmarshal([]byte(tt.want), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s, want %s (%v)", req.Body, tt.want, err)
			}
		})
	}
}

// An assistant has no tool that writes a pool, and the tools it writes apps
// with say what recovery risks and how to stay at one copy.
func TestPlacementOnMCP(t *testing.T) {
	for _, op := range Operations() {
		if !op.MCP {
			continue
		}
		if strings.HasPrefix(op.Path, "/v1/nodepools") && !op.Hints.ReadOnly {
			t.Errorf("%s writes pools on MCP", op.Name)
		}
		for _, p := range op.ForMCP().Params {
			if p.In == InEdit && (p.Name == "recovery" || p.Name == "borrows" || p.Name == "pool") {
				t.Errorf("%s offers --%s on MCP", op.Name, p.Name)
			}
		}
	}
	for name, says := range map[string]string{
		"components_create": "runs twice", "components_update": "An assistant can't set it: it asks with approvals_request",
		"deployments_create": "Set 1 for an app that can't run beside itself", "deployments_promote": "replicas says how many",
	} {
		if op, ok := Lookup(name); !ok || !op.MCP || !strings.Contains(op.Summary, says) {
			t.Errorf("%s doesn't say %q", name, says)
		}
	}
	ask, _ := Lookup("approvals_request")
	if _, err := ask.Request(map[string]any{"verb": "movePool", "kind": "Node", "id": "n1", "pool": "p1"}); err != nil {
		t.Errorf("asking for a move: %v", err)
	}
	if _, err := ask.Request(map[string]any{"verb": "fastRecovery", "kind": "Component", "id": "c1", "reason": "r"}); err != nil {
		t.Errorf("asking for fast recovery: %v", err)
	}
	read, _ := Lookup("resources_list")
	if req, err := read.Request(map[string]any{"kind": "nodepools"}); err != nil || req.Path != "/v1/nodepools" {
		t.Errorf("reading pools: %v %v", req, err)
	}
}
