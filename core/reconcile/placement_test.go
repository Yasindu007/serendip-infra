package reconcile_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// fakePools is a cluster's machines, rules and work in memory.
type fakePools struct {
	machines map[string]topology.MachineSetup
	volumes  map[string][]string
	work     []reconcile.PlacedWork
	rules    reconcile.PlacementRules
	strict   bool
	left     []reconcile.PodRef
	ready    map[string]reconcile.MachineReady
	refuses  map[string]string
	rollouts map[string]reconcile.AppRollout
	err      error // from EnsureRules
	setErr   error // from SetMachine
	calls    []string
}

func (f *fakePools) ReadPlacement(context.Context) (reconcile.PlacementInCluster, error) {
	f.calls = append(f.calls, "read")
	out := reconcile.PlacementInCluster{Volumes: f.volumes, Work: f.work, Ready: f.ready, Refuses: f.refuses}
	for _, m := range f.machines {
		out.Machines = append(out.Machines, m)
	}
	return out, nil
}

func (f *fakePools) Rules(_ context.Context, strict bool) (reconcile.PlacementRules, error) {
	if f.rules == reconcile.RulesInPlace && strict != f.strict {
		return reconcile.RulesChanged, nil
	}
	return f.rules, nil
}

func (f *fakePools) EnsureRules(_ context.Context, strict bool) error {
	f.calls = append(f.calls, "rules")
	if f.err != nil {
		return f.err
	}
	f.rules, f.strict = reconcile.RulesInPlace, strict
	return nil
}

func (f *fakePools) RemoveRules(context.Context) error {
	f.calls = append(f.calls, "remove")
	f.rules = reconcile.RulesMissing
	return nil
}

func (f *fakePools) SetMachine(_ context.Context, m topology.MachineSetup) (bool, error) {
	f.calls = append(f.calls, "set "+m.Name)
	if f.setErr != nil {
		return false, f.setErr
	}
	f.machines[m.Name] = m
	return true, nil
}

func (f *fakePools) EvictOthers(_ context.Context, machine string, pools []string) ([]reconcile.PodRef, error) {
	f.calls = append(f.calls, "evict "+machine+" but "+strings.Join(pools, ","))
	return f.left, nil
}

func (f *fakePools) Rollout(_ context.Context, ns, app string) (reconcile.AppRollout, error) {
	ro, ok := f.rollouts[ns+"/"+app]
	if !ok {
		return ro, reconcile.ErrNotInCluster
	}
	return ro, nil
}

func (f *fakePools) Restart(_ context.Context, ns, app, marker string) (string, error) {
	f.calls = append(f.calls, "restart "+ns+"/"+app+" "+marker)
	ro := f.rollouts[ns+"/"+app]
	ro.Marker, ro.Done = marker, false
	f.rollouts[ns+"/"+app] = ro
	return ro.Version, nil
}

type placementFixture struct {
	t   *testing.T
	ns  sqlite.NodeStores
	c   *fakePools
	r   *reconcile.PlacementReconciler
	now time.Time
}

// newPlacementFixture is a cluster with machines m1 (the primary) and, by
// pool, workers w-<pool>.
func newPlacementFixture(t *testing.T, workers ...string) *placementFixture {
	t.Helper()
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "placement.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlite.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	f := &placementFixture{t: t, ns: sqlite.NewNodeStores(db, nil), now: time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC),
		c: &fakePools{machines: map[string]topology.MachineSetup{}, volumes: map[string][]string{}, rules: reconcile.RulesMissing}}
	f.machine("m1", resource.NodeRoleControlPlane, "", true)
	for _, p := range workers {
		f.machine("w-"+strings.TrimPrefix(p, "pool-"), resource.NodeRoleWorker, p, false)
	}
	f.r = reconcile.NewPlacementReconciler(f.ns.Pools, f.ns.Nodes, f.c).WithClock(func() time.Time { return f.now })
	return f
}

func (f *placementFixture) machine(name string, role resource.NodeRole, pool string, primary bool) {
	f.t.Helper()
	if _, err := f.ns.Nodes.Create(context.Background(), resource.Node{Metadata: resource.Metadata{Name: name},
		Spec: resource.NodeSpec{Role: role, Pool: pool},
		Status: resource.NodeStatus{Phase: resource.NodeJoined, Primary: primary, ClusterName: name,
			Ready: string(resource.ConditionTrue)}}); err != nil {
		f.t.Fatal(err)
	}
	f.c.machines[name] = topology.MachineSetup{Name: name}
}

func (f *placementFixture) pass() error {
	f.t.Helper()
	f.c.calls = nil
	err := f.r.Reconcile(context.Background(), reconcile.PlacementRef)
	var again reconcile.RequeueAfter
	if err != nil && !errors.As(err, &again) {
		f.t.Fatal(err)
	}
	return err
}

