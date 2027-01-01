package reconcile_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/graph"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
)

// fakeMove is a service with files and the cluster that moves them. The
// service writes whenever it starts, so files that are out of date show.
type fakeMove struct {
	mu      sync.Mutex
	stopped bool
	stops   int
	claims  string            // "old" or "new": what the service has
	files   map[string]string // by volume
	starts  int
	// deadOnNew: it never serves from the new volume.
	deadOnNew bool
	// hang, when set, blocks a copy (or with hangSwitch a switch) until the
	// work's context ends; copying tells that it got there.
	hang       bool
	hangSwitch bool
	hangBack   bool
	reached    chan struct{}
	copyErr    error
	startedBy  func() // run during the copy
	refuse     bool
	kept       []string
	deleted    []string
}

func (s *fakeMove) StateVolumes() []reconcile.StateVolume {
	return []reconcile.StateVolume{{Name: "data", Partition: "id", Claim: "data"}}
}
func (s *fakeMove) StateVersion() string { return "1" }
func (s *fakeMove) StopState(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped {
		s.stops++
	}
	s.stopped = true
	return nil
}
func (s *fakeMove) StartState(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		s.starts++
		s.files[s.claims] += "+"
	}
	s.stopped = false
	return nil
}
func (s *fakeMove) State(context.Context) (reconcile.StateService, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return reconcile.StateService{Stopped: s.stopped, Serving: !s.stopped && !(s.deadOnNew && s.claims == "new")}, nil
}

func (s *fakeMove) Place(context.Context, []reconcile.StateVolume) (reconcile.VolumePlace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return reconcile.VolumePlace{Found: true, Local: true, Machine: map[string]string{"old": "cp-1", "new": "w-2"}[s.claims]}, nil
}
func (s *fakeMove) UsedBytes(context.Context, []reconcile.StateVolume) (int64, bool) {
	return 300 << 20, true
}
func (s *fakeMove) PrepareMove(context.Context, reconcile.VolumeMove) (reconcile.MoveReady, error) {
	if s.refuse {
		return reconcile.MoveReady{}, errors.Join(reconcile.ErrMoveRefused, errors.New("no room"))
	}
	return reconcile.MoveReady{Ready: true, Bytes: 3}, nil
}
func (s *fakeMove) wait(ctx context.Context) error {
	close(s.reached)
	<-ctx.Done()
	return ctx.Err()
}
func (s *fakeMove) CopyVolumes(ctx context.Context, _ reconcile.VolumeMove) (int64, int64, error) {
	if s.hang {
		return 0, 0, s.wait(ctx)
	}
	if s.startedBy != nil {
		s.startedBy()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files["new"] = s.files["old"]
	return 1, 3, s.copyErr
}
func (s *fakeMove) Switched(context.Context, reconcile.VolumeMove) (reconcile.SwitchState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims == "new" {
		return reconcile.SwitchedAll, nil
	}
	return reconcile.SwitchedNone, nil
}
func (s *fakeMove) Switch(ctx context.Context, _ reconcile.VolumeMove, back bool) (bool, error) {
	if s.hangSwitch && !back || s.hangBack && back {
		return false, s.wait(ctx)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	to := "new"
	if back {
		to = "old"
	}
	if !s.stopped && s.claims != to {
		return false, errors.New("switched while it runs")
	}
	s.claims = to
	return true, nil
}
func (s *fakeMove) EndMove(context.Context, reconcile.VolumeMove) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.claims == "new" {
		s.kept = []string{"pv-old"}
	}
	return true, nil
}
func (s *fakeMove) KeptVolumes(context.Context) ([]reconcile.KeptVolume, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []reconcile.KeptVolume
	for _, v := range s.kept {
		out = append(out, reconcile.KeptVolume{Service: "identity", Volume: v, Machine: "cp-1"})
	}
	return out, nil
}
func (s *fakeMove) DeleteKept(_ context.Context, v string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, v)
	s.kept = slices.DeleteFunc(s.kept, func(k string) bool { return k == v })
	return true, nil
}

