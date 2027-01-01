package reconcile_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// newPromoteFixture is a cluster of a primary and three joined workers,
// with no machine asking to join (spec 041 T008's Verify).
func newPromoteFixture(t *testing.T) *planFixture {
	t.Helper()
	f := newPlanFixture(t)
	join := func(n resource.Node) resource.Node {
		n = f.reconcile(n)
		f.decide(f.onlyApproval(n), resource.ApprovalApproved)
		f.reconcile(n)
		f.agent(f.primary, f.outcome)
		f.reconcile(n)
		f.agent(n, f.outcome)
		if n = f.reconcile(n); n.Status.Phase != resource.NodeJoined {
			t.Fatalf("%s didn't join: %s", n.Metadata.Name, n.Status.Phase)
		}
		return n
	}
	f.w3 = join(f.w3)
	join(f.redeem("w-4", machineReport("w-4", "10.0.0.4"), 8<<30))
	f.beat()
	return f
}

// proposed is the only plan waiting for a person, with its approval.
func (f *planFixture) proposed() (resource.TopologyPlan, resource.Approval) {
	f.t.Helper()
	f.beat()
	f.propose()
	var out []resource.TopologyPlan
	for _, p := range f.plans() {
		if p.Status.Phase == resource.PlanProposed {
			out = append(out, p)
		}
	}
	if len(out) != 1 {
		f.t.Fatalf("%d plans proposed: %+v", len(out), condition2(f.node(f.primary).Status.Conditions, resource.NodeConditionControlPlanePlan))
	}
	return out[0], f.onlyApproval(resource.Node{Metadata: resource.Metadata{ID: out[0].Metadata.ID}})
}

func (f *planFixture) members() (out []string) {
	for _, m := range f.cluster.machines {
		if m.DatastoreMember {
			out = append(out, m.Name)
		}
	}
	slices.Sort(out)
	return out
}

func (f *planFixture) promoted(p resource.TopologyPlan) (out []resource.Node) {
	for _, s := range p.Spec.Steps {
		if s.Action == resource.PlanPromote {
			out = append(out, f.node(resource.Node{Metadata: resource.Metadata{ID: s.NodeID}}))
		}
	}
	return out
}

func (f *planFixture) wantThreeMembers(p resource.TopologyPlan) {
	f.t.Helper()
	if p.Status.Phase != resource.PlanSucceeded {
		f.t.Fatalf("plan %s: %+v", p.Status.Phase, p.Status.Steps)
	}
	if got := f.members(); len(got) != 3 || len(f.cluster.machines) != 4 {
		f.t.Errorf("members %v of %d machines", got, len(f.cluster.machines))
	}
	all, _ := f.ns.Nodes.List(context.Background(), store.ListOptions{})
	roles := 0
	for _, n := range all {
		if n.Status.Phase != resource.NodeJoined || n.Status.PlanID != "" || !n.Spec.IsSchedulable() {
			f.t.Errorf("%s: %s, plan %q, schedulable %t", n.Metadata.Name, n.Status.Phase, n.Status.PlanID, n.Spec.IsSchedulable())
		}
		if n.Spec.Role == resource.NodeRoleControlPlane {
			roles++
		}
	}
	if roles != 3 {
		f.t.Errorf("%d control-plane Nodes", roles)
	}
	f.beat()
	f.propose()
	for _, q := range f.plans() {
		if q.Status.Phase == resource.PlanProposed {
			f.t.Errorf("proposed after three members: %s", q.Metadata.Name)
		}
	}
}

