package reconcile_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

// A move to another pool writes the Node's pool once a person approved it,
// and is reached only when the cluster has the machine there (spec 041).
func TestApproval_MovePool(t *testing.T) {
	ctx := context.Background()
	f := newNodeVerbFixture(t, true)
	n := f.node("w1", resource.NodeJoined, false)
	n.Spec = resource.NodeSpec{Role: resource.NodeRoleWorker, Pool: resource.PoolApps}
	n, err := f.ns.Nodes.Update(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	a := f.approval(resource.ApprovalAction{Verb: resource.ApprovalVerbMovePool, Target: resource.Scope{Kind: resource.KindNode, ID: n.Metadata.ID}, Pool: resource.PoolPlatform},
		resource.ApprovalApproved, 0, time.Time{})
	verified := func() (resource.ConditionStatus, bool) {
		t.Helper()
		var again reconcile.RequeueAfter
		if err := f.reconcile(a); err != nil && !errors.As(err, &again) {
			t.Fatal(err)
		}
		got := f.getApproval(a)
		for _, c := range got.Status.Conditions {
			if c.Type == resource.ApprovalConditionVerified {
				return c.Status, got.Status.Settled
			}
		}
		return "", got.Status.Settled
	}
	verified()
	if n, _ = f.ns.Nodes.Get(ctx, n.Metadata.ID); n.Spec.Pool != resource.PoolPlatform {
		t.Fatalf("pool %q", n.Spec.Pool)
	}
	if st, settled := verified(); st != resource.ConditionFalse || settled {
		t.Errorf("before the cluster has it: %s, settled %v", st, settled)
	}
	n.Status.Pool = resource.PoolPlatform
	if _, err := f.ns.Nodes.Update(ctx, n); err != nil {
		t.Fatal(err)
	}
	if st, settled := verified(); st != resource.ConditionTrue || !settled {
		t.Errorf("once it's there: %s, settled %v", st, settled)
	}
}

func TestCheckMovePool(t *testing.T) {
	to := resource.NodePool{Metadata: resource.Metadata{ID: resource.PoolPlatform, Name: "platform"}, Spec: resource.NodePoolSpec{Role: resource.PoolRolePlatform}}
	worker := resource.NodeSpec{Role: resource.NodeRoleWorker}
	for _, tc := range []struct {
		name string
		spec resource.NodeSpec
		st   resource.NodeStatus
		ok   bool
	}{
		{"a worker", worker, resource.NodeStatus{Phase: resource.NodeJoined}, true},
		{"the only machine", resource.NodeSpec{Role: resource.NodeRoleControlPlane}, resource.NodeStatus{Phase: resource.NodeJoined, Primary: true}, false},
		{"there already", resource.NodeSpec{Role: resource.NodeRoleWorker, Pool: resource.PoolPlatform}, resource.NodeStatus{Phase: resource.NodeJoined}, false},
		{"asking to join", resource.NodeSpec{}, resource.NodeStatus{Phase: resource.NodeRequested}, false},
		{"draining", worker, resource.NodeStatus{Phase: resource.NodeDraining}, false},
		{"drain asked", resource.NodeSpec{Role: resource.NodeRoleWorker, Drain: true}, resource.NodeStatus{Phase: resource.NodeJoined}, false},
		{"in a plan", worker, resource.NodeStatus{Phase: resource.NodeJoined, PlanID: "p"}, false},
	} {
		err := reconcile.CheckMovePool(resource.Node{Metadata: resource.Metadata{Name: "w1"}, Spec: tc.spec, Status: tc.st}, to)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, reconcile.ErrPoolRefused)) {
			t.Errorf("%s: %v, want ok %v", tc.name, err, tc.ok)
		}
	}
}

// A join approved with a pool puts the machine there; one without, as from
// before pools, in the apps pool; and never in the control plane's.
func TestApproval_JoinPool(t *testing.T) {
	for _, tc := range []struct {
		pool, want string
		phase      resource.ApprovalPhase
	}{
		{"", resource.PoolApps, resource.ApprovalExecuted},
		{resource.PoolPlatform, resource.PoolPlatform, resource.ApprovalExecuted},
		{resource.PoolControlPlane, "", resource.ApprovalFailed},
		{"gone", "", resource.ApprovalFailed},
	} {
		f := newNodeVerbFixture(t, true)
		n := f.node("w1", resource.NodeRequested, false)
		a := f.approval(resource.ApprovalAction{Verb: resource.ApprovalVerbJoin, Target: resource.Scope{Kind: resource.KindNode, ID: n.Metadata.ID},
			Role: resource.NodeRoleWorker, Address: "10.0.0.2", Pool: tc.pool}, resource.ApprovalApproved, 0, time.Time{})
		var again reconcile.RequeueAfter
		if err := f.reconcile(a); err != nil && !errors.As(err, &again) {
			t.Fatal(err)
		}
		got, _ := f.ns.Nodes.Get(context.Background(), n.Metadata.ID)
		if p := f.getApproval(a).Status.Phase; got.Spec.Pool != tc.want || p != tc.phase {
			t.Errorf("%q: in %q, approval %s; want %q, %s", tc.pool, got.Spec.Pool, p, tc.want, tc.phase)
		}
	}
}

// The machine's own request names the recommended pool. When a person lets
// it into another one, the first request is settled, and the machine isn't
// turned away by it.
func TestNodeJoin_AnotherPoolSettlesTheFirstRequest(t *testing.T) {
	f := newJoinFixture(t)
	f.adoptPrimary()
	n := f.reconcile(f.redeem("w1", machineReport("w1", "10.0.0.2"), 8<<30))
	filed := f.onlyApproval(n)
	if filed.Spec.Action.Pool != resource.PoolApps || n.Status.Recommendation.Pool != resource.PoolApps {
		t.Fatalf("recommended %q, asked for %q", n.Status.Recommendation.Pool, filed.Spec.Action.Pool)
	}
	other := filed
	other.Metadata = resource.Metadata{Name: "join w1"}
	other.Spec.Action.Pool = resource.PoolPlatform
	other, err := f.approvals.Create(context.Background(), other)
	if err != nil {
		t.Fatal(err)
	}
	f.decide(other, resource.ApprovalApproved)
	n = f.reconcile(n)
	if n.Spec.Pool != resource.PoolPlatform || n.Status.Phase != resource.NodeJoining {
		t.Errorf("in %q, %s", n.Spec.Pool, n.Status.Phase)
	}
	got, err := f.approvals.Get(context.Background(), filed.Metadata.ID)
	if err != nil || got.Status.Phase != resource.ApprovalExpired || !got.Status.Settled {
		t.Errorf("the first request is %s, settled %v, %v", got.Status.Phase, got.Status.Settled, err)
	}
}
