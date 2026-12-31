package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/audit"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
	"github.com/serendip-infra/serendip-infra/core/topology"
	compute "github.com/serendip-infra/serendip-infra/providers/compute/kubernetes"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// TestPlacementReconcilerLive runs the placement's reconciler, with a store
// and its audit log, on a throwaway cluster of four machines (spec 041 T004):
// lending and taking back, rules somebody removed, a machine that moves, and
// back to one machine. SERENDIP_PLACEMENT_KUBECONFIG names the cluster, which
// must be called t041-place.
func TestPlacementReconcilerLive(t *testing.T) {
	path := os.Getenv("SERENDIP_PLACEMENT_KUBECONFIG")
	if path == "" {
		t.Skip("SERENDIP_PLACEMENT_KUBECONFIG isn't set")
	}
	ctx, cancel := context.WithTimeout(audit.WithActor(context.Background(), "test"), 4*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := kubernetes.LoadConfig(path)
	must(err)
	client, err := kubernetes.NewClient(cfg)
	must(err)
	const cp, plat, apps, gpu = "t041-place-control-plane", "t041-place-worker", "t041-place-worker2", "t041-place-worker3"
	if _, err := client.Get(ctx, "/api/v1/nodes/"+cp); err != nil {
		t.Fatalf("not the throwaway cluster: %v", err)
	}
	p := compute.NewProvider(client, compute.Config{PlatformNamespaces: map[string][]string{"kube-system": {"cluster"}, "live-platform": {"x"}},
		ManagedLabels: []string{"live/app"}})

	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "live.db"))
	must(err)
	defer db.Close()
	must(sqlite.Migrate(ctx, db))
	ns := sqlite.NewNodeStores(db, nil)
	gpuPool, err := ns.Pools.Create(ctx, resource.NodePool{Metadata: resource.Metadata{Name: "gpu"}, Spec: resource.NodePoolSpec{Role: resource.PoolRoleApps}})
	must(err)
	ids := map[string]string{}
	for _, m := range []struct{ name, pool string }{{cp, ""}, {plat, resource.PoolPlatform}, {apps, resource.PoolApps}, {gpu, gpuPool.Metadata.ID}} {
		n := resource.Node{Metadata: resource.Metadata{Name: m.name}, Spec: resource.NodeSpec{Role: resource.NodeRoleWorker, Pool: m.pool},
			Status: resource.NodeStatus{Phase: resource.NodeJoined, ClusterName: m.name, Ready: "True"}}
		if m.name == cp {
			n.Spec.Role, n.Status.Primary = resource.NodeRoleControlPlane, true
		}
		n, err := ns.Nodes.Create(ctx, n)
		must(err)
		ids[m.name] = n.Metadata.ID
	}
	r := reconcile.NewPlacementReconciler(ns.Pools, ns.Nodes, p)
	pass := func() {
		t.Helper()
		for range 60 {
			err := r.Reconcile(ctx, reconcile.PlacementRef)
			var again reconcile.RequeueAfter
			if !errors.As(err, &again) {
				must(err)
				return
			}
			time.Sleep(time.Second)
		}
		t.Fatal("the placement never settles")
	}
	change := func(name string, f func(*resource.Node)) {
		t.Helper()
		n, err := ns.Nodes.Get(ctx, ids[name])
		must(err)
		f(&n)
		_, err = ns.Nodes.Update(ctx, n)
		must(err)
	}
	status := func(id string) resource.NodePoolStatus {
		t.Helper()
		pl, err := ns.Pools.Get(ctx, id)
		must(err)
		return pl.Status
	}
	namespaces := []string{"live-platform", "live-app"}
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		for _, n := range namespaces {
			_ = client.Delete(c, "/api/v1/namespaces/"+n)
		}
		_ = p.RemoveRules(c)
		for _, m := range []string{cp, plat, apps, gpu} {
			_, _ = p.SetMachine(c, topology.MachineSetup{Name: m})
			_ = p.SetSchedulable(c, m, true)
		}
	})
	for _, n := range namespaces {
		o := kubernetes.Object{APIVersion: "v1", Kind: "Namespace", Metadata: kubernetes.ObjectMeta{Name: n}}
		if n == "live-app" {
			o.Metadata.Labels = map[string]string{"live/app": "yes"}
		}
		_, err := client.Create(ctx, "/api/v1/namespaces", o)
		must(err)
	}
	deploy := func(ns, name string) {
		t.Helper()
		spec, err := json.Marshal(map[string]any{"replicas": 2, "selector": map[string]any{"matchLabels": map[string]string{"app": name}},
			"template": map[string]any{"metadata": map[string]any{"labels": map[string]string{"app": name}}, "spec": map[string]any{
				"terminationGracePeriodSeconds": 0, "containers": []any{map[string]any{"name": "c", "image": "registry.k8s.io/pause:3.10"}}}}})
		must(err)
		_, err = client.Create(ctx, "/apis/apps/v1/namespaces/"+ns+"/deployments", kubernetes.Object{APIVersion: "apps/v1", Kind: "Deployment",
			Metadata: kubernetes.ObjectMeta{Name: name}, Spec: spec})
		must(err)
	}
	// on waits until both copies are on the machine.
	on := func(ns, name, want string) {
		t.Helper()
		var got []string
		for range 60 {
			in, err := p.ReadPlacement(ctx)
			must(err)
			got = nil
			for _, w := range in.Work {
				if w.Namespace == ns && strings.HasPrefix(w.Name, name+"-") {
					got = append(got, w.Machine)
				}
			}
			if slices.Equal(got, []string{want, want}) {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Fatalf("%s/%s is on %v, want %s", ns, name, got, want)
	}

	pass()
	time.Sleep(3 * time.Second) // until the API server uses the rules
	deploy("live-platform", "service")
	deploy("live-app", "web")
	on("live-platform", "service", plat)
	on("live-app", "web", apps)

	// The apps machine is off: its work borrows, and goes back when it's on.
	must(p.SetSchedulable(ctx, apps, false))
	change(apps, func(n *resource.Node) { n.Status.Ready = "False" })
	pass()
	if got := status(resource.PoolApps).Lenders; !slices.Equal(got, []string{ids[plat]}) {
		t.Errorf("lenders %v", got)
	}
	deploy("live-app", "borrows")
	on("live-app", "borrows", plat)
	must(p.SetSchedulable(ctx, apps, true))
	change(apps, func(n *resource.Node) { n.Status.Ready = "True" })
	pass()
	st := status(resource.PoolApps)
	borrowed := 0
	for _, w := range st.Outside {
		if w.Reason == resource.PoolWorkBorrowed {
			borrowed++
		}
	}
	if len(st.Lenders) != 0 || borrowed != 2 {
		t.Errorf("after taking back: %+v", st)
	}

	// Somebody removes a rule and a taint: both are back after a pass.
	must(client.Delete(ctx, "/apis/admissionregistration.k8s.io/v1/mutatingadmissionpolicies/serendip-place-apps"))
	_, err = p.SetMachine(ctx, topology.MachineSetup{Name: gpu})
	must(err)
	pass()
	if rules, err := p.Rules(ctx, status(resource.PoolApps).Strict); err != nil || rules != reconcile.RulesInPlace {
		t.Errorf("rules %s, %v", rules, err)
	}
	if n, err := ns.Nodes.Get(ctx, ids[gpu]); err != nil || n.Status.Placement == nil || !n.Status.Placement.Closed || n.Status.Placement.RepairedAt == nil {
		t.Errorf("the gpu machine: %+v, %v", n.Status.Placement, err)
	}

	// The gpu machine moves to the apps pool, then the apps machine to the
	// platform's: apps leave it for the only machine that's still theirs.
	change(gpu, func(n *resource.Node) { n.Spec.Pool = resource.PoolApps })
	pass()
	change(apps, func(n *resource.Node) { n.Spec.Pool = resource.PoolPlatform })
	pass()
	on("live-app", "web", gpu)
	if n, err := ns.Nodes.Get(ctx, ids[apps]); err != nil || n.Status.Pool != resource.PoolPlatform {
		t.Errorf("the moved machine's pool: %q, %v", n.Status.Pool, err)
	}
	// The last apps machine moves too: apps borrow it, and stay.
	change(gpu, func(n *resource.Node) { n.Spec.Pool = resource.PoolPlatform })
	pass()
	on("live-app", "web", gpu)

	// Each lending, taking back and repair has its entry.
	rows, err := db.QueryContext(ctx, `SELECT kind, resource_id, coalesce(before, ''), coalesce(after, '') FROM audit_log WHERE kind IN ('NodePool', 'Node') ORDER BY at`)
	must(err)
	defer rows.Close()
	entries := map[string]int{}
	for rows.Next() {
		var kind, id, before, after string
		must(rows.Scan(&kind, &id, &before, &after))
		for what, is := range map[string]bool{
			"lends":        kind == "NodePool" && !strings.Contains(before, `"lenders"`) && strings.Contains(after, `"lenders"`),
			"takes back":   kind == "NodePool" && strings.Contains(before, `"lenders"`) && !strings.Contains(after, `"lenders"`),
			"rule missing": kind == "NodePool" && strings.Contains(after, `"rules":"Missing"`),
			"rule back":    strings.Contains(before, `"rules":"Missing"`) && strings.Contains(after, `"rules":"InPlace"`),
			"taint back":   kind == "Node" && !strings.Contains(before, `"repairedAt"`) && strings.Contains(after, `"repairedAt"`),
			"asks to go":   kind == "Node" && !strings.Contains(before, `"leaving"`) && strings.Contains(after, `"leaving"`),
		} {
			if is {
				entries[what]++
			}
		}
	}
	must(rows.Err())
	t.Logf("entries: %s", fmt.Sprint(entries))
	for _, what := range []string{"lends", "takes back", "rule missing", "rule back", "taint back", "asks to go"} {
		if entries[what] == 0 {
			t.Errorf("no entry: %s", what)
		}
	}

	// Back to one machine: nothing is left on it.
	for _, m := range []string{plat, apps, gpu} {
		change(m, func(n *resource.Node) { n.Status.Phase = resource.NodeRemoved })
	}
	pass()
	if rules, err := p.Rules(ctx, false); err != nil || rules != reconcile.RulesMissing {
		t.Errorf("rules at the end %s, %v", rules, err)
	}
	node, err := client.Get(ctx, "/api/v1/nodes/"+cp)
	must(err)
	for l := range node.Metadata.Labels {
		if strings.HasPrefix(l, kubernetes.PoolLabelPrefix) {
			t.Errorf("%s is still on the machine", l)
		}
	}
}
