package reconcile_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

// returnFixture is a cluster whose apps machine has just come back, with
// apps' copies still on the platform's machine.
func returnFixture(t *testing.T, apps ...string) *placementFixture {
	t.Helper()
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.c.rollouts = map[string]reconcile.AppRollout{}
	f.c.ready = map[string]reconcile.MachineReady{}
	for _, m := range []string{"m1", "w-platform", "w-apps"} {
		f.c.ready[m] = reconcile.MachineReady{Ready: true, Changed: f.now}
	}
	for _, a := range apps {
		f.c.rollouts["a/"+a] = reconcile.AppRollout{Done: true, Version: "v1", Marker: "before"}
		f.c.work = append(f.c.work, reconcile.PlacedWork{Namespace: "a", Name: a + "-1", App: a, Component: a, Environment: "prod", Pool: "apps",
			Machine: "w-platform", Placed: true, Prioritized: true, Created: f.now})
	}
	f.pass()
	return f
}

func (f *placementFixture) restarts() []string {
	return slices.DeleteFunc(slices.Clone(f.c.calls), func(c string) bool { return !strings.HasPrefix(c, "restart ") })
}

// arrive finishes the app's restart, with its copy in the pool.
func (f *placementFixture) arrive(app string) {
	ro := f.c.rollouts["a/"+app]
	ro.Done = true
	f.c.rollouts["a/"+app] = ro
	for i := range f.c.work {
		if f.c.work[i].App == app {
			f.c.work[i].Machine = "w-apps"
		}
	}
}

func (f *placementFixture) apps() resource.NodePoolStatus { return f.pool(resource.PoolApps).Status }

func TestPoolReturn_OneAtATimeAfterTenMinutes(t *testing.T) {
	f := returnFixture(t, "one", "two")
	f.now = f.now.Add(9 * time.Minute)
	f.pass()
	if st := f.apps(); st.Returning != nil || !strings.Contains(st.Outside[0].Message, "w-apps has been on for 10 minutes") {
		t.Fatalf("after 9 minutes %+v", st)
	}
	f.now = f.now.Add(time.Minute)
	f.pass()
	// Written before anything is asked.
	if st := f.apps(); st.Returning == nil || st.Returning.App != "a/one" || st.Returning.Before != "before" || len(f.restarts()) != 0 {
		t.Fatalf("after 10 minutes %+v, %v", st.Returning, f.c.calls)
	}
	f.pass()
	if got := f.restarts(); len(got) != 1 || !strings.HasPrefix(got[0], "restart a/one 2026-") {
		t.Fatalf("restarts %v", got)
	}
	f.pass()
	f.pass()
	if st := f.apps(); len(f.restarts()) != 0 || st.Returning.App != "a/one" || !strings.Contains(st.Outside[0].Message, "going back now") {
		t.Fatalf("while one starts: %v, %+v", f.c.calls, st.Returning)
	}
	f.arrive("one")
	f.pass()
	if st := f.apps(); st.Returning != nil || len(st.Stayed) != 0 {
		t.Fatalf("once it's back %+v", st)
	}
	f.pass()
	f.pass()
	if got := f.restarts(); len(got) != 1 || !strings.HasPrefix(got[0], "restart a/two ") {
		t.Fatalf("the second app: %v", got)
	}
	f.arrive("two")
	f.pass()
	f.pass()
	version := f.pool(resource.PoolApps).Metadata.ResourceVersion
	if err := f.pass(); err != nil || len(f.restarts()) != 0 || f.pool(resource.PoolApps).Metadata.ResourceVersion != version {
		t.Errorf("with everything back a pass still does something: %v, %v", err, f.c.calls)
	}
}

func TestPoolReturn_NewCopyNeverReady(t *testing.T) {
	f := returnFixture(t, "one")
	f.c.rollouts["a/one"] = reconcile.AppRollout{Done: true, Version: "v1"}
	f.now = f.now.Add(10 * time.Minute)
	f.pass()
	f.pass()
	f.now = f.now.Add(8*time.Minute + time.Second)
	f.pass()
	if got := f.apps().Returning; got == nil || got.Message == "" || len(f.restarts()) != 0 {
		t.Fatalf("undone before it's written: %+v, %v", got, f.c.calls)
	}
	f.pass()
	// Undone, so the old copy is all there is.
	if got := f.restarts(); !slices.Equal(got, []string{"restart a/one "}) {
		t.Fatalf("restarts %q", got)
	}
	st := f.apps()
	if st.Returning != nil || len(st.Stayed) != 1 || !strings.Contains(st.Stayed[0].Message, "wasn't ready after 8 minutes") || !strings.Contains(st.Outside[0].Message, "tried again after an hour") {
		t.Fatalf("status %+v", st)
	}
	f.arrive("one") // the undone rollout is over, and its copy where it was
	f.c.work[0].Machine = "w-platform"
	f.now = f.now.Add(59 * time.Minute)
	f.pass()
	if f.apps().Returning != nil {
		t.Error("tried again within the hour")
	}
	f.now = f.now.Add(time.Minute)
	f.pass()
	if f.apps().Returning == nil {
		t.Error("not tried again after an hour")
	}
}