func (f *placementFixture) pool(id string) resource.NodePool {
	f.t.Helper()
	p, err := f.ns.Pools.Get(context.Background(), id)
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *placementFixture) node(name string) resource.Node {
	f.t.Helper()
	all, err := f.ns.Nodes.List(context.Background(), store.ListOptions{})
	if err != nil {
		f.t.Fatal(err)
	}
	for _, n := range all {
		if n.Metadata.Name == name {
			return n
		}
	}
	f.t.Fatalf("no node %s", name)
	return resource.Node{}
}

func (f *placementFixture) update(name string, change func(*resource.Node)) {
	f.t.Helper()
	n := f.node(name)
	change(&n)
	if _, err := f.ns.Nodes.Update(context.Background(), n); err != nil {
		f.t.Fatal(err)
	}
}

// Criterion 10: one machine's cluster is never called.
func TestPlacement_OneMachineTouchesNothing(t *testing.T) {
	f := newPlacementFixture(t)
	f.pass()
	f.pass()
	if len(f.c.calls) != 0 {
		t.Errorf("calls %v, want none", f.c.calls)
	}
	if got := f.node("m1").Status.Pool; got != resource.PoolControlPlane {
		t.Errorf("m1's pool %q", got)
	}
}

func TestPlacement_SetsUpAndSettles(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.pass()
	apps := f.pool(resource.PoolApps)
	if apps.Status.Rules != string(reconcile.RulesInPlace) || apps.Status.PlacedSince == nil || apps.Status.Machines != 1 || apps.Status.On != 1 {
		t.Errorf("apps status %+v", apps.Status)
	}
	if got := f.c.machines["m1"].Taint; got != topology.TaintControlPlane {
		t.Errorf("m1's taint %v", got)
	}
	if got := f.node("w-apps").Status.Pool; got != resource.PoolApps {
		t.Errorf("w-apps' pool %q", got)
	}
	// Nothing changed: only reads, and no write to the store.
	f.now = f.now.Add(time.Minute)
	f.pass()
	if !reflect.DeepEqual(f.c.calls, []string{"read"}) {
		t.Errorf("a second pass did %v", f.c.calls)
	}
	if again := f.pool(resource.PoolApps); again.Metadata.ResourceVersion != apps.Metadata.ResourceVersion {
		t.Error("a second pass wrote the pool")
	}
}

func TestPlacement_LendsAndTakesBack(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.pass()
	f.update("w-apps", func(n *resource.Node) { n.Status.Ready = string(resource.ConditionFalse) })
	f.pass()
	lender := f.node("w-platform").Metadata.ID
	if got := f.pool(resource.PoolApps).Status; !reflect.DeepEqual(got.Lenders, []string{lender}) || got.Waits != "" || got.On != 0 {
		t.Errorf("status while borrowing %+v", got)
	}
	// Work with files doesn't borrow, and says why.
	f.c.work = []reconcile.PlacedWork{{Namespace: "a", Name: "db", Pool: "apps", Volume: true, Waiting: "0/3 nodes", Created: f.now.Add(-2 * time.Minute)},
		{Namespace: "a", Name: "new", Pool: "apps", Waiting: "0/3 nodes", Created: f.now}}
	f.pass()
	if w := f.pool(resource.PoolApps).Status.Waiting; len(w) != 1 || w[0].Name != "a/db" || !strings.Contains(w[0].Message, "own disk") {
		t.Errorf("waiting %+v", w)
	}
	f.c.work = []reconcile.PlacedWork{{Namespace: "a", Name: "web", Pool: "apps", Machine: "w-platform", Placed: true, Prioritized: true, Created: f.now}}
	f.update("w-apps", func(n *resource.Node) { n.Status.Ready = string(resource.ConditionTrue) })
	f.pass()
	got := f.pool(resource.PoolApps).Status
	if len(got.Lenders) != 0 || len(got.Outside) != 1 || got.Outside[0].Reason != resource.PoolWorkBorrowed {
		t.Errorf("status after %+v", got)
	}
}

// A machine that refuses work by a mark Serendip didn't set is no room: its
// pool borrows, it lends to nobody, and the pool says why (RP-395).
func TestPlacement_MachineRefusesWork(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.c.refuses = map[string]string{"w-apps": "example.com/broken=disk"}
	f.pass()
	lender := f.node("w-platform").Metadata.ID
	if got := f.pool(resource.PoolApps).Status; !reflect.DeepEqual(got.Lenders, []string{lender}) || got.On != 0 {
		t.Errorf("status %+v", got)
	}
	if got := f.node("w-apps").Status.Placement; got == nil || got.Refuses != "example.com/broken=disk" {
		t.Errorf("the machine's record %+v", got)
	}
	f.c.refuses["w-platform"] = "example.com/also"
	f.pass()
	if got := f.pool(resource.PoolApps).Status; len(got.Lenders) != 0 || !strings.Contains(got.Waits, "w-apps is on, but its mark example.com/broken=disk") {
		t.Errorf("with no lender %+v", got)
	}
	f.c.refuses = nil
	f.pass()
	if got := f.pool(resource.PoolApps).Status; got.On != 1 || got.Waits != "" || f.node("w-apps").Status.Placement.Refuses != "" {
		t.Errorf("after %+v", got)
	}
}