// T008's Verify at unit level: four joined machines, one Approval, three
// members. serendipd restarts before every pass, so nothing may rest on
// what a process remembers; and every operation runs once.
func TestPromotion_OneApprovalMakesThreeMembers(t *testing.T) {
	f := newPromoteFixture(t)
	p, a := f.proposed()
	if !strings.HasPrefix(p.Metadata.Name, "ha: promote w-") || a.Status.Preview.Steps != 9 ||
		!strings.Contains(a.Status.Preview.Consequence, "Only the Kubernetes control plane") {
		t.Fatalf("plan %q, preview %+v", p.Metadata.Name, a.Status.Preview)
	}
	if got := f.drivePassOnly(p.Metadata.ID); got.Status.Phase != resource.PlanProposed {
		t.Fatalf("it ran unapproved: %s", got.Status.Phase)
	}
	f.decide(a, resource.ApprovalApproved)
	second := f.promoted(p)[1]
	for range 120 {
		f.restartPlanner()
		if p = f.drivePassOnly(p.Metadata.ID); p.Status.Phase == resource.PlanSucceeded || p.Status.Phase == resource.PlanFailed {
			break
		}
		m, _ := f.machine(second.Metadata.Name)
		if len(f.members()) == 2 && !m.ControlPlane && !m.Unschedulable && f.node(second).Status.Phase == resource.NodeJoined {
			t.Fatalf("two members, and %s wasn't emptied before", second.Metadata.Name)
		}
		all, _ := f.ns.Nodes.List(context.Background(), store.ListOptions{})
		for _, n := range all {
			f.agent(n, f.outcome)
		}
		f.beat()
	}
	f.wantThreeMembers(p)
	for _, n := range f.promoted(p) {
		var types []string
		for _, op := range f.ops(n) {
			if op.Spec.PlanID == p.Metadata.ID && op.Spec.Type != resource.OpRestartCluster {
				types = append(types, string(op.Spec.Type))
			}
		}
		if !slices.Equal(types, []string{"leave", "joinServer"}) {
			t.Errorf("%s's operations %v", n.Metadata.Name, types)
		}
	}
	// What's reported is the control plane's, and nothing more.
	all, _ := f.ns.Nodes.List(context.Background(), store.ListOptions{})
	rep := topology.Availability(topology.AvailabilityInput{Nodes: reconcile.AvailabilityNodes(all), Changing: reconcile.ChangingMembers(all)})
	if rep.Layers[0].FaultTolerance != 1 || rep.Environment == resource.AvailabilityHA || rep.Layers[1].Level == resource.AvailabilityHA {
		t.Errorf("availability %+v", rep)
	}
}

// Every way a promotion stops leaves a state the next plan goes on from,
// after one more Approval.
func TestPromotion_GoesOnAfterAStop(t *testing.T) {
	fails := func(op resource.NodeOperationType) func(*planFixture, resource.Node) {
		return func(f *planFixture, _ resource.Node) { f.fail[op] = "the script exited 1" }
	}
	for _, tc := range []struct {
		name string
		at   int // the promotion that stops: 0 or 1
		stop func(f *planFixture, n resource.Node)
		// left is what the machine turns out to be once the plan stopped.
		left func(f *planFixture, n resource.Node)
		// drops: its cluster record is deleted before it leaves, and ops
		// are the next plan's operations on it.
		ops  []string
		role string
	}{
		{"first, its worker install wouldn't go", 0, fails(resource.OpLeave), nil, []string{"leave", "joinServer"}, "worker"},
		{"first, its join failed", 0, fails(resource.OpJoinServer), nil, []string{"leave", "joinServer"}, "controlPlane"},
		{"second, its worker install wouldn't go", 1, fails(resource.OpLeave), nil, []string{"leave", "joinServer"}, "worker"},
		{"second, its join failed", 1, fails(resource.OpJoinServer), nil, []string{"leave", "joinServer"}, "controlPlane"},
		{"second, a Ready member after all", 1, fails(resource.OpJoinServer), func(f *planFixture, n resource.Node) { f.becomesMember(n, true) }, nil, ""},
		{"second, a member that never gets Ready", 1, fails(resource.OpJoinServer), func(f *planFixture, n resource.Node) { f.becomesMember(n, false) },
			[]string{"leave", "joinServer"}, "controlPlane"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPromoteFixture(t)
			p, a := f.proposed()
			f.decide(a, resource.ApprovalApproved)
			n := f.promoted(p)[tc.at]
			for range 120 { // up to the promotion that stops
				p = f.drivePassOnly(p.Metadata.ID)
				if s := p.Spec.Steps[max(p.Status.Current, 1)-1]; s.Action == resource.PlanPromote && s.NodeID == n.Metadata.ID {
					break
				}
				all, _ := f.ns.Nodes.List(context.Background(), store.ListOptions{})
				for _, n := range all {
					f.agent(n, f.outcome)
				}
				f.beat()
			}
			tc.stop(f, n)
			f.tick = time.Minute
			if p = f.drive(p.Metadata.ID); p.Status.Phase != resource.PlanFailed || p.Spec.Steps[p.Status.Current-1].NodeID != n.Metadata.ID {
				t.Fatalf("plan %s at %d: %+v", p.Status.Phase, p.Status.Current, p.Status.Steps)
			}
			if got := f.node(n); got.Status.Phase != resource.NodeFailed || !strings.Contains(p.Status.ClusterState, "goes on from here") {
				t.Fatalf("%s is %s; %q", n.Metadata.Name, got.Status.Phase, p.Status.ClusterState)
			}
			if got := len(f.members()); got != tc.at+1 {
				t.Fatalf("%d members after the stop", got)
			}
			if tc.left != nil {
				tc.left(f, n)
			}
			clear(f.fail)
			all, _ := f.ns.Nodes.List(context.Background(), store.ListOptions{})
			if got := reconcile.ChangingMembers(all); !slices.Equal(got, []string{n.Metadata.Name}) {
				t.Errorf("changing %v, want %s", got, n.Metadata.Name)
			}

			next, na := f.proposed2(resource.PlanGoalHA)
			if first := f.promoted(next)[0]; first.Metadata.ID != n.Metadata.ID || next.Spec.Steps[0].Action != resource.PlanBackupDatastore {
				t.Fatalf("the next plan: %+v", next.Spec.Steps)
			}
			if !strings.Contains(na.Status.Preview.Consequence, "exited 1") {
				t.Errorf("its approval doesn't say why the last stopped: %q", na.Status.Preview.Consequence)
			}
			f.decide(na, resource.ApprovalApproved)
			next = f.drive(next.Metadata.ID)
			f.wantThreeMembers(next)
			var types []string
			for _, op := range f.ops(n) {
				if op.Spec.PlanID != next.Metadata.ID {
					continue
				}
				types = append(types, string(op.Spec.Type))
				if op.Spec.Type == resource.OpLeave && op.Spec.Params["role"] != tc.role {
					t.Errorf("it leaves as %s, want %s", op.Spec.Params["role"], tc.role)
				}
			}
			if !slices.Equal(types, tc.ops) {
				t.Errorf("operations %v, want %v", types, tc.ops)
			}
		})
	}
}