// A deploy while an app goes back isn't undone with it.
func TestPoolReturn_DeployMeanwhile(t *testing.T) {
	f := returnFixture(t, "one")
	f.now = f.now.Add(10 * time.Minute)
	f.pass()
	f.pass()
	ro := f.c.rollouts["a/one"]
	ro.Version = "v2"
	f.c.rollouts["a/one"] = ro
	f.now = f.now.Add(9 * time.Minute)
	f.pass()
	if len(f.restarts()) != 0 || f.apps().Returning != nil {
		t.Errorf("restarts %v, %+v", f.restarts(), f.apps().Returning)
	}
}

func TestPoolReturn_Holds(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*placementFixture)
		says   string
	}{
		"deployed before": {func(f *placementFixture) {
			f.c.rollouts["a/one"] = reconcile.AppRollout{Done: true, Hold: "at its next deploy"}
		}, "at its next deploy"},
		"a deploy under way": {func(f *placementFixture) { f.c.rollouts["a/one"] = reconcile.AppRollout{} }, "once all its copies answer"},
		"rules gone": {func(f *placementFixture) {
			f.c.rules, f.c.err = reconcile.RulesMissing, reconcile.ErrProtectionNotAllowed
		}, ""},
		"not Serendip's": {func(f *placementFixture) { f.c.work[0].Component = "" }, "when it next starts"},
		"files":          {func(f *placementFixture) { f.c.work[0].Volume = true }, ""},
		"off again": {func(f *placementFixture) {
			f.update("w-apps", func(n *resource.Node) { n.Status.Ready = "False" })
		}, ""},
		"cordoned": {func(f *placementFixture) {
			f.update("w-apps", func(n *resource.Node) { no := false; n.Spec.Schedulable = &no })
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := returnFixture(t, "one")
			f.now = f.now.Add(10 * time.Minute)
			tt.change(f)
			for range 3 {
				_ = f.r.Reconcile(t.Context(), reconcile.PlacementRef)
			}
			st := f.apps()
			if st.Returning != nil || len(f.restarts()) != 0 {
				t.Errorf("it goes back: %+v, %v", st.Returning, f.c.calls)
			}
			if tt.says != "" && (len(st.Outside) != 1 || !strings.Contains(st.Outside[0].Message, tt.says)) {
				t.Errorf("says %+v, want %q", st.Outside, tt.says)
			}
		})
	}
}

// The machine stops again between the choice and the restart.
func TestPoolReturn_MachineGoneBeforeTheRestart(t *testing.T) {
	f := returnFixture(t, "one")
	f.now = f.now.Add(10 * time.Minute)
	f.pass()
	f.c.ready["w-apps"] = reconcile.MachineReady{Changed: f.now}
	f.update("w-apps", func(n *resource.Node) { n.Status.Ready = "False" })
	f.pass()
	if len(f.restarts()) != 0 || f.apps().Returning != nil {
		t.Errorf("%v, %+v", f.c.calls, f.apps().Returning)
	}
}

// Three failures in an hour: ten minutes aren't enough, an hour is. Two were
// over before a pass saw the machine off.
func TestPoolReturn_FlappingMachineIsntUsed(t *testing.T) {
	f := returnFixture(t, "one")
	for range 3 {
		f.now = f.now.Add(5 * time.Minute)
		f.c.ready["w-apps"] = reconcile.MachineReady{Ready: true, Changed: f.now}
		f.pass()
	}
	if p := f.node("w-apps").Status.Placement; len(p.Failures) != 3 || !p.WellSince.Equal(f.now) {
		t.Fatalf("seen %+v", p)
	}
	f.now = f.now.Add(59 * time.Minute)
	f.pass()
	if st := f.apps(); st.Returning != nil || !strings.Contains(st.Outside[0].Message, "failed three times in an hour") {
		t.Fatalf("after 59 minutes %+v", st)
	}
	f.now = f.now.Add(time.Minute)
	f.pass()
	if f.apps().Returning == nil {
		t.Error("not used after an hour")
	}
}