// Rules somebody removed are put back, and what started meanwhile is named
// and, after a while, needs attention.
func TestPlacement_RulesRemoved(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.pass()
	f.now = f.now.Add(time.Hour)
	f.c.rules = reconcile.RulesMissing
	f.c.work = []reconcile.PlacedWork{
		{Namespace: "p", Name: "svc", Pool: "platform", Machine: "w-apps", Created: f.now},
		{Namespace: "a", Name: "web", Pool: "apps", Machine: "w-apps", Created: f.now},
		{Namespace: "a", Name: "old", Pool: "apps", Machine: "w-platform", Created: f.now.Add(-2 * time.Hour)},
	}
	before := f.pool(resource.PoolApps).Metadata.ResourceVersion
	f.pass()
	apps := f.pool(resource.PoolApps)
	if f.c.rules != reconcile.RulesInPlace || apps.Status.Rules != string(reconcile.RulesInPlace) {
		t.Errorf("rules %s, status %s", f.c.rules, apps.Status.Rules)
	}
	if apps.Metadata.ResourceVersion < before+2 {
		t.Error("the gap has no entry of its own")
	}
	if o := apps.Status.Outside; len(o) != 2 || o[0].Reason != resource.PoolWorkNoPriority || o[1].Reason != resource.PoolWorkEarlier {
		t.Errorf("apps outside %+v", o)
	}
	platform := f.pool(resource.PoolPlatform)
	if o := platform.Status.Outside; len(o) != 1 || o[0].Reason != resource.PoolWorkUnplaced || o[0].Node != "w-apps" {
		t.Errorf("platform outside %+v", o)
	}
	pools := []resource.NodePool{apps, platform}
	if n := reconcile.PlacementAttention(pools, f.now.Add(9*time.Minute)); n != 0 {
		t.Errorf("attention before 10 minutes: %d", n)
	}
	if n := reconcile.PlacementAttention(pools, f.now.Add(10*time.Minute)); n != 2 {
		t.Errorf("attention after 10 minutes: %d, want 2", n)
	}
	if rd, ok := reconcile.PlacementReadiness(pools); !ok || rd.Ready || !strings.HasPrefix(rd.Message, "2 running copies") {
		t.Errorf("readiness %+v, %v", rd, ok)
	}
}

func TestPlacement_RulesRefused(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.c.err = reconcile.ErrProtectionNotAllowed
	if err := f.r.Reconcile(context.Background(), reconcile.PlacementRef); !errors.Is(err, reconcile.ErrProtectionNotAllowed) {
		t.Fatalf("err %v", err)
	}
	pools := []resource.NodePool{f.pool(resource.PoolApps)}
	if c := pools[0].Status.Conditions; len(c) != 1 || c[0].Reason != reconcile.ReasonRulesNotAllowed {
		t.Errorf("conditions %+v", c)
	}
	if n := reconcile.PlacementAttention(pools, f.now.Add(10*time.Minute)); n != 1 {
		t.Errorf("attention %d, want 1", n)
	}
}

// A cluster that can't have such rules keeps the control plane's machine
// open, and nobody is alerted.
func TestPlacement_RulesNotAvailable(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.c.rules = reconcile.RulesNotAvailable
	f.pass()
	if got := f.c.machines["m1"].Taint; got != topology.TaintNone {
		t.Errorf("m1's taint %v", got)
	}
	pools := []resource.NodePool{f.pool(resource.PoolApps)}
	if n := reconcile.PlacementAttention(pools, f.now.Add(time.Hour)); n != 0 {
		t.Errorf("attention %d", n)
	}
	if rd, ok := reconcile.PlacementReadiness(pools); !ok || rd.Ready || rd.Reason != reconcile.ReasonRulesNotAvailable {
		t.Errorf("readiness %+v, %v", rd, ok)
	}
}

