package resource

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateNodePool(t *testing.T) {
	for _, tc := range []struct {
		name string
		m    Metadata
		s    NodePoolSpec
		ok   bool
	}{
		{"named", Metadata{Name: "gpu"}, NodePoolSpec{Role: PoolRoleApps}, true},
		{"named that borrows", Metadata{Name: "gpu-2"}, NodePoolSpec{Role: PoolRoleApps, Borrows: true}, true},
		{"control plane", Metadata{Name: "control-plane"}, NodePoolSpec{Role: PoolRoleControlPlane}, true},
		{"control plane borrows", Metadata{Name: "control-plane"}, NodePoolSpec{Role: PoolRoleControlPlane, Borrows: true}, false},
		{"platform borrows", Metadata{Name: "platform"}, NodePoolSpec{Role: PoolRolePlatform, Borrows: true}, false},
		{"no role", Metadata{Name: "gpu"}, NodePoolSpec{}, false},
		{"unknown role", Metadata{Name: "gpu"}, NodePoolSpec{Role: "lender"}, false},
		{"a name no label takes", Metadata{Name: "My GPUs"}, NodePoolSpec{Role: PoolRoleApps}, false},
		{"ends in a hyphen", Metadata{Name: "gpu-"}, NodePoolSpec{Role: PoolRoleApps}, false},
		{"40 letters", Metadata{Name: strings.Repeat("a", 40)}, NodePoolSpec{Role: PoolRoleApps}, true},
		{"41 letters", Metadata{Name: strings.Repeat("a", 41)}, NodePoolSpec{Role: PoolRoleApps}, false},
		{"owned", Metadata{Name: "gpu", OwnerRefs: []OwnerRef{{Kind: KindProject, ID: "p"}}}, NodePoolSpec{Role: PoolRoleApps}, false},
	} {
		if err := ValidateNodePool(tc.m, tc.s); (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrValidation)) {
			t.Errorf("%s: %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

func TestPoolOfANodeAndAnApp(t *testing.T) {
	for _, tc := range []struct {
		s    NodeSpec
		want string
	}{
		{NodeSpec{}, ""},
		{NodeSpec{Role: NodeRoleControlPlane}, PoolControlPlane},
		{NodeSpec{Role: NodeRoleControlPlane, Pool: "gpu"}, PoolControlPlane},
		{NodeSpec{Role: NodeRoleWorker}, PoolApps},
		{NodeSpec{Role: NodeRoleWorker, Pool: PoolPlatform}, PoolPlatform},
	} {
		if got := tc.s.PoolID(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.s, got, tc.want)
		}
	}
	for _, tc := range []struct{ comp, env, want string }{
		{"", "", PoolApps}, {"", "gpu", "gpu"}, {"big", "gpu", "big"}, {PoolApps, "gpu", PoolApps},
	} {
		if got := AppPool(ComponentSpec{Pool: tc.comp}, EnvironmentSpec{Pool: tc.env}); got != tc.want {
			t.Errorf("%+v: %q", tc, got)
		}
	}
	if ValidateNodeSpec(NodeSpec{Role: NodeRoleControlPlane, Pool: "gpu"}) == nil {
		t.Error("a control-plane member was given a pool")
	}
}

func TestApprovalPool(t *testing.T) {
	node := Scope{Kind: KindNode, ID: "n1"}
	for _, tc := range []struct {
		name string
		a    ApprovalAction
		ok   bool
	}{
		{"move", ApprovalAction{Verb: ApprovalVerbMovePool, Target: node, Pool: "gpu"}, true},
		{"move to nowhere", ApprovalAction{Verb: ApprovalVerbMovePool, Target: node}, false},
		{"move of an app", ApprovalAction{Verb: ApprovalVerbMovePool, Target: Scope{Kind: KindComponent, ID: "c"}, Pool: "gpu"}, false},
		{"worker's join", ApprovalAction{Verb: ApprovalVerbJoin, Target: node, Role: NodeRoleWorker, Address: "10.0.0.2", Pool: "gpu"}, true},
		{"worker's join without one", ApprovalAction{Verb: ApprovalVerbJoin, Target: node, Role: NodeRoleWorker, Address: "10.0.0.2"}, true},
		{"member's join", ApprovalAction{Verb: ApprovalVerbJoin, Target: node, Role: NodeRoleControlPlane, Address: "10.0.0.2", Pool: "gpu"}, false},
		{"drain", ApprovalAction{Verb: ApprovalVerbDrain, Target: node, Pool: "gpu"}, false},
		{"not an ID", ApprovalAction{Verb: ApprovalVerbMovePool, Target: node, Pool: "a b"}, false},
	} {
		if err := ValidateApprovalSpec(ApprovalSpec{Action: tc.a}); (err == nil) != tc.ok {
			t.Errorf("%s: %v, want ok %v", tc.name, err, tc.ok)
		}
	}
	a := ApprovalAction{Verb: ApprovalVerbMovePool, Target: node, Pool: "gpu"}
	if b := (ApprovalAction{Verb: ApprovalVerbMovePool, Target: node, Pool: PoolApps}); a.Equal(b) {
		t.Error("moves to two pools count as one request")
	}
}

func TestValidateComponentHealthPath(t *testing.T) {
	ports := []ComponentPort{{Name: "http", Port: 80}}
	for path, ok := range map[string]bool{"": true, "/": true, "/healthz?full=1": true, "healthz": false, "/a b": false, "/\"}": false, "/${x}": false, "/" + strings.Repeat("a", 200): false} {
		if err := ValidateComponentHealthPath(ComponentSpec{Ports: ports, HealthPath: path}); (err == nil) != ok {
			t.Errorf("%q: %v", path, err)
		}
	}
	if err := ValidateComponentHealthPath(ComponentSpec{HealthPath: "/up"}); err == nil {
		t.Error("a path without a port is accepted")
	}
}