type moveFixture struct {
	*planFixture
	s        *fakeMove
	policies store.Store[resource.PlatformBackupPolicySpec, resource.PlatformBackupPolicyStatus]
	backups  store.Store[resource.PlatformRecoveryPointSpec, resource.PlatformRecoveryPointStatus]
}

const moveVault = "0190a8c0-0000-7000-8000-000000000001"

// newMoveFixture is a cluster of a primary and a platform worker, with
// sign-in's files on the primary.
func newMoveFixture(t *testing.T) *moveFixture {
	t.Helper()
	f := &moveFixture{planFixture: newPlanFixture(t), s: &fakeMove{claims: "old", files: map[string]string{"old": "people"}, reached: make(chan struct{})}}
	f.setNode(f.w3, func(n *resource.Node) { n.Status.Phase = resource.NodeRejected })
	f.setNode(f.w2, func(n *resource.Node) { n.Spec.Pool = resource.PoolPlatform })
	f.policies = sqlite.NewStore[resource.PlatformBackupPolicySpec, resource.PlatformBackupPolicyStatus](f.db, resource.KindPlatformBackupPolicy)
	f.backups = sqlite.NewStore[resource.PlatformRecoveryPointSpec, resource.PlatformRecoveryPointStatus](f.db, resource.KindPlatformRecoveryPoint)
	f.moves = &reconcile.ServiceMoves{
		Services: func(context.Context) ([]reconcile.MovableService, error) {
			return []reconcile.MovableService{{Name: "identity", Title: "Sign-in", Interrupts: "nobody can sign in", Gate: reconcile.GateIdentity, Keeper: f.s}}, nil
		},
		Volumes: f.s, Gate: new(reconcile.ServiceGate), Pools: f.ns.Pools, BackupPolicies: f.policies, Backups: f.backups,
		Install: func(context.Context) (string, error) { return strings.Repeat("ab", 16), nil },
		Enqueue: func(graph.ResourceRef) {},
	}
	f.restartPlanner()
	t.Cleanup(func() { f.tr.Close() })
	t.Cleanup(reconcile.SetMoveServeLimit(time.Second))
	return f
}

func (f *moveFixture) savedKit() {
	f.t.Helper()
	p := resource.PlatformBackupPolicy{Metadata: resource.Metadata{ID: "0190a8c0-0000-7000-8000-000000000002", Name: "platform"}}
	p.Spec.Vault = moveVault
	p.Status.Kit = &resource.RecoveryKit{From: resource.KitSources{Vault: moveVault}}
	if _, err := f.policies.Create(f.ctx, p); err != nil {
		f.t.Fatal(err)
	}
}

// open is the one plan that waits for a person, with its approval.
func (f *moveFixture) open() (resource.TopologyPlan, resource.Approval) {
	f.t.Helper()
	var got []resource.TopologyPlan
	for _, p := range f.plans() {
		if p.Status.Phase == resource.PlanProposed {
			got = append(got, p)
		}
	}
	if len(got) != 1 {
		f.t.Fatalf("%d plans wait, want 1: %+v", len(got), f.plans())
	}
	return got[0], f.onlyApproval(resource.Node{Metadata: resource.Metadata{ID: got[0].Metadata.ID}})
}

// run drives the plan to its end, ending its platform backup on the way.
func (f *moveFixture) run(id string, until func(resource.TopologyPlan) bool) resource.TopologyPlan {
	f.t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		p := f.drivePassOnly(id)
		if p.Status.Phase == resource.PlanSucceeded || p.Status.Phase == resource.PlanFailed || (until != nil && until(p)) {
			return p
		}
		if b, err := f.backups.Get(f.ctx, p.Status.PlatformBackup); err == nil && !b.Status.Settled {
			b.Status.Phase, b.Status.Settled = resource.PlatformBackupSucceeded, true
			if _, err := f.backups.Update(f.ctx, b); err != nil {
				f.t.Fatal(err)
			}
		}
	}
	f.t.Fatalf("plan didn't get there: %+v", f.plan(id).Status)
	return resource.TopologyPlan{}
}