// One failure seen as it happens counts once.
func TestPoolReturn_OneFailureCountsOnce(t *testing.T) {
	f := returnFixture(t)
	for _, ready := range []bool{false, false, true, true} {
		f.now = f.now.Add(time.Minute)
		was := f.c.ready["w-apps"]
		if was.Ready != ready {
			f.c.ready["w-apps"] = reconcile.MachineReady{Ready: ready, Changed: f.now}
		}
		f.pass()
	}
	if p := f.node("w-apps").Status.Placement; len(p.Failures) != 1 || !p.WellSince.Equal(f.now.Add(-time.Minute)) {
		t.Errorf("seen %+v", p)
	}
}

// Serendip stopped after it asked for the restart and before it wrote that:
// a new copy that never gets ready is still undone.
func TestPoolReturn_StoppedAfterTheRestart(t *testing.T) {
	f := returnFixture(t, "one")
	f.now = f.now.Add(10 * time.Minute)
	f.pass()
	at := f.apps().Returning.At.UTC().Format(time.RFC3339Nano)
	f.c.rollouts["a/one"] = reconcile.AppRollout{Marker: at, Version: "v2"}
	f.pass()
	if got := f.apps().Returning; got == nil || got.Version != "v2" || len(f.restarts()) != 0 {
		t.Fatalf("taken up as %+v, %v", got, f.c.calls)
	}
	f.now = f.now.Add(9 * time.Minute)
	f.pass()
	f.pass()
	if got := f.restarts(); !slices.Equal(got, []string{"restart a/one before"}) || len(f.apps().Stayed) != 1 {
		t.Errorf("restarts %v, %+v", got, f.apps())
	}
}

// Every app says why it stays, whoever's turn it is.
func TestPoolReturn_HoldSaidMeanwhile(t *testing.T) {
	f := returnFixture(t, "one", "two")
	ro := f.c.rollouts["a/two"]
	ro.Hold = "at its next deploy"
	f.c.rollouts["a/two"] = ro
	f.now = f.now.Add(10 * time.Minute)
	for range 3 {
		f.pass()
		if out := f.apps().Outside; len(out) != 2 || !strings.Contains(out[1].Message, "at its next deploy") {
			t.Fatalf("says %+v", out)
		}
	}
}

// What changed between the choice and the restart counts.
func TestPoolReturn_ChangedBeforeTheRestart(t *testing.T) {
	for name, change := range map[string]func(*placementFixture){
		"a deploy began": func(f *placementFixture) {
			f.c.rollouts["a/one"] = reconcile.AppRollout{Marker: "before", Version: "v2"}
		},
		"restarted by hand": func(f *placementFixture) {
			f.c.rollouts["a/one"] = reconcile.AppRollout{Marker: "theirs", Version: "v1", Done: true}
		},
		"home by itself":   func(f *placementFixture) { f.arrive("one") },
		"Serendip was off": func(f *placementFixture) { f.now = f.now.Add(15 * time.Minute) },
		"gone":             func(f *placementFixture) { delete(f.c.rollouts, "a/one"); f.c.work = nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := returnFixture(t, "one")
			f.now = f.now.Add(10 * time.Minute)
			f.pass()
			change(f)
			f.pass()
			if st := f.apps(); len(f.restarts()) != 0 || st.Returning != nil && st.Returning.Asked || len(st.Stayed) != 0 {
				t.Errorf("%v, %+v, %+v", f.c.calls, st.Returning, st.Stayed)
			}
		})
	}
}

// Each copy has its eight minutes.
func TestPoolReturn_ManyCopies(t *testing.T) {
	f := returnFixture(t, "one")
	f.now = f.now.Add(10 * time.Minute)
	f.pass()
	f.pass()
	for n := range 5 {
		f.now = f.now.Add(7 * time.Minute)
		ro := f.c.rollouts["a/one"]
		ro.Updated = int32(n + 1)
		f.c.rollouts["a/one"] = ro
		f.pass()
	}
	if got := f.apps().Returning; got == nil || got.Message != "" || len(f.restarts()) != 0 {
		t.Errorf("given up while it went on: %+v, %v", got, f.c.calls)
	}
}

