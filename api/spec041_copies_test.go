package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/api"
	"github.com/serendip-infra/serendip-infra/core/identity"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
	"github.com/serendip-infra/serendip-infra/core/template"
)

// twoByDefault marks an Environment as production, and opens the app to the outside,
// so a new Deployment there gets two copies.
func (d *deployWorld) twoByDefault(t *testing.T, env string) {
	t.Helper()
	ctx := context.Background()
	d.appsOn(t, 2)
	envs := sqlite.NewStore[resource.EnvironmentSpec, resource.EnvironmentStatus](d.db, resource.KindEnvironment)
	e, err := envs.Get(ctx, env)
	if err != nil {
		t.Fatal(err)
	}
	e.Spec.Production = true
	if _, err := envs.Update(ctx, e); err != nil {
		t.Fatal(err)
	}
	comps := sqlite.NewStore[resource.ComponentSpec, resource.ComponentStatus](d.db, resource.KindComponent)
	c, err := comps.Get(ctx, d.web)
	if err != nil {
		t.Fatal(err)
	}
	c.Spec.Ports = []resource.ComponentPort{{Name: "http", Port: 80, Expose: true}}
	if _, err := comps.Update(ctx, c); err != nil {
		t.Fatal(err)
	}
}

// Spec 041 T007: an app that can't run beside itself is promoted with one
// copy from its first moment, not set back from two.
func TestPromote_SaysHowManyCopies(t *testing.T) {
	for name, tt := range map[string]struct {
		asked any // nil for nothing said
		want  float64
	}{"the default": {nil, 2}, "one asked for": {1, 1}} {
		t.Run(name, func(t *testing.T) {
			d := newDeployWorld(t, api.WithConfigSchemas(anyConfig{}))
			d.twoByDefault(t, d.staging)
			dev := decodeDeployment(t, d.do("tok-devops", http.MethodPost, "/v1/deployments", d.deployment(d.dev, "")).Body.Bytes())
			d.running(t, dev.Metadata.ID, "cmp-web-r1")
			promote := func(replicas any, want int) string {
				t.Helper()
				body := map[string]any{"to": d.staging}
				if replicas != nil {
					body["replicas"] = replicas
				}
				got := d.do("tok-devops", http.MethodPost, "/v1/deployments/"+dev.Metadata.ID+"/promote", body)
				if got.Code != want {
					t.Fatalf("replicas %v: %d, want %d (%s)", replicas, got.Code, want, got.Body)
				}
				return got.Body.String()
			}
			promote(0, http.StatusBadRequest)
			promote(-1, http.StatusBadRequest)
			first := decodeDeployment(t, []byte(promote(tt.asked, http.StatusCreated)))
			if n := first.Spec.Overrides.Config["replicas"]; n != tt.want {
				t.Errorf("replicas %v, want %v", n, tt.want)
			}
			// The same request again changes nothing; another number isn't a
			// promotion's to set.
			if again := decodeDeployment(t, []byte(promote(tt.asked, http.StatusOK))); again.Metadata.ResourceVersion != first.Metadata.ResourceVersion {
				t.Error("a repeat wrote something")
			}
			if said := promote(3, http.StatusConflict); !strings.Contains(said, first.Metadata.ID) {
				t.Errorf("the refusal doesn't name the Deployment: %s", said)
			}
			// The next release keeps what was asked for.
			d.running(t, dev.Metadata.ID, "cmp-web-r2")
			if next := decodeDeployment(t, []byte(promote(nil, http.StatusOK))); next.Spec.Release != "cmp-web-r2" || next.Spec.Overrides.Config["replicas"] != tt.want {
				t.Errorf("the next promotion: %+v", next.Spec)
			}
		})
	}
}

// A Deployment that says nothing runs one copy, so promoting with one again is
// no conflict: a script may always say it.
func TestPromote_OneCopyWhereNothingWasSaid(t *testing.T) {
	d := newDeployWorld(t)
	dev := decodeDeployment(t, d.do("tok-devops", http.MethodPost, "/v1/deployments", d.deployment(d.dev, "")).Body.Bytes())
	path := "/v1/deployments/" + dev.Metadata.ID + "/promote"
	d.running(t, dev.Metadata.ID, "cmp-web-r1")
	d.expect("tok-devops", http.MethodPost, path, map[string]any{"to": d.staging}, http.StatusCreated)
	d.running(t, dev.Metadata.ID, "cmp-web-r2")
	got := d.do("tok-devops", http.MethodPost, path, map[string]any{"to": d.staging, "replicas": 1})
	if got.Code != http.StatusOK || decodeDeployment(t, got.Body.Bytes()).Spec.Release != "cmp-web-r2" {
		t.Errorf("%d %s", got.Code, got.Body)
	}
	d.expect("tok-devops", http.MethodPost, path, map[string]any{"to": d.staging, "replicas": 2}, http.StatusConflict)
}