func TestPlacement_MovesAMachine(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.pass()
	f.update("w-apps", func(n *resource.Node) { n.Spec.Pool = resource.PoolPlatform })
	f.c.left = []reconcile.PodRef{{Namespace: "a", Name: "web"}}
	if err := f.pass(); err == nil {
		t.Error("a move under way isn't looked at again soon")
	}
	if got := f.node("w-apps").Status; got.Pool != resource.PoolApps || got.Placement.Leaving != 1 {
		t.Errorf("before its work left: %q, %+v", got.Pool, got.Placement)
	}
	// It's the only machine apps can borrow now, so what they borrow stays.
	if !slices.Contains(f.c.calls, "evict w-apps but apps,platform") {
		t.Errorf("calls %v", f.c.calls)
	}
	// What nothing would start again doesn't hold the move up.
	f.c.left = []reconcile.PodRef{{Namespace: "a", Name: "bare", Reason: reconcile.PodUnmanaged}}
	f.pass()
	if got := f.node("w-apps").Status.Pool; got != resource.PoolPlatform {
		t.Errorf("pool %q after its work left", got)
	}
}

// Back to one machine: what was written goes, and then nothing is called.
func TestPlacement_BackToOneMachine(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.pass()
	for _, n := range []string{"w-platform", "w-apps"} {
		f.update(n, func(n *resource.Node) { n.Status.Phase = resource.NodeRemoved })
	}
	f.pass()
	if f.c.rules != reconcile.RulesMissing || f.c.machines["m1"].Taint != topology.TaintNone {
		t.Errorf("rules %s, m1 %+v", f.c.rules, f.c.machines["m1"])
	}
	f.pass()
	f.pass()
	if len(f.c.calls) != 0 {
		t.Errorf("then calls %v, want none", f.c.calls)
	}
}

// What couldn't be taken back stays noted, so the next pass tries again.
func TestPlacement_BackToOneMachineRetries(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform)
	f.pass()
	f.update("w-platform", func(n *resource.Node) { n.Status.Phase = resource.NodeRemoved })
	f.c.setErr = errors.New("conflict")
	if err := f.r.Reconcile(context.Background(), reconcile.PlacementRef); err == nil {
		t.Fatal("the failure is lost")
	}
	f.c.setErr = nil
	f.pass()
	if got := f.c.machines["m1"].Taint; got != topology.TaintNone {
		t.Errorf("m1's taint %v", got)
	}
	f.pass()
	if len(f.c.calls) != 0 {
		t.Errorf("then calls %v", f.c.calls)
	}
}

// Somebody's change to a machine is put back, and its Node says when; a
// change Serendip makes itself isn't a repair, nor is one to the rules.
func TestPlacement_RepairsAndItsOwnChanges(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.pass()
	m := f.c.machines["m1"]
	m.Taint = topology.TaintNone
	f.c.machines["m1"] = m
	f.pass()
	if p := f.node("m1").Status.Placement; p == nil || !p.Closed || p.RepairedAt == nil {
		t.Errorf("m1 after a repair %+v", p)
	}
	apps := f.pool(resource.PoolApps)
	apps.Spec.Borrows = false
	apps, err := f.ns.Pools.Update(context.Background(), apps)
	if err != nil {
		t.Fatal(err)
	}
	f.pass()
	got := f.pool(resource.PoolApps)
	if !got.Status.Strict || !f.c.strict || got.Metadata.ResourceVersion != apps.Metadata.ResourceVersion+1 {
		t.Errorf("turning borrowing off: strict %v, %d entries", got.Status.Strict, got.Metadata.ResourceVersion-apps.Metadata.ResourceVersion)
	}
	if p := f.node("w-apps").Status.Placement; p.RepairedAt != nil {
		t.Errorf("w-apps says it was repaired: %+v", p)
	}
}

// Refusals that couldn't be put in place keep a closed machine closed.
func TestPlacement_NothingOpensWhenRefusalsFail(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.pass()
	f.c.volumes["m1"] = []string{"platform"} // its taint would go
	f.c.err = errors.New("no")
	if err := f.r.Reconcile(context.Background(), reconcile.PlacementRef); err == nil {
		t.Fatal("no error")
	}
	if got := f.c.machines["m1"].Taint; got != topology.TaintControlPlane {
		t.Errorf("m1's taint %v", got)
	}
	f.c.err = nil
	f.pass()
	if got := f.c.machines["m1"].Taint; got != topology.TaintNone || !f.c.strict {
		t.Errorf("m1's taint %v, strict %v", got, f.c.strict)
	}
}

// An app deleted with its files changes what the machine keeps: Serendip's
// own change, not a repair.
func TestPlacement_FilesGoneIsNoRepair(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.c.volumes["m1"] = []string{"apps", "platform"}
	f.pass()
	f.c.volumes["m1"] = []string{"platform"}
	f.pass()
	if p := f.node("m1").Status.Placement; p.RepairedAt != nil || !slices.Equal(p.Keeps, []string{"platform"}) {
		t.Errorf("m1 %+v", p)
	}
}