// The old copy was still there when the pass began.
func TestPoolReturn_OldCopySeenOnceMore(t *testing.T) {
	f := returnFixture(t, "one")
	f.now = f.now.Add(10 * time.Minute)
	f.pass()
	f.pass()
	ro := f.c.rollouts["a/one"]
	ro.Done = true
	f.c.rollouts["a/one"] = ro
	f.pass()
	f.arrive("one")
	f.pass()
	if st := f.apps(); st.Returning != nil || len(st.Stayed) != 0 {
		t.Errorf("status %+v, %+v", st.Returning, st.Stayed)
	}
}

// What was tried isn't forgotten while the pool borrows again.
func TestPoolReturn_StayedKeptWhileBorrowing(t *testing.T) {
	f := returnFixture(t, "one")
	f.now = f.now.Add(10 * time.Minute)
	f.pass()
	f.pass()
	f.now = f.now.Add(9 * time.Minute)
	f.pass()
	f.pass()
	f.update("w-apps", func(n *resource.Node) { n.Status.Ready = "False" })
	for range 4 {
		f.now = f.now.Add(time.Minute)
		_ = f.r.Reconcile(t.Context(), reconcile.PlacementRef)
	}
	if st := f.apps(); len(st.Lenders) == 0 || len(st.Stayed) != 1 {
		t.Errorf("status %+v", st)
	}
}

// Two copies on one machine are put on two, once the pool has another that's
// been on for ten minutes; where that doesn't help it isn't tried every hour.
func TestPoolReturn_SpreadsCopies(t *testing.T) {
	for name, tt := range map[string]struct {
		change  func(*placementFixture)
		restart bool
	}{
		"two on one machine":     {func(*placementFixture) {}, true},
		"on two already":         {func(f *placementFixture) { f.c.work[1].Machine = "w-2" }, false},
		"one still waits":        {func(f *placementFixture) { f.c.work[1].Machine = "" }, false},
		"with files":             {func(f *placementFixture) { f.c.work[0].Volume = true }, false},
		"the other is marked":    {func(f *placementFixture) { f.c.refuses = map[string]string{"w-2": "x"} }, false},
		"not asked to run apart": {func(f *placementFixture) { f.c.work[1].Spreads = false }, false},
		"one copy":               {func(f *placementFixture) { f.c.work = f.c.work[:1] }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := returnFixture(t, "one")
			f.machine("w-2", resource.NodeRoleWorker, resource.PoolApps, false)
			f.c.ready["w-2"] = reconcile.MachineReady{Ready: true, Changed: f.now}
			f.c.work[0].Machine, f.c.work[0].Spreads = "w-apps", true
			f.c.work = append(f.c.work, f.c.work[0])
			f.c.work[1].Name = "one-2"
			f.pass()
			tt.change(f)
			f.now = f.now.Add(9 * time.Minute)
			f.pass()
			if st := f.apps(); st.Returning != nil {
				t.Fatalf("before the machine has been on for long: %+v", st.Returning)
			}
			f.now = f.now.Add(time.Minute)
			f.pass()
			f.pass()
			if got := len(f.restarts()) == 1; got != tt.restart {
				t.Fatalf("restarted: %v, want %v", got, tt.restart)
			}
			if !tt.restart {
				return
			}
			ro := f.c.rollouts["a/one"]
			ro.Done = true // and on one machine again
			f.c.rollouts["a/one"] = ro
			f.pass()
			f.pass()
			if st := f.apps(); st.Returning != nil || len(st.Stayed) != 1 || !st.Stayed[0].Spread ||
				reconcile.StayedText(st.Stayed[0]) != "its copies couldn't be put on two machines: its new copies are on one machine too. They all stop if that machine fails. It's tried again after a day" {
				t.Fatalf("no help: %+v", st)
			}
			f.update("w-2", func(n *resource.Node) { n.Spec.Schedulable = new(bool) })
			f.pass()
			if st := f.apps(); len(st.Stayed) != 1 {
				t.Fatalf("forgotten while the other machine is off: %+v", st)
			}
			f.update("w-2", func(n *resource.Node) { n.Spec.Schedulable = nil })
			for _, after := range []struct {
				wait time.Duration
				want int
			}{{23 * time.Hour, 0}, {time.Hour, 1}} {
				f.now = f.now.Add(after.wait)
				f.pass()
				f.pass()
				if got := len(f.restarts()); got != after.want {
					t.Errorf("%s later: %d restarts, want %d", after.wait, got, after.want)
				}
			}
			f.c.work[1].Machine = "w-2"
			ro = f.c.rollouts["a/one"]
			ro.Done = true
			f.c.rollouts["a/one"] = ro
			f.pass()
			if st := f.apps(); st.Returning != nil || len(st.Stayed) != 0 {
				t.Errorf("on two machines: %+v", st)
			}
		})
	}
}
