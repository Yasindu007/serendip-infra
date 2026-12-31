package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/api"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

func poolBody(name string, spec map[string]any) map[string]any {
	return map[string]any{"metadata": map[string]any{"name": name}, "spec": spec}
}

func (w *nodeWorld) pool(token, name string, spec map[string]any, want int) resource.NodePool {
	w.t.Helper()
	got := w.do(token, http.MethodPost, "/v1/nodepools", poolBody(name, spec))
	if got.Code != want {
		w.t.Fatalf("POST pool %s %v: %d, want %d (%s)", name, spec, got.Code, want, got.Body)
	}
	var p resource.NodePool
	if want < 300 {
		if err := json.Unmarshal(got.Body.Bytes(), &p); err != nil {
			w.t.Fatal(err)
		}
	}
	return p
}

// Spec 041 T003: a new pool is for apps and doesn't borrow until it's told
// to; nothing makes the control plane, or any other pool, lend.
func TestNodePools_WhoWritesAndWhat(t *testing.T) {
	w := newNodeWorld(t)
	for _, tok := range []string{"tok-admin", "tok-reader", "tok-contrib", "tok-agent"} {
		w.pool(tok, "gpu", nil, http.StatusForbidden)
	}
	gpu := w.pool("tok-owner", "gpu", nil, http.StatusCreated)
	if gpu.Spec.Role != resource.PoolRoleApps || gpu.Spec.Borrows {
		t.Errorf("a new pool: %+v", gpu.Spec)
	}
	w.pool("tok-owner", "gpu", nil, http.StatusConflict)
	w.pool("tok-owner", "second", map[string]any{"role": "controlPlane"}, http.StatusBadRequest)
	w.pool("tok-owner", "second", map[string]any{"role": "platform"}, http.StatusBadRequest)
	w.pool("tok-owner", "Not A Label", nil, http.StatusBadRequest)

	path := func(id string) string { return "/v1/nodepools/" + id }
	put := func(id, name string, spec map[string]any, want int) {
		t.Helper()
		b := poolBody(name, spec)
		var now resource.NodePool
		if err := json.Unmarshal(w.do("tok-owner", http.MethodGet, path(id), nil).Body.Bytes(), &now); err != nil {
			t.Fatal(err)
		}
		b["metadata"].(map[string]any)["resourceVersion"] = now.Metadata.ResourceVersion
		if got := w.do("tok-owner", http.MethodPut, path(id), b); got.Code != want {
			t.Errorf("PUT %s %v: %d, want %d (%s)", id, spec, got.Code, want, got.Body)
		}
	}
	put(resource.PoolControlPlane, "control-plane", map[string]any{"borrows": true}, http.StatusBadRequest)
	put(resource.PoolPlatform, "platform", map[string]any{"borrows": true}, http.StatusBadRequest)
	put(resource.PoolControlPlane, "control-plane", map[string]any{"role": "platform"}, http.StatusBadRequest)
	put(resource.PoolApps, "apps", map[string]any{"role": "platform"}, http.StatusBadRequest)
	put(resource.PoolApps, "work", map[string]any{"borrows": false}, http.StatusBadRequest)
	put(resource.PoolApps, "apps", map[string]any{"borrows": false}, http.StatusOK)
	put(gpu.Metadata.ID, "gpu", map[string]any{"borrows": true}, http.StatusOK)

	w.expect("tok-reader", http.MethodGet, path(gpu.Metadata.ID), nil, http.StatusOK)
	w.expect("tok-owner", http.MethodDelete, path(resource.PoolApps), nil, http.StatusConflict)
	w.expect("tok-owner", http.MethodDelete, path(gpu.Metadata.ID), nil, http.StatusNoContent)
}

func movePool(node, pool, reason string) map[string]any {
	b := nodeVerb(resource.ApprovalVerbMovePool, resource.KindNode, node, reason)
	b["action"].(map[string]any)["pool"] = pool
	return b
}