func (f *moveFixture) approved() resource.TopologyPlan {
	f.t.Helper()
	f.savedKit()
	f.propose()
	p, a := f.open()
	f.decide(a, resource.ApprovalApproved)
	return p
}

func TestServiceMove_NeedsABackupThenAnApprovalAndKeepsTheOldFiles(t *testing.T) {
	f := newMoveFixture(t)
	f.propose()
	if ps := f.plans(); len(ps) != 0 {
		t.Fatalf("offered without platform backups: %+v", ps)
	}
	pool, err := f.ns.Pools.Get(f.ctx, resource.PoolPlatform)
	if err != nil {
		t.Fatal(err)
	}
	if i := slices.IndexFunc(pool.Status.Conditions, func(c resource.Condition) bool { return c.Type == reconcile.PoolConditionServices }); i < 0 ||
		pool.Status.Conditions[i].Reason != reconcile.ReasonServicesNeedBackup {
		t.Fatalf("the pool doesn't say why: %+v", pool.Status.Conditions)
	}

	f.savedKit()
	f.propose()
	p, a := f.open()
	if p.Spec.Goal != resource.PlanGoalMoveServices {
		t.Fatalf("goal %s", p.Spec.Goal)
	}
	for _, want := range []string{"Sign-in", "nobody can sign in", "300 MiB", "isn't high availability", "until you approve their deletion"} {
		if !strings.Contains(a.Status.Preview.Consequence, want) {
			t.Errorf("the approval doesn't say %q: %s", want, a.Status.Preview.Consequence)
		}
	}
	for range 5 {
		f.drivePassOnly(p.Metadata.ID)
	}
	if f.s.stops != 0 {
		t.Fatal("stopped before the approval")
	}
	f.decide(a, resource.ApprovalApproved)
	if got := f.run(p.Metadata.ID, nil); got.Status.Phase != resource.PlanSucceeded {
		t.Fatalf("plan %+v", got.Status)
	}
	if f.s.claims != "new" || f.s.stops != 1 || f.s.files["new"] != "people+" || f.s.files["old"] != "people" {
		t.Fatalf("after the move: %s, %d stops, files %v", f.s.claims, f.s.stops, f.s.files)
	}

	f.propose()
	d, da := f.open()
	if d.Spec.Goal != resource.PlanGoalDeleteOldVolumes {
		t.Fatalf("goal %s", d.Spec.Goal)
	}
	for range 5 {
		f.drivePassOnly(d.Metadata.ID)
	}
	if len(f.s.deleted) != 0 {
		t.Fatal("deleted before its own approval")
	}
	f.decide(da, resource.ApprovalApproved)
	if got := f.run(d.Metadata.ID, nil); got.Status.Phase != resource.PlanSucceeded || !slices.Equal(f.s.deleted, []string{"pv-old"}) {
		t.Fatalf("plan %+v, deleted %v", got.Status, f.s.deleted)
	}
}

// Whatever fails, the service ends where it was, with the files it had, and
// nothing of them is deleted.
func TestServiceMove_AFailureLeavesItWhereItWas(t *testing.T) {
	tests := []struct {
		name   string
		breaks func(*moveFixture)
		stops  int
	}{
		{"no room", func(f *moveFixture) { f.s.refuse = true }, 0},
		{"the copy fails", func(f *moveFixture) { f.s.copyErr = errors.New("the files differ") }, 1},
		{"started during the copy", func(f *moveFixture) { f.s.startedBy = func() { f.s.StartState(context.Background()) } }, 1},
		{"never serves there", func(f *moveFixture) { f.s.deadOnNew = true }, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMoveFixture(t)
			tt.breaks(f)
			p := f.run(f.approved().Metadata.ID, nil)
			if p.Status.Phase != resource.PlanFailed || p.Status.Current != 2 {
				t.Fatalf("plan %+v, want it failed at the move", p.Status)
			}
			if f.s.claims != "old" || f.s.stopped || f.s.stops != tt.stops || strings.Trim(f.s.files["old"], "+") != "people" || len(f.s.deleted) != 0 {
				t.Errorf("claims %s, stopped %v, %d stops, files %v, deleted %v", f.s.claims, f.s.stopped, f.s.stops, f.s.files, f.s.deleted)
			}
			if !f.moves.Gate.Hold("another", reconcile.GateIdentity) {
				t.Error("the service is still held")
			}
		})
	}
}

