package kubernetes

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/topology"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// TestPlacementLive tries the rules on a throwaway cluster of four machines
// (spec 041 T004). SERENDIP_PLACEMENT_KUBECONFIG names its kubeconfig; the
// cluster must be called t041-place.
func TestPlacementLive(t *testing.T) {
	path := os.Getenv("SERENDIP_PLACEMENT_KUBECONFIG")
	if path == "" {
		t.Skip("SERENDIP_PLACEMENT_KUBECONFIG isn't set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cfg, err := kube.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	client, err := kube.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	const cp, plat, apps, gpu = "t041-place-control-plane", "t041-place-worker", "t041-place-worker2", "t041-place-worker3"
	if _, err := client.Get(ctx, nodePath(cp)); err != nil {
		t.Fatalf("not the throwaway cluster: %v", err)
	}
	p := NewProvider(client, Config{PlatformNamespaces: map[string][]string{"kube-system": {"cluster"}, "live-platform": {"x"}, "live-builds": {"build"}},
		AppsNamespaces: []string{"live-builds"}, ManagedLabels: []string{"live/app"}, ComponentLabel: "live/component"})
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	namespaces := []string{"live-platform", "live-builds", "live-app", "live-own"}
	clean := func() {
		c, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		for _, ns := range namespaces {
			_ = client.Delete(c, "/api/v1/namespaces/"+ns)
		}
		_ = p.RemoveRules(c)
		for _, m := range []string{cp, plat, apps, gpu} {
			_, _ = p.SetMachine(c, topology.MachineSetup{Name: m})
		}
	}
	t.Cleanup(clean)
	for _, ns := range namespaces {
		o := kube.Object{APIVersion: "v1", Kind: "Namespace", Metadata: kube.ObjectMeta{Name: ns}}
		if ns == "live-app" {
			o.Metadata.Labels = map[string]string{"live/app": "yes"}
		}
		_, err := client.Create(ctx, "/api/v1/namespaces", o)
		must(err)
	}

	pools := []topology.PoolView{
		{ID: "pool-control-plane", Name: "control-plane", Role: "controlPlane"}, {ID: "pool-platform", Name: "platform", Role: "platform"},
		{ID: "pool-apps", Name: "apps", Role: "apps", Borrows: true}, {ID: "g", Name: "gpu", Role: "apps"},
	}
	setUp := func(appsOn bool) topology.Placement {
		pl := topology.Place(pools, []topology.MachineView{{Name: cp, Pool: "pool-control-plane", Primary: true, On: true},
			{Name: plat, Pool: "pool-platform", On: true}, {Name: apps, Pool: "pool-apps", On: appsOn}, {Name: gpu, Pool: "g", On: true}})
		for _, m := range pl.Machines {
			_, err := p.SetMachine(ctx, m)
			must(err)
		}
		return pl
	}
	setUp(true)

	state := func(strict bool, want reconcile.PlacementRules) {
		t.Helper()
		got, err := p.Rules(ctx, strict)
		must(err)
		if got != want {
			t.Fatalf("rules (strict %t) = %s, want %s", strict, got, want)
		}
	}
	state(false, reconcile.RulesMissing)
	must(p.EnsureRules(ctx, false))
	// What's written is what's read back: nothing the API server fills in
	// reads as a change.
	state(false, reconcile.RulesInPlace)
	must(p.EnsureRules(ctx, true))
	state(true, reconcile.RulesInPlace)
	state(false, reconcile.RulesChanged)
	must(p.EnsureRules(ctx, false))
	state(false, reconcile.RulesInPlace)
	time.Sleep(3 * time.Second) // until the API server uses them

	pod := func(ns, name string, spec map[string]any) error {
		s := map[string]any{"terminationGracePeriodSeconds": 0, "containers": []any{map[string]any{"name": "c", "image": "registry.k8s.io/pause:3.10",
			"resources": map[string]any{"requests": map[string]string{"cpu": "10m", "memory": "8Mi"}}}}}
		for k, v := range spec {
			s[k] = v
		}
		_, err := client.Create(ctx, "/api/v1/namespaces/"+ns+"/pods", kube.Object{APIVersion: "v1", Kind: "Pod",
			Metadata: kube.ObjectMeta{Name: name, Labels: map[string]string{"live/component": name}}, Spec: rawJSON(s)})
		return err
	}
	// on waits for the pod to be on want, or to be waiting for want "".
	on := func(ns, name, want string) reconcile.PlacedWork {
		t.Helper()
		var w reconcile.PlacedWork
		for range 40 {
			got, err := p.ReadPlacement(ctx)
			must(err)
			for _, x := range got.Work {
				if x.Namespace == ns && x.Name == name {
					w = x
				}
			}
			if want != "" && w.Machine == want || want == "" && w.Machine == "" && w.Waiting != "" {
				return w
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Fatalf("%s/%s is on %q (waiting: %q), want %q", ns, name, w.Machine, w.Waiting, want)
		return w
	}

	must(pod("live-platform", "service", nil))
	must(pod("live-builds", "build", nil))
	must(pod("live-app", "app", nil))
	must(pod("live-own", "own", map[string]any{"affinity": map[string]any{"podAntiAffinity": map[string]any{}}}))
	must(pod("live-app", "named", map[string]any{"nodeSelector": map[string]string{kube.LabelServes + "gpu": "yes"},
		"tolerations": []any{map[string]any{"key": kube.LabelPool, "operator": "Equal", "value": "gpu", "effect": noSchedule}}}))
	must(pod("live-app", "volume", map[string]any{"volumes": []any{map[string]any{"name": "v", "persistentVolumeClaim": map[string]string{"claimName": "none"}}}}))
	if w := on("live-platform", "service", plat); w.Pool != "platform" || !w.Placed || !w.Prioritized {
		t.Errorf("the service: %+v", w)
	}
	if w := on("live-app", "app", apps); w.Pool != "apps" || !w.Placed || !w.Prioritized || w.Component != "app" {
		t.Errorf("the app: %+v", w)
	}
	on("live-builds", "build", apps)
	on("live-own", "own", apps)
	if w := on("live-app", "named", gpu); w.Pool != "gpu" || !w.Prioritized {
		t.Errorf("the named pool's app: %+v", w)
	}
	raw, err := client.Get(ctx, "/api/v1/namespaces/live-app/pods/volume")
	must(err)
	if !strings.Contains(string(raw.Spec), kube.LabelKeeps+"apps") {
		t.Errorf("an app with a volume isn't kept to its volume's machines: %s", raw.Spec)
	}

	// The apps machine is off: apps borrow, one with a volume waits.
	if got := setUp(false).Lenders["pool-apps"]; len(got) != 1 || got[0] != plat {
		t.Fatalf("lenders = %v", got)
	}
	must(p.SetSchedulable(ctx, apps, false))
	must(pod("live-app", "borrows", nil))
	on("live-app", "borrows", plat)
	setUp(true)
	must(pod("live-app", "waits", nil)) // the apps machine is still cordoned
	on("live-app", "waits", "")
	must(p.SetSchedulable(ctx, apps, true))
	on("live-app", "waits", apps)

	// A platform service outranks borrowed apps: the lender is filled up.
	big := map[string]any{"containers": []any{map[string]any{"name": "c", "image": "registry.k8s.io/pause:3.10",
		"resources": map[string]any{"requests": map[string]string{"cpu": allocatable(ctx, t, client, plat)}}}}}
	setUp(false)
	must(p.SetSchedulable(ctx, apps, false))
	must(pod("live-app", "fills", big))
	on("live-app", "fills", plat)
	must(pod("live-platform", "restarted", map[string]any{"containers": []any{map[string]any{"name": "c", "image": "registry.k8s.io/pause:3.10",
		"resources": map[string]any{"requests": map[string]string{"cpu": "900m"}}}}}))
	on("live-platform", "restarted", plat)
	must(p.SetSchedulable(ctx, apps, true))
	setUp(true)

	// The priority class gone, then the rules gone: pods still start. The
	// named pool's machine and the control plane's stay closed.
	must(client.Delete(ctx, priorityClassesPath+"/"+priorityApps))
	time.Sleep(2 * time.Second)
	must(pod("live-app", "no-class", nil))
	must(p.RemoveRules(ctx))
	state(false, reconcile.RulesMissing)
	time.Sleep(2 * time.Second)
	for _, n := range []string{"bare1", "bare2", "bare3", "bare4", "bare5", "bare6"} {
		must(pod("live-app", n, nil))
	}
	time.Sleep(3 * time.Second)
	got, err := p.ReadPlacement(ctx)
	must(err)
	for _, w := range got.Work {
		if strings.HasPrefix(w.Name, "bare") || w.Name == "no-class" {
			if w.Machine != plat && w.Machine != apps {
				t.Errorf("%s started on %q", w.Name, w.Machine)
			}
			if w.Placed || w.Prioritized {
				t.Errorf("%s says it was placed", w.Name)
			}
		}
	}

	// Strict, with the placing rules gone: an app without its pool is
	// refused; a platform service and a named pool's app aren't.
	must(p.EnsureRules(ctx, true))
	must(p.removeRules(ctx, p.placeRules()))
	time.Sleep(3 * time.Second)
	if err := pod("live-app", "refused", nil); err == nil || !strings.Contains(err.Error(), "node pool") {
		t.Errorf("an app without its pool: %v", err)
	}
	if err := pod("live-builds", "refused", nil); err == nil {
		t.Error("a build without its pool wasn't refused")
	}
	must(pod("live-platform", "still-starts", nil))
	must(pod("live-own", "still-starts", nil))
	must(pod("live-app", "named2", map[string]any{"nodeSelector": map[string]string{kube.LabelServes + "gpu": "yes"},
		"tolerations": []any{map[string]any{"key": kube.LabelPool, "operator": "Exists"}}}))
	on("live-app", "named2", gpu)
}

func allocatable(ctx context.Context, t *testing.T, c *kube.Client, node string) string {
	t.Helper()
	o, err := c.Get(ctx, nodePath(node))
	if err != nil {
		t.Fatal(err)
	}
	var st nodeStatus
	if err := decode(o.Status, &st); err != nil {
		t.Fatal(err)
	}
	// All but half a processor.
	return fmt.Sprintf("%dm", quantity(st.Allocatable["cpu"], 1000)-500)
}