func TestNodePools_MovingAMachine(t *testing.T) {
	w := newNodeWorld(t, api.WithNodeCluster(api.NodeCluster{
		Pods: func(context.Context, string) ([]string, error) { return []string{"dp-shop/web-1"}, nil },
		LocalVolumes: func(context.Context, string) ([]reconcile.VolumeRef, error) {
			return nil, nil
		},
	}))
	// The control plane's machine, alone or not, has no pool to choose.
	w.request("tok-owner", movePool(w.primary, resource.PoolPlatform, ""), http.StatusConflict)
	w.request("tok-owner", movePool(w.worker, resource.PoolControlPlane, ""), http.StatusConflict)
	w.request("tok-owner", movePool(w.worker, resource.PoolApps, ""), http.StatusConflict) // there already
	w.request("tok-owner", movePool(w.worker, "gone", ""), http.StatusConflict)
	w.request("tok-owner", movePool(w.asking, resource.PoolPlatform, ""), http.StatusConflict)
	w.request("tok-admin", movePool(w.worker, resource.PoolPlatform, "why"), http.StatusForbidden)

	a := w.request("tok-agent", movePool(w.worker, resource.PoolPlatform, "room for builds"), http.StatusCreated)
	if a.Status.Phase != resource.ApprovalPending {
		t.Errorf("an assistant's move is %s, not waiting for a person", a.Status.Phase)
	}
	pv := a.Status.Preview
	if pv == nil || len(pv.Pods) != 1 || !strings.Contains(pv.Consequence, "from the apps pool to the platform pool") ||
		!strings.Contains(pv.Consequence, "borrow the platform pool's machines") {
		t.Errorf("preview %+v", pv)
	}
	if n := w.node(w.worker); n.Spec.Pool != "" {
		t.Errorf("the request alone moved it to %q", n.Spec.Pool)
	}

	join := nodeVerb(resource.ApprovalVerbJoin, resource.KindNode, w.asking, "")
	act := join["action"].(map[string]any)
	act["role"], act["address"], act["pool"] = "worker", "192.168.1.24", resource.PoolPlatform
	if pv := w.request("tok-owner", join, http.StatusCreated).Status.Preview; pv == nil || !strings.Contains(pv.Consequence, "in the platform pool") {
		t.Errorf("join preview %+v", pv)
	}
}

// The machine's own request names the recommended pool. A person's approval
// that names none is for that request, not a second one; another pool is.
func TestNodePools_JoinDecidesTheFiledRequest(t *testing.T) {
	w := newNodeWorld(t)
	join := func(pool string) map[string]any {
		b := nodeVerb(resource.ApprovalVerbJoin, resource.KindNode, w.asking, "why")
		act := b["action"].(map[string]any)
		act["role"], act["address"] = "worker", "192.168.1.24"
		if pool != "" {
			act["pool"] = pool
		}
		return b
	}
	filed := w.request("tok-agent", join(resource.PoolPlatform), http.StatusCreated)
	if got := w.request("tok-owner", join(""), http.StatusOK); got.Metadata.ID != filed.Metadata.ID {
		t.Errorf("a second approval %s beside %s", got.Metadata.ID, filed.Metadata.ID)
	}
	if got := w.request("tok-owner", join(resource.PoolApps), http.StatusCreated); got.Metadata.ID == filed.Metadata.ID {
		t.Error("asking for another pool answered the request for the first")
	}
}

// An app or an Environment asks for a pool for apps that whoever asks may read.
func TestNodePools_AskingForOne(t *testing.T) {
	w := newNodeWorld(t)
	gpu := w.pool("tok-owner", "gpu", nil, http.StatusCreated).Metadata.ID
	env := func(tok, name, pool string, want int) {
		t.Helper()
		b := poolBody(name, map[string]any{"pool": pool})
		b["metadata"].(map[string]any)["ownerRefs"] = []map[string]any{{"kind": "Project", "id": w.id["projA"]}}
		if got := w.do(tok, http.MethodPost, "/v1/environments", b); got.Code != want {
			t.Errorf("%s asks for %q: %d, want %d (%s)", name, pool, got.Code, want, got.Body)
		}
	}
	env("tok-owner", "e1", gpu, http.StatusCreated)
	env("tok-owner", "e2", resource.PoolApps, http.StatusCreated)
	env("tok-owner", "e3", resource.PoolPlatform, http.StatusBadRequest)
	env("tok-owner", "e4", resource.PoolControlPlane, http.StatusBadRequest)
	env("tok-owner", "e5", "gone", http.StatusBadRequest)
	env("tok-owner", "e6", "a b", http.StatusBadRequest)
	env("tok-contrib", "e7", gpu, http.StatusForbidden) // may write in the Project, may not read the pool
	env("tok-contrib", "e8", "gone", http.StatusForbidden)
	env("tok-contrib", "e9", "", http.StatusCreated)

	comp := func(tok, name, pool string, want int) {
		t.Helper()
		b := poolBody(name, map[string]any{"image": "nginx:1", "pool": pool})
		b["metadata"].(map[string]any)["ownerRefs"] = []map[string]any{{"kind": "Application", "id": w.id["app"]}}
		if got := w.do(tok, http.MethodPost, "/v1/components", b); got.Code != want {
			t.Errorf("Component %s asks for %q: %d, want %d (%s)", name, pool, got.Code, want, got.Body)
		}
	}
	comp("tok-owner", "c1", gpu, http.StatusCreated)
	comp("tok-owner", "c2", resource.PoolPlatform, http.StatusBadRequest)
	comp("tok-contrib", "c3", gpu, http.StatusForbidden)
	// A pool in use stays.
	w.expect("tok-owner", http.MethodDelete, "/v1/nodepools/"+gpu, nil, http.StatusConflict)
}