// Serendip is stopped in the copy and in the switch: the service starts again
// at once or at the next start, on the files that are up to date.
func TestServiceMove_ARestartDuringTheMove(t *testing.T) {
	tests := []struct {
		name string
		hang func(*fakeMove)
		// meanwhile is what happens while Serendip is away.
		meanwhile func(*fakeMove)
		claims    string
		phase     resource.PlanPhase
	}{
		{"in the copy", func(s *fakeMove) { s.hang = true }, nil, "old", resource.PlanFailed},
		{"in the switch, nothing touched", func(s *fakeMove) { s.hangSwitch = true }, nil, "old", resource.PlanFailed},
		{"in the switch, finished at the start", func(s *fakeMove) { s.hangSwitch = true },
			func(s *fakeMove) { s.claims = "new"; s.StartState(context.Background()) }, "new", resource.PlanSucceeded},
		// It may have served meanwhile, so a person decides.
		{"in the switch, finished at the start, and it doesn't serve", func(s *fakeMove) { s.hangSwitch = true },
			func(s *fakeMove) { s.claims, s.deadOnNew = "new", true; s.StartState(context.Background()) }, "new", resource.PlanFailed},
		{"on the way back", func(s *fakeMove) { s.deadOnNew, s.hangBack = true, true },
			func(s *fakeMove) { s.StartState(context.Background()) }, "old", resource.PlanFailed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newMoveFixture(t)
			tt.hang(f.s)
			p := f.approved()
			f.run(p.Metadata.ID, func(resource.TopologyPlan) bool {
				select {
				case <-f.s.reached:
					return true
				default:
					return false
				}
			})
			f.tr.Close()
			f.s.hang, f.s.hangSwitch, f.s.hangBack = false, false, false
			if tt.meanwhile != nil {
				tt.meanwhile(f.s)
			}
			f.moves.Gate = new(reconcile.ServiceGate)
			f.restartPlanner()
			got := f.run(p.Metadata.ID, nil)
			if got.Status.Phase != tt.phase || f.s.claims != tt.claims || f.s.stopped {
				t.Fatalf("plan %+v, claims %s, stopped %v", got.Status, f.s.claims, f.s.stopped)
			}
			if !strings.HasPrefix(f.s.files[tt.claims], "people") || len(f.s.deleted) != 0 {
				t.Errorf("files %v, deleted %v", f.s.files, f.s.deleted)
			}
			if tt.claims == "new" && !slices.Equal(f.s.kept, []string{"pv-old"}) {
				t.Errorf("kept %v, want the old volume", f.s.kept)
			}
			if !f.moves.Gate.Hold("another", reconcile.GateIdentity) && tt.phase == resource.PlanFailed {
				t.Error("the service is still held")
			}
		})
	}
}

func TestServiceMove_WaitsWhileSomethingElseHasTheService(t *testing.T) {
	f := newMoveFixture(t)
	p := f.approved()
	f.moves.Gate.Hold("a backup", reconcile.GateIdentity)
	got := f.run(p.Metadata.ID, func(p resource.TopologyPlan) bool {
		return p.Status.Current == 2 && strings.Contains(p.Status.Steps[1].Message, "left alone")
	})
	if f.s.stops != 0 || got.Status.Phase != resource.PlanRunning {
		t.Fatalf("%d stops, plan %+v", f.s.stops, got.Status)
	}
	f.moves.Gate.Release("a backup")
	if got := f.run(p.Metadata.ID, nil); got.Status.Phase != resource.PlanSucceeded {
		t.Fatalf("plan %+v", got.Status)
	}
}
