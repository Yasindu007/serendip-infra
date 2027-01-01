package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/api"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
)

// appsOn sets how many of the apps pool's machines are on.
func (d *deployWorld) appsOn(t *testing.T, n int) {
	t.Helper()
	pools := sqlite.NewNodeStores(d.db, nil).Pools
	p, err := pools.Get(context.Background(), resource.PoolApps)
	if err != nil {
		t.Fatal(err)
	}
	p.Status.On = n
	if _, err := pools.Update(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

// A new production app that answers requests gets two copies where two
// machines run apps, and what anybody asked for stays.
func TestDeployments_TwoCopiesByDefault(t *testing.T) {
	type with struct {
		production, port bool
		on               int
		config           map[string]any
	}
	for name, tt := range map[string]struct {
		with
		want any
	}{
		"production":         {with{true, true, 2, nil}, float64(2)},
		"one asked for":      {with{true, true, 2, map[string]any{"replicas": 1}}, float64(1)},
		"another setting":    {with{true, true, 2, map[string]any{"imagePullPolicy": "Always"}}, float64(2)},
		"one machine":        {with{true, true, 1, nil}, nil},
		"not production":     {with{false, true, 2, nil}, nil},
		"answers no request": {with{true, false, 2, nil}, nil},
		"not open":           {with{true, true, 2, nil}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			d := newDeployWorld(t, api.WithConfigSchemas(anyConfig{}))
			ctx := context.Background()
			d.appsOn(t, tt.on)
			envs := sqlite.NewStore[resource.EnvironmentSpec, resource.EnvironmentStatus](d.db, resource.KindEnvironment)
			env, err := envs.Get(ctx, d.dev)
			if err != nil {
				t.Fatal(err)
			}
			env.Spec.Production = tt.production
			if _, err := envs.Update(ctx, env); err != nil {
				t.Fatal(err)
			}
			if tt.port {
				comps := sqlite.NewStore[resource.ComponentSpec, resource.ComponentStatus](d.db, resource.KindComponent)
				c, err := comps.Get(ctx, d.web)
				if err != nil {
					t.Fatal(err)
				}
				c.Spec.Ports = []resource.ComponentPort{{Name: "http", Port: 80, Expose: name != "not open"}}
				if _, err := comps.Update(ctx, c); err != nil {
					t.Fatal(err)
				}
			}
			body := d.deployment(d.dev, "")
			if tt.config != nil {
				body["spec"].(map[string]any)["overrides"] = map[string]any{"config": tt.config}
			}
			got := d.do("tok-owner", http.MethodPost, "/v1/deployments", body)
			if got.Code != http.StatusCreated {
				t.Fatalf("%d %s", got.Code, got.Body)
			}
			dep := decodeDeployment(t, got.Body.Bytes())
			if n := dep.Spec.Overrides.Config["replicas"]; n != tt.want {
				t.Errorf("replicas %v, want %v", n, tt.want)
			}
			// It's only the start: taking it away later is the person's.
			if tt.want == float64(2) {
				dep.Spec.Overrides.Config = nil
				up := d.do("tok-owner", http.MethodPut, "/v1/deployments/"+dep.Metadata.ID, dep)
				if up.Code != http.StatusOK || decodeDeployment(t, up.Body.Bytes()).Spec.Overrides.Config["replicas"] != nil {
					t.Errorf("an update: %d %s", up.Code, up.Body)
				}
			}
		})
	}
}

type anyConfig struct{}

func (anyConfig) ConfigSchemas(context.Context, resource.Component) (reconcile.ConfigSchemas, error) {
	return reconcile.ConfigSchemas{Environment: json.RawMessage(`{"type":"object"}`)}, nil
}

type onePlacer struct {
	reconcile.Placer
	in    reconcile.PlacementInCluster
	reads int
}

func (p *onePlacer) ReadPlacement(context.Context) (reconcile.PlacementInCluster, error) {
	p.reads++
	return p.in, nil
}

// What a failure does is said to those who may read the app, or the machine.
func TestFailures_WhoSeesWhat(t *testing.T) {
	placer := &onePlacer{in: reconcile.PlacementInCluster{Work: []reconcile.PlacedWork{
		{Namespace: "a", Name: "web-1", App: "web", Component: "web", Environment: "dev", Pool: "apps", Machine: "box-2", Away: 5 * time.Minute},
	}}}
	cluster := api.NodeCluster{PlatformWorkloads: func(context.Context) ([]reconcile.WorkloadPlacement, error) {
		return []reconcile.WorkloadPlacement{{Packages: []string{"gateway"}, Workload: "g/g", Nodes: []string{"box-2"}}, {Packages: []string{"secrets"}, Workload: "s/s", Nodes: []string{"box-1", "box-2"}}}, nil
	}, Failures: new(reconcile.Failures)}
	d := newDeployWorld(t, api.WithNodeCluster(cluster))
	ctx := context.Background()
	created := d.do("tok-owner", http.MethodPost, "/v1/deployments", d.deployment(d.dev, ""))
	id := decodeDeployment(t, created.Body.Bytes()).Metadata.ID
	ns := sqlite.NewNodeStores(d.db, nil)
	*cluster.Failures = *reconcile.NewFailures(ns.Pools, ns.Nodes, placer, func(context.Context, string, string) (string, error) { return id, nil })
	var worker string
	for name, role := range map[string]resource.NodeRole{"box-1": resource.NodeRoleControlPlane, "box-2": resource.NodeRoleWorker} {
		n, err := ns.Nodes.Create(ctx, resource.Node{Metadata: resource.Metadata{Name: name}, Spec: resource.NodeSpec{Role: role},
			Status: resource.NodeStatus{Phase: resource.NodeJoined, Primary: name == "box-1", ClusterName: name, Ready: "True"}})
		if err != nil {
			t.Fatal(err)
		}
		if name == "box-2" {
			worker = n.Metadata.ID
		}
	}
	get := func(token, path string, want int) string {
		t.Helper()
		got := d.do(token, http.MethodGet, path, nil)
		if got.Code != want {
			t.Fatalf("%s %s: %d, want %d (%s)", token, path, got.Code, want, got.Body)
		}
		return got.Body.String()
	}
	if got := get("tok-owner", "/v1/failures", 200); strings.TrimSpace(got) != "[]" || placer.reads != 0 {
		t.Errorf("with all on: %s, %d reads of the cluster", got, placer.reads)
	}
	n, err := ns.Nodes.Get(ctx, worker)
	if err != nil {
		t.Fatal(err)
	}
	n.Status.Ready = "Unknown"
	if _, err := ns.Nodes.Update(ctx, n); err != nil {
		t.Fatal(err)
	}
	if got := get("tok-reader", "/v1/failures", 200); !strings.Contains(got, id) || !strings.Contains(got, "box-2 is off") {
		t.Errorf("now, to a reader of the app: %s", got)
	}
	if got := get("tok-nobody", "/v1/failures", 200); strings.TrimSpace(got) != "[]" {
		t.Errorf("now, to somebody else: %s", got)
	}

	if got := get("tok-reader", "/v1/deployments/"+id+"/failure", 200); !strings.Contains(got, `"outcome":"waitsForMachine"`) && !strings.Contains(got, `"outcome":"startsAgain"`) {
		t.Errorf("one app: %s", got)
	}
	get("tok-reader", "/v1/nodes/"+worker+"/failure", 403)
	if got := get("tok-owner", "/v1/nodes/"+worker+"/failure", 200); !strings.Contains(got, "1 app has a copy here, and 1 of them stop") ||
		!strings.Contains(got, `"services":["gateway"]`) || !strings.Contains(got, id) || strings.Contains(got, "Serendip itself") {
		t.Errorf("one machine: %s", got)
	}
	if got := get("tok-reader", "/v1/environments/"+d.dev+"/copies", 200); !strings.Contains(got, `"copies":1`) || !strings.Contains(got, "isn't marked as production") {
		t.Errorf("the default: %s", got)
	}
	if placer.reads != 1 {
		t.Errorf("%d reads of the cluster for everybody's questions in ten seconds", placer.reads)
	}
}
