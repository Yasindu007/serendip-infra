package sqlite_test

import (
	"context"
	"errors"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
	"github.com/serendip-infra/serendip-infra/core/store/storetest"
)

// An install from before pools: its workers become apps machines, its
// control plane needs nothing written, and an app called "apps" is no
// trouble (spec 041 T003).
func TestMigration0032_PutsMachinesInPools(t *testing.T) {
	db := openMigrated(t)
	ctx := context.Background()
	for _, q := range []string{`DELETE FROM resources WHERE kind = 'NodePool'`, `DELETE FROM schema_migrations WHERE version = 32`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	nodes := sqlite.NewNodeStores(db, nil).Nodes
	want := map[string]string{}
	for _, n := range []struct {
		name       string
		role       resource.NodeRole
		phase      resource.NodePhase
		spec, pool string
	}{
		{"m1", resource.NodeRoleControlPlane, resource.NodeJoined, "", resource.PoolControlPlane},
		{"w1", resource.NodeRoleWorker, resource.NodeJoined, resource.PoolApps, resource.PoolApps},
		{"w2", resource.NodeRoleWorker, resource.NodeDraining, resource.PoolApps, resource.PoolApps},
		{"asking", "", resource.NodeRequested, "", ""},
		{"hardware only", "", "", "", ""},
	} {
		got, err := nodes.Create(ctx, resource.Node{Metadata: resource.Metadata{Name: n.name}, Spec: resource.NodeSpec{Role: n.role}, Status: resource.NodeStatus{Phase: n.phase}})
		if err != nil {
			t.Fatal(err)
		}
		want[got.Metadata.ID] = n.spec + "|" + n.pool
	}
	if _, err := sqlite.NewStore[resource.ApplicationSpec, resource.ApplicationStatus](db, resource.KindApplication).
		Create(ctx, resource.Application{Metadata: resource.Metadata{ID: "apps", Name: "apps"}}); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second is a no-op
		if err := sqlite.Migrate(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	for id, w := range want {
		if n, err := nodes.Get(ctx, id); err != nil || n.Spec.Pool+"|"+n.Spec.PoolID() != w {
			t.Errorf("%s: %q in %q, %v; want %s", n.Metadata.Name, n.Spec.Pool, n.Spec.PoolID(), err, w)
		}
	}
	pools, err := sqlite.NewNodeStores(db, nil).Pools.List(ctx, store.ListOptions{})
	if err != nil || len(pools) != 3 {
		t.Fatalf("%d pools, %v", len(pools), err)
	}
	for _, p := range pools {
		if !resource.BuiltInPool(p.Metadata.ID) || p.Metadata.Name != resource.BuiltInPoolName(p.Metadata.ID) || p.Metadata.CreatedAt.IsZero() ||
			p.Spec.Borrows != (p.Metadata.ID == resource.PoolApps) {
			t.Errorf("pool %+v", p)
		}
		if err := resource.ValidateNodePool(p.Metadata, p.Spec); err != nil {
			t.Errorf("%s: %v", p.Metadata.Name, err)
		}
	}
}

func TestNodePoolDeleteGuard(t *testing.T) {
	db := openMigrated(t)
	ctx := context.Background()
	s := sqlite.NewNodeStores(db, nil)
	if err := s.Pools.Delete(storetest.Approved(ctx, resource.KindNodePool, resource.PoolPlatform, false), resource.PoolPlatform, false); !errors.Is(err, store.ErrInUse) {
		t.Errorf("deleting a built-in pool: %v", err)
	}
	pool, err := s.Pools.Create(ctx, resource.NodePool{Metadata: resource.Metadata{Name: "gpu"}, Spec: resource.NodePoolSpec{Role: resource.PoolRoleApps}})
	if err != nil {
		t.Fatal(err)
	}
	id := pool.Metadata.ID
	if _, err := s.Pools.Create(ctx, resource.NodePool{Metadata: resource.Metadata{Name: "gpu"}, Spec: pool.Spec}); !errors.Is(err, store.ErrDuplicate) {
		t.Errorf("a second pool of that name: %v", err)
	}
	envs := sqlite.NewStore[resource.EnvironmentSpec, resource.EnvironmentStatus](db, resource.KindEnvironment)
	comps := sqlite.NewStore[resource.ComponentSpec, resource.ComponentStatus](db, resource.KindComponent)
	approvals := sqlite.NewStore[resource.ApprovalSpec, resource.ApprovalStatus](db, resource.KindApproval)
	refused := func(what string) {
		t.Helper()
		if err := s.Pools.Delete(storetest.Approved(ctx, resource.KindNodePool, id, false), id, false); !errors.Is(err, store.ErrInUse) {
			t.Errorf("deleted with %s: %v", what, err)
		}
	}
	n, err := s.Nodes.Create(ctx, resource.Node{Metadata: resource.Metadata{Name: "w1"}, Spec: resource.NodeSpec{Role: resource.NodeRoleWorker, Pool: id}, Status: resource.NodeStatus{Phase: resource.NodeJoined}})
	if err != nil {
		t.Fatal(err)
	}
	refused("a machine")
	n.Status.Phase = resource.NodeRemoved
	if _, err := s.Nodes.Update(ctx, n); err != nil {
		t.Fatal(err)
	}
	e, err := envs.Create(ctx, resource.Environment{Metadata: resource.Metadata{Name: "prod"}, Spec: resource.EnvironmentSpec{Pool: id}})
	if err != nil {
		t.Fatal(err)
	}
	refused("an Environment")
	if err := envs.Delete(storetest.Approved(ctx, resource.KindEnvironment, e.Metadata.ID, false), e.Metadata.ID, false); err != nil {
		t.Fatal(err)
	}
	c, err := comps.Create(ctx, resource.Component{Metadata: resource.Metadata{Name: "web"}, Spec: resource.ComponentSpec{Pool: id}})
	if err != nil {
		t.Fatal(err)
	}
	refused("a Component")
	if err := comps.Delete(storetest.Approved(ctx, resource.KindComponent, c.Metadata.ID, false), c.Metadata.ID, false); err != nil {
		t.Fatal(err)
	}
	a, err := approvals.Create(ctx, resource.Approval{Metadata: resource.Metadata{Name: "move"}, Spec: resource.ApprovalSpec{Action: resource.ApprovalAction{Verb: resource.ApprovalVerbMovePool, Pool: id}},
		Status: resource.ApprovalStatus{Phase: resource.ApprovalPending}})
	if err != nil {
		t.Fatal(err)
	}
	refused("a move waiting")
	a.Status.Phase = resource.ApprovalRejected
	if _, err := approvals.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Pools.Delete(storetest.Approved(ctx, resource.KindNodePool, id, false), id, false); err != nil {
		t.Errorf("an unused pool: %v", err)
	}
}