// A template's new apps too.
func TestTemplateCreate_SaysHowManyCopies(t *testing.T) {
	w := newWorld026(t, api.WithConfigSchemas(anyConfig{}))
	w.twoByDefault(t, w.dev)
	body := func(prefix string, more map[string]any) map[string]any {
		b := map[string]any{"application": w.app, "prefix": prefix, "environment": w.dev}
		for k, v := range more {
			b[k] = v
		}
		return b
	}
	copies := func(b map[string]any) any {
		t.Helper()
		raw, _ := w.use(t, "tok-owner", template.WebServerID, "create", b, http.StatusCreated)
		var got created027
		if err := json.Unmarshal(raw, &got); err != nil || len(got.Deployments) != 1 {
			t.Fatalf("%v: %s", err, raw)
		}
		return got.Deployments[0].Spec.Overrides.Config["replicas"]
	}
	if n := copies(body("a-", nil)); n != float64(2) {
		t.Errorf("the default: %v", n)
	}
	if n := copies(body("b-", map[string]any{"replicas": 1})); n != float64(1) {
		t.Errorf("one asked for: %v", n)
	}
	for name, b := range map[string]map[string]any{
		"none":              body("c-", map[string]any{"replicas": 0}),
		"nowhere to run it": {"application": w.app, "prefix": "c-", "replicas": 1},
	} {
		if raw, _ := w.use(t, "tok-owner", template.WebServerID, "create", b, http.StatusBadRequest); !strings.Contains(string(raw), `"field":"replicas"`) {
			t.Errorf("%s: %s", name, raw)
		}
	}
}

// T007's Verify line: an assistant reads pools and asks; nothing it does
// changes one, or a machine's, whoever it acts for.
func TestNodePools_AnAssistantOnlyAsks(t *testing.T) {
	people["tok-owner-ai"] = identity.Principal{Subject: "sub-owner", Name: "owner", Via: "serendip-mcp"}
	t.Cleanup(func() { delete(people, "tok-owner-ai") })
	w := newNodeWorld(t, api.WithNodeCluster(api.NodeCluster{HeldVolumes: func(context.Context, string) ([]reconcile.VolumeRef, error) { return nil, nil }}))
	gpu := w.pool("tok-owner", "gpu", nil, http.StatusCreated).Metadata.ID
	for _, tok := range []string{"tok-agent", "tok-owner-ai"} { // an agent, and an Owner's assistant
		w.expect(tok, http.MethodGet, "/v1/nodepools", nil, http.StatusOK)
		w.expect(tok, http.MethodGet, "/v1/nodepools/"+gpu, nil, http.StatusOK)
		w.pool(tok, "second", nil, http.StatusForbidden)
		for _, id := range []string{gpu, resource.PoolApps} {
			name := "gpu"
			if id == resource.PoolApps {
				name = "apps"
			}
			w.expect(tok, http.MethodPut, "/v1/nodepools/"+id, poolBody(name, map[string]any{"role": "apps", "borrows": id == gpu}), http.StatusForbidden)
		}
		if got := w.do(tok, http.MethodDelete, "/v1/nodepools/"+gpu, nil); got.Code < 400 {
			t.Errorf("%s deleted a pool: %d %s", tok, got.Code, got.Body)
		}
		a := w.request(tok, movePool(w.worker, gpu, "room for "+tok), http.StatusCreated)
		if a.Status.Phase != resource.ApprovalPending {
			t.Errorf("%s: the move is %s, not waiting for a person", tok, a.Status.Phase)
		}
		if got := w.do(tok, http.MethodPost, "/v1/approvals/"+a.Metadata.ID+"/approve", map[string]any{}); got.Code != http.StatusForbidden {
			t.Errorf("%s approves its own: %d %s", tok, got.Code, got.Body)
		}
		w.expect("tok-owner", http.MethodPost, "/v1/approvals/"+a.Metadata.ID+"/reject", map[string]any{}, http.StatusOK)
		// Nor by writing the machine itself.
		n := w.node(w.worker)
		n.Spec.Pool = gpu
		if got := w.do(tok, http.MethodPut, "/v1/nodes/"+w.worker, n); got.Code < 400 {
			t.Errorf("%s wrote the machine's pool: %d %s", tok, got.Code, got.Body)
		}
	}
	if n := w.node(w.worker); n.Spec.Pool != "" {
		t.Errorf("the machine is in %q", n.Spec.Pool)
	}
	var pool resource.NodePool
	if err := json.Unmarshal(w.do("tok-owner", http.MethodGet, "/v1/nodepools/"+gpu, nil).Body.Bytes(), &pool); err != nil || pool.Spec.Borrows {
		t.Errorf("the pool: %+v %v", pool, err)
	}
}