// proposed2 is the plan with a goal that waits for a person, where others
// may wait beside it (the way back to one member).
func (f *planFixture) proposed2(g resource.PlanGoal) (resource.TopologyPlan, resource.Approval) {
	f.t.Helper()
	f.beat()
	f.propose()
	for _, p := range f.plansOf(g) {
		if p.Status.Phase == resource.PlanProposed {
			return p, f.onlyApproval(resource.Node{Metadata: resource.Metadata{ID: p.Metadata.ID}})
		}
	}
	f.t.Fatalf("no %s plan: %+v", g, condition2(f.node(f.primary).Status.Conditions, resource.NodeConditionControlPlanePlan))
	return resource.TopologyPlan{}, resource.Approval{}
}

// becomesMember has the cluster show n as a member, as a join whose agent
// gave up may still do.
func (f *planFixture) becomesMember(n resource.Node, ready bool) {
	f.cluster.machines = slices.DeleteFunc(f.cluster.machines, func(m reconcile.ClusterNode) bool { return m.Name == n.Metadata.Name })
	f.cluster.machines = append(f.cluster.machines, reconcile.ClusterNode{Name: n.Metadata.Name, UID: "u-late", Ready: ready, ControlPlane: true, DatastoreMember: true,
		Version: joinVersion, Addresses: []string{f.node(n).Spec.Address}})
	f.setNode(f.primary, func(p *resource.Node) {
		p.Status.Membership = &resource.NodeMembership{Member: true, ActivePeers: len(f.members()) - 1, HasLeader: true}
	})
}

