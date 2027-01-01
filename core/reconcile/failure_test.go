package reconcile_test

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

func TestFailures(t *testing.T) {
	f := newPlacementFixture(t, resource.PoolPlatform, resource.PoolApps)
	f.machine("w-2", resource.NodeRoleWorker, resource.PoolApps, false)
	app := func(name, machine string, away time.Duration) reconcile.PlacedWork {
		return reconcile.PlacedWork{Namespace: "a", Name: name + "-" + machine, App: name, Component: name, Environment: "prod", Pool: "apps", Machine: machine, Away: away, Ready: true, Created: f.now.Add(-time.Hour)}
	}
	files := app("db", "w-apps", 5*time.Minute)
	files.Volume, files.FilesOn = true, "w-apps"
	f.c.volumes["w-apps"] = []string{"apps"}
	gone := app("gone", "w-apps", time.Minute)
	builds := app("", "w-apps", time.Minute)
	f.c.work = []reconcile.PlacedWork{app("two", "w-apps", time.Minute), app("two", "w-2", time.Minute), app("fast", "w-apps", time.Minute),
		app("slow", "w-apps", 5*time.Minute), files, gone, builds}
	fs := reconcile.NewFailures(f.ns.Pools, f.ns.Nodes, f.c, func(_ context.Context, comp, _ string) (string, error) {
		if comp == "gone" {
			return "", nil
		}
		return "dep-" + comp, nil
	})
	read := func() (out map[string]reconcile.AppFailure) {
		t.Helper()
		all, err := fs.Apps(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		out = map[string]reconcile.AppFailure{}
		for _, a := range all {
			out[strings.TrimPrefix(a.Deployment, "dep-")] = a
		}
		return out
	}
	outcomes := func(all map[string]reconcile.AppFailure) map[string]topology.FailureOutcome {
		out := map[string]topology.FailureOutcome{}
		for name, a := range all {
			out[name] = a.IfFails.Outcome
		}
		return out
	}
	all := read()
	if got, want := outcomes(all), map[string]topology.FailureOutcome{"two": topology.GoesOn, "fast": topology.StartsAgain, "slow": topology.StartsAgain, "db": topology.WaitsForMachine}; !reflect.DeepEqual(got, want) {
		t.Fatalf("outcomes %v", got)
	}
	if all["fast"].IfFails.BackAfterMinutes != 2 || all["slow"].IfFails.BackAfterMinutes != 6 || all["two"].Copies != 2 || all["fast"].Now != nil {
		t.Errorf("all on: %+v", all)
	}
	if off, err := fs.AnyOff(context.Background()); off || err != nil {
		t.Errorf("a machine is off: %v, %v", off, err)
	}

	// The platform's machine lends, so without the apps machines an app
	// still starts again; with borrowing off it waits.
	f.update("w-2", func(n *resource.Node) { n.Spec.Schedulable = new(bool) })
	if got := read()["fast"].IfFails.Outcome; got != topology.StartsAgain {
		t.Errorf("with the platform's machine to borrow: %s", got)
	}
	pool := f.pool(resource.PoolApps)
	pool.Spec.Borrows = false
	if _, err := f.ns.Pools.Update(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	if got := read()["fast"].IfFails; got.Outcome != topology.WaitsForMachine || !strings.Contains(got.Text, "no other machine takes its work") {
		t.Errorf("without borrowing: %+v", got)
	}
	f.update("w-2", func(n *resource.Node) { n.Spec.Schedulable = nil })

	f.update("w-apps", func(n *resource.Node) {
		n.Status.Ready = string(resource.ConditionFalse)
		n.Status.Placement = &resource.NodePlacement{Failures: []time.Time{f.now}}
	})
	all = read()
	if off, _ := fs.AnyOff(context.Background()); !off || all["fast"].Now == nil || !all["fast"].Now.Down || !all["fast"].Now.BackBy.Equal(f.now.Add(90*time.Second)) ||
		all["two"].Now == nil || all["two"].Now.Down || all["db"].Now.Outcome != topology.WaitsForMachine {
		t.Errorf("one off: %+v", all)
	}
	text := fs.NodeAlertText(context.Background(), "w-apps", func(d string) string { return d })
	if want := "Apps that are down: dep-db (it's back when that machine is, because of its files), dep-fast (it starts on another machine about 2 minutes after that, if one has room), " +
		"dep-slow (it starts on another machine about 6 minutes after that, if one has room). Apps that go on with fewer copies: dep-two"; text != want {
		t.Errorf("the alert says %q", text)
	}
	if text := fs.NodeAlertText(context.Background(), "w-2", func(d string) string { return d }); text != "" {
		t.Errorf("about another machine: %q", text)
	}
	// Given up there: the one with files waits for its machine, not for room,
	// and a new copy that doesn't answer yet isn't back.
	db := files
	db.Machine, db.Name = "", "db-2"
	fast := app("fast", "w-2", time.Minute)
	fast.Ready, fast.Created = false, time.Now()
	f.c.work = []reconcile.PlacedWork{db, fast}
	if all := read(); all["db"].Now == nil || all["db"].Now.Text != "w-apps is off. It's back when that machine is, because of its files." ||
		all["fast"].Now == nil || !all["fast"].Now.Down || !strings.Contains(all["fast"].Now.Text, "doesn't answer yet") {
		t.Errorf("given up there: %+v", all)
	}
	// Not answering for long is the app's own trouble.
	f.c.work[1].Created = time.Now().Add(-time.Hour)
	if got := read()["fast"].Now; got != nil {
		t.Errorf("an app's own trouble: %+v", got)
	}
	// With no room elsewhere.
	f.c.work = []reconcile.PlacedWork{{Namespace: "a", Name: "fast-2", App: "fast", Component: "fast", Environment: "prod", Pool: "apps", Waiting: "no room"}}
	if got := read()["fast"]; got.Waiting != 1 || got.Now == nil || !got.Now.Down || !strings.Contains(got.Now.Text, "w-apps is off. It waits for a machine with room") {
		t.Errorf("no room: %+v", got)
	}

	// Borrowed from the platform's machine, and that one is off now.
	f.update("w-apps", func(n *resource.Node) { n.Spec.Schedulable, n.Status.Ready = new(bool), string(resource.ConditionTrue) })
	f.update("w-2", func(n *resource.Node) { n.Spec.Schedulable = new(bool) })
	pool = f.pool(resource.PoolApps)
	pool.Spec.Borrows = true
	if _, err := f.ns.Pools.Update(context.Background(), pool); err != nil {
		t.Fatal(err)
	}
	f.update("w-platform", func(n *resource.Node) { n.Status.Ready = string(resource.ConditionFalse) })
	if got := read()["fast"].Now; got == nil || !reflect.DeepEqual(got.Machines, []string{"w-platform"}) {
		t.Errorf("the machine it borrowed is off: %+v", got)
	}
}