// A volume's only copy keeps its machine out of the plan; one that appears
// after the approval, used by no pod, stops the step before anything is
// taken from the machine.
func TestPromotion_KeepsVolumes(t *testing.T) {
	f := newPromoteFixture(t)
	p, _ := f.proposed()
	victim := f.promoted(p)[0]
	f.volumes[victim.Metadata.ID] = []string{"pv-1"}
	p2, a := f.proposed()
	if slices.ContainsFunc(f.promoted(p2), func(n resource.Node) bool { return n.Metadata.ID == victim.Metadata.ID }) || f.plan(p.Metadata.ID).Status.Phase != resource.PlanSuperseded {
		t.Fatalf("the new plan promotes the machine with files: %+v", p2.Spec.Steps)
	}
	if why := p2.Spec.Steps[6].Why; !strings.Contains(why, victim.Metadata.Name+" has the only copy of files") {
		t.Errorf("it isn't said: %q", why)
	}
	f.decide(a, resource.ApprovalApproved)
	first, second := f.promoted(p2)[0], f.promoted(p2)[1]
	f.volumes[second.Metadata.ID] = []string{"pv-2"}
	p2 = f.drive(p2.Metadata.ID)
	if p2.Status.Phase != resource.PlanFailed || p2.Spec.Steps[p2.Status.Current-1].Action != resource.PlanDrain || !f.node(second).Spec.IsSchedulable() ||
		len(f.members()) != 1 {
		t.Fatalf("plan %s at %d, members %v: %+v", p2.Status.Phase, p2.Status.Current, f.members(), p2.Status.Steps)
	}
	for _, n := range []resource.Node{first, second} {
		if slices.ContainsFunc(f.ops(n), func(op resource.NodeOperation) bool { return op.Spec.Type == resource.OpLeave }) {
			t.Errorf("%s was asked to leave", n.Metadata.Name)
		}
	}
	// Two of three hold files: no plan, and the primary says why.
	f.beat()
	f.propose()
	c := condition2(f.node(f.primary).Status.Conditions, resource.NodeConditionControlPlanePlan)
	if c.Status != resource.ConditionFalse || !strings.Contains(c.Message, second.Metadata.Name) {
		t.Errorf("condition %+v", c)
	}
	v := f.node(f.primary).Metadata.ResourceVersion
	f.propose()
	if got := f.node(f.primary).Metadata.ResourceVersion; got != v {
		t.Error("the same condition was written again")
	}
	clear(f.volumes)
	f.propose()
	if c := condition2(f.node(f.primary).Status.Conditions, resource.NodeConditionControlPlanePlan); c.Type != "" {
		t.Errorf("still %+v", c)
	}
}

// Without its majority's every member, nothing more is taken out.
func TestPromotion_WaitsForEveryMember(t *testing.T) {
	f := newPromoteFixture(t)
	p, a := f.proposed()
	f.decide(a, resource.ApprovalApproved)
	first, second := f.promoted(p)[0], f.promoted(p)[1]
	for range 120 {
		if p = f.drivePassOnly(p.Metadata.ID); p.Status.Current == 8 {
			break
		}
		all, _ := f.ns.Nodes.List(context.Background(), store.ListOptions{})
		for _, n := range all {
			f.agent(n, f.outcome)
		}
		f.beat()
	}
	for i := range f.cluster.machines {
		if f.cluster.machines[i].Name == first.Metadata.Name {
			f.cluster.machines[i].Ready = false
		}
	}
	f.tick = time.Minute
	p = f.drive(p.Metadata.ID)
	if msg := p.Status.Steps[7].Message; p.Status.Phase != resource.PlanFailed || !strings.Contains(msg, fmt.Sprintf("member %s isn't Ready", first.Metadata.Name)) {
		t.Fatalf("plan %s: %q", p.Status.Phase, msg)
	}
	if n := f.node(second); n.Status.Phase != resource.NodeJoined || slices.ContainsFunc(f.ops(n), func(op resource.NodeOperation) bool { return op.Spec.Type == resource.OpLeave }) {
		t.Errorf("%s was taken out: %s", second.Metadata.Name, n.Status.Phase)
	}
}

// A lost plan write after a promotion isn't a failure.
func TestPromotion_LostWrite(t *testing.T) {
	f := newPromoteFixture(t)
	p, a := f.proposed()
	f.decide(a, resource.ApprovalApproved)
	p = f.drive(p.Metadata.ID)
	p.Status.Phase, p.Status.Current, p.Status.Steps = resource.PlanRunning, 8, p.Status.Steps[:8]
	p.Status.Steps[7].Phase, p.Status.Steps[7].FinishedAt = resource.StepRunning, time.Time{}
	if _, err := f.ns.Plans.Update(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	ops := len(f.ops(f.promoted(p)[1]))
	p = f.drive(p.Metadata.ID)
	f.wantThreeMembers(p)
	if got := len(f.ops(f.promoted(p)[1])); got != ops {
		t.Errorf("%d operations, were %d", got, ops)
	}
}

// With a member lost for good and a worker to spare, both ways to an odd
// count are offered; applying one drops the other.
func TestPromotion_OfferedBesideTheWayDown(t *testing.T) {
	f := newPromoteFixture(t)
	p, a := f.proposed()
	f.decide(a, resource.ApprovalApproved)
	p = f.drive(p.Metadata.ID)
	lost := f.promoted(p)[0]
	f.ask(lost, resource.ApprovalVerbRemove)
	for range 8 {
		f.reconcile(lost)
		f.agent(lost, f.outcome)
	}
	if got := f.node(lost); got.Status.Phase != resource.NodeRemoved {
		t.Fatalf("%s is %s", got.Metadata.Name, got.Status.Phase)
	}
	f.setNode(f.primary, func(n *resource.Node) { n.Status.Membership.ActivePeers = 1 })
	up, ua := f.proposed2(resource.PlanGoalHA)
	down, da := f.proposed2(resource.PlanGoalOddMembers)
	f.decide(ua, resource.ApprovalApproved)
	if up = f.drive(up.Metadata.ID); up.Status.Phase != resource.PlanSucceeded || len(f.members()) != 3 {
		t.Fatalf("plan %s, members %v: %+v", up.Status.Phase, f.members(), up.Status.Steps)
	}
	f.beat()
	f.propose()
	if got := f.plan(down.Metadata.ID).Status.Phase; got != resource.PlanSuperseded {
		t.Errorf("the way down is %s", got)
	}
	if got, err := f.approvals.Get(f.ctx, da.Metadata.ID); err != nil || got.Status.Phase != resource.ApprovalExpired {
		t.Errorf("its approval is %s %v", got.Status.Phase, err)
	}
}

// Reads that fail aren't an answer: nothing is proposed or dropped.
func TestPromotion_UnreadVolumesChangeNothing(t *testing.T) {
	f := newPromoteFixture(t)
	p, _ := f.proposed()
	f.volumeErr = errors.New("the cluster's API timed out")
	if err := f.tr.Reconcile(f.ctx, reconcile.PlannerRef); err == nil {
		t.Error("the planner answered without reading the volumes")
	}
	if got := f.plan(p.Metadata.ID).Status.Phase; got != resource.PlanProposed {
		t.Errorf("the plan is %s", got)
	}
}

// stopAt applies the proposed plan and has the promotion of its first or
// second machine stop at op.
func (f *planFixture) stopAt(i int, op resource.NodeOperationType) (resource.TopologyPlan, resource.Node) {
	f.t.Helper()
	p, a := f.proposed()
	f.decide(a, resource.ApprovalApproved)
	n := f.promoted(p)[i]
	for range 120 {
		p = f.drivePassOnly(p.Metadata.ID)
		if s := p.Spec.Steps[max(p.Status.Current, 1)-1]; s.Action == resource.PlanPromote && s.NodeID == n.Metadata.ID {
			break
		}
		f.agents()
	}
	f.fail[op] = "the script exited 1"
	f.tick = time.Minute
	if p = f.drive(p.Metadata.ID); p.Status.Phase != resource.PlanFailed {
		f.t.Fatalf("plan %s: %+v", p.Status.Phase, p.Status.Steps)
	}
	clear(f.fail)
	return p, f.node(n)
}

func (f *planFixture) agents() {
	all, _ := f.ns.Nodes.List(context.Background(), store.ListOptions{})
	for _, n := range all {
		f.agent(n, f.outcome)
	}
	f.beat()
}

// A retry that stops before it reaches the machine left halfway doesn't
// forget it, nor the one emptied for it.
func TestPromotion_ARetryThatStopsEarly(t *testing.T) {
	f := newPromoteFixture(t)
	_, half := f.stopAt(0, resource.OpJoinServer)
	second := ""
	for _, op := range []resource.NodeOperationType{resource.OpBackupDatastore, resource.OpLeave} {
		p, a := f.proposed2(resource.PlanGoalHA)
		got := f.promoted(p)
		if got[0].Metadata.ID != half.Metadata.ID || (second != "" && got[1].Metadata.ID != second) {
			t.Fatalf("before %s fails: promotes %s and %s", op, got[0].Metadata.Name, got[1].Metadata.Name)
		}
		second = got[1].Metadata.ID
		f.decide(a, resource.ApprovalApproved)
		f.fail[op] = "no space left"
		if p = f.drive(p.Metadata.ID); p.Status.Phase != resource.PlanFailed {
			t.Fatalf("plan %s", p.Status.Phase)
		}
		clear(f.fail)
	}
	p, a := f.proposed2(resource.PlanGoalHA)
	f.decide(a, resource.ApprovalApproved)
	f.wantThreeMembers(f.drive(p.Metadata.ID))
}

// What a stopped plan emptied is a person's again once they cordon it, and
// no plan takes it then, nor one cordoned after the plan was made.
func TestPromotion_APersonsCordonStands(t *testing.T) {
	f := newPromoteFixture(t)
	p, _ := f.stopAt(0, resource.OpLeave)
	second := f.promoted(p)[1]
	if got := f.node(second); got.Status.EmptiedBy != p.Metadata.ID || got.Spec.IsSchedulable() {
		t.Fatalf("emptied by %q, schedulable %t", got.Status.EmptiedBy, got.Spec.IsSchedulable())
	}
	f.setNode(second, func(n *resource.Node) { n.Status.EmptiedBy = "" })
	next, _ := f.proposed2(resource.PlanGoalHA)
	if slices.ContainsFunc(f.promoted(next), func(n resource.Node) bool { return n.Metadata.ID == second.Metadata.ID }) {
		t.Error("the plan takes a machine a person cordoned")
	}

	f = newPromoteFixture(t)
	p, a := f.proposed()
	f.setNode(f.promoted(p)[1], func(n *resource.Node) { n.Spec.Schedulable = new(false) })
	f.decide(a, resource.ApprovalApproved)
	if p = f.drive(p.Metadata.ID); p.Status.Phase != resource.PlanFailed || p.Status.Current != 6 || !strings.Contains(p.Status.Steps[5].Message, "was cordoned after the plan was made") {
		t.Errorf("plan %s at %d: %+v", p.Status.Phase, p.Status.Current, p.Status.Steps)
	}
}

// A machine left halfway that has a volume's only copy by now keeps its
// installation and its record.
func TestPromotion_HalfwayKeepsVolumes(t *testing.T) {
	for _, tc := range []struct {
		name string
		op   resource.NodeOperationType
		left func(f *planFixture, n resource.Node)
	}{
		{"still a worker", resource.OpLeave, func(*planFixture, resource.Node) {}},
		{"a member that isn't Ready", resource.OpJoinServer, func(f *planFixture, n resource.Node) { f.becomesMember(n, false) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPromoteFixture(t)
			_, n := f.stopAt(1, tc.op)
			tc.left(f, n)
			f.volumes[n.Metadata.ID] = []string{"pv-late"}
			before := len(f.ops(n))
			p, a := f.proposed2(resource.PlanGoalHA)
			f.decide(a, resource.ApprovalApproved)
			p = f.drive(p.Metadata.ID)
			if msg := p.Status.Steps[p.Status.Current-1].Message; p.Status.Phase != resource.PlanFailed || !strings.Contains(msg, "only copy of files") {
				t.Errorf("plan %s: %q", p.Status.Phase, msg)
			}
			if _, ok := f.machine(n.Metadata.Name); !ok || len(f.ops(n)) != before {
				t.Errorf("in the cluster %t, %d new operations", ok, len(f.ops(n))-before)
			}
		})
	}
}

// The other way out of a stop: removing the machine. Its Node says worker
// and it holds a member's installation, which is what must go.
func TestPromotion_RemovingTheOneLeftHalfway(t *testing.T) {
	f := newPromoteFixture(t)
	_, n := f.stopAt(1, resource.OpJoinServer)
	f.fail[resource.OpLeave] = "busy"
	f.ask(n, resource.ApprovalVerbRemove)
	for range 8 {
		f.reconcile(n)
		f.agent(n, f.outcome)
	}
	if got := f.node(n); got.Status.Phase != resource.NodeFailed {
		t.Fatalf("%s is %s", n.Metadata.Name, got.Status.Phase)
	}
	clear(f.fail)
	// A removal that stopped doesn't take away the plan's way on.
	if p, _ := f.proposed2(resource.PlanGoalHA); f.promoted(p)[0].Metadata.ID != n.Metadata.ID {
		t.Error("the plan forgot the machine")
	}
	f.ask(n, resource.ApprovalVerbRemove)
	for range 8 {
		f.reconcile(n)
		f.agent(n, f.outcome)
	}
	if got := f.node(n); got.Status.Phase != resource.NodeRemoved {
		t.Fatalf("%s is %s: %+v", n.Metadata.Name, got.Status.Phase, condition2(got.Status.Conditions, resource.NodeConditionRemoved))
	}
	ops := f.ops(n)
	if role := ops[len(ops)-1].Spec.Params["role"]; role != string(resource.NodeRoleControlPlane) {
		t.Errorf("it left as %s", role)
	}
}

// The plan counts on every machine it names: none is drained or removed
// under it.
func TestPromotion_ClaimsItsMachines(t *testing.T) {
	f := newPromoteFixture(t)
	p, a := f.proposed()
	f.decide(a, resource.ApprovalApproved)
	p = f.drivePassOnly(p.Metadata.ID)
	n := f.promoted(p)[1]
	for _, v := range []resource.ApprovalVerb{resource.ApprovalVerbDrain, resource.ApprovalVerbRemove} {
		if got := f.tryAsk(n, v); got.Status.Phase == resource.ApprovalExecuted || f.node(n).Spec.Remove || f.node(n).Spec.Drain {
			t.Errorf("%s during the plan is %s", v, got.Status.Phase)
		}
	}
	f.wantThreeMembers(f.drive(p.Metadata.ID))
}

// A machine that's away for a while costs the plan nothing, and a rejected
// one isn't asked again when it's back.
func TestPromotion_AMachineAwayForAWhile(t *testing.T) {
	for _, to := range []resource.ApprovalPhase{resource.ApprovalPending, resource.ApprovalRejected} {
		f := newPromoteFixture(t)
		p, a := f.proposed()
		if to == resource.ApprovalRejected {
			f.decide(a, to)
		}
		away := f.promoted(p)[0]
		f.setNode(away, func(n *resource.Node) {
			for i := range n.Status.Conditions {
				if n.Status.Conditions[i].Type == resource.NodeConditionHealthy {
					n.Status.Conditions[i].Status = resource.ConditionFalse
				}
			}
		})
		f.propose()
		if c := condition2(f.node(f.primary).Status.Conditions, resource.NodeConditionControlPlanePlan); !strings.Contains(c.Message, "unhealthy") {
			t.Errorf("not said: %+v", c)
		}
		again, b := f.proposed()
		if again.Metadata.ID != p.Metadata.ID || b.Metadata.ID != a.Metadata.ID || b.Status.Phase != to {
			t.Errorf("plan %s (was %s), approval %s %s", again.Metadata.ID, p.Metadata.ID, b.Metadata.ID, b.Status.Phase)
		}
	}
}

// A removal of the halfway machine that stops at its drain, when it runs as
// a Ready worker again, leaves it unfinished, not a joined worker.
func TestPromotion_ARemovalThatStopsAtItsDrain(t *testing.T) {
	f := newPromoteFixture(t)
	_, n := f.stopAt(0, resource.OpLeave)
	f.cluster.evictLeft = []reconcile.PodRef{{Namespace: "shop", Name: "stuck", Reason: "its budget"}}
	f.ask(n, resource.ApprovalVerbRemove)
	for range 30 {
		f.reconcile(n)
		f.now = f.now.Add(time.Minute)
		f.beat()
	}
	got := f.node(n)
	if got.Status.Phase != resource.NodeFailed || got.Spec.Remove || !slices.Equal(reconcile.ChangingMembers([]resource.Node{got}), []string{n.Metadata.Name}) {
		t.Errorf("%s is %s: %+v", n.Metadata.Name, got.Status.Phase, got.Status.Conditions)
	}
}

// A replicated volume whose other copy is being made again is waited for.
func TestPromotion_WaitsForAnotherCopy(t *testing.T) {
	f := newPromoteFixture(t)
	p, a := f.proposed()
	f.decide(a, resource.ApprovalApproved)
	n := f.promoted(p)[1]
	f.volumes[n.Metadata.ID], f.copied = []string{"pv-copies"}, true
	for range 40 {
		p = f.drivePassOnly(p.Metadata.ID)
		f.agents()
	}
	if p.Status.Phase != resource.PlanRunning || p.Status.Current != 6 || !strings.Contains(p.Status.Steps[5].Message, "copy is waited for") {
		t.Fatalf("plan %s at %d: %+v", p.Status.Phase, p.Status.Current, p.Status.Steps)
	}
	clear(f.volumes)
	f.wantThreeMembers(f.drive(p.Metadata.ID))
}
