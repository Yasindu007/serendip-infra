package topology_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// workers adds n joined workers to a pool, named after it.
func workers(inv *topology.Inventory, pool string, n int) {
	for range n {
		i := len(inv.Nodes) + 1
		w := node(fmt.Sprintf("%s-%d", pool, i), resource.NodeRoleWorker, fmt.Sprintf("10.10.0.%d/24", 10+i), 8, "ssd")
		w.Pool = pool
		inv.Nodes = append(inv.Nodes, w)
	}
}

// left counts the workers left in each pool once the plan is done.
func left(inv topology.Inventory, p resource.TopologyPlanSpec) map[string]int {
	out := map[string]int{}
	for _, n := range inv.Nodes {
		if n.Role == resource.NodeRoleWorker && !slices.ContainsFunc(p.Steps, func(s resource.PlanStep) bool { return s.Action == resource.PlanPromote && s.NodeID == n.ID }) {
			out[n.Pool]++
		}
	}
	return out
}

// Spec 041 T008: joined workers alone make three members, and the five-
// and seven-machine layouts come out of it.
func TestPlanPromote_Layouts(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		apps, platform               int
		wantApps, wantPlatform, want int // want: promotions
	}{
		{"three machines: all of them members, as small-3", 2, 0, 0, 0, 2},
		{"four, all apps", 3, 0, 1, 0, 2},
		{"four, one platform: apps keep a machine of their own", 2, 1, 1, 0, 2},
		{"five: 3, 1 and 1", 3, 1, 1, 1, 2},
		{"five: 3, 1 and 1, from two and two", 2, 2, 1, 1, 2},
		{"seven: 3, 2 and 2", 4, 2, 2, 2, 2},
		{"seven, before the pools are given", 6, 0, 4, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := oneNode()
			workers(&inv, resource.PoolApps, tc.apps)
			workers(&inv, resource.PoolPlatform, tc.platform)
			p, err := topology.PlanPromote(inv)
			if err != nil {
				t.Fatal(err)
			}
			if got := left(inv, p); got[resource.PoolApps] != tc.wantApps || got[resource.PoolPlatform] != tc.wantPlatform {
				t.Errorf("left %v, want %d for apps and %d for the platform: %s", got, tc.wantApps, tc.wantPlatform, stepList(p))
			}
			if err := resource.ValidateTopologyPlan(resource.Metadata{}, p); err != nil {
				t.Error(err)
			}
			// Nothing empties a machine while there are two members.
			var got []resource.PlanAction
			for _, s := range p.Steps {
				got = append(got, s.Action)
			}
			if want := []resource.PlanAction{resource.PlanSnapshotObjects, resource.PlanBackupDatastore, resource.PlanConvertDatastore, resource.PlanCompareObjects,
				resource.PlanRefreshWatchers, resource.PlanDrain, resource.PlanPromote, resource.PlanPromote, resource.PlanFinalCheck}; !slices.Equal(got, want) {
				t.Errorf("steps %v", got)
			}
			if p.Steps[5].NodeID != p.Steps[7].NodeID || p.Steps[6].NodeID == p.Steps[7].NodeID {
				t.Errorf("the machine emptied ahead must be the second promoted: %s", stepList(p))
			}
			if !strings.Contains(p.Steps[6].Risk, "stops if either is lost") {
				t.Errorf("the first promotion's risk: %q", p.Steps[6].Risk)
			}
		})
	}
}

func TestPlanPromote_WhatItLeavesOut(t *testing.T) {
	inv := oneNode()
	workers(&inv, resource.PoolApps, 6)
	inv.Nodes[1].Volumes = []string{"shop/data-db-0"}
	inv.Nodes[2].Cordoned = true
	inv.Nodes[3].Pool = "gpu"
	inv.Nodes[4].MemoryBytes = 2 * gib
	p, err := topology.PlanPromote(inv)
	if err != nil {
		t.Fatal(err)
	}
	why := p.Steps[6].Why
	for _, want := range []string{"shop/data-db-0", "is cordoned", "named pool", "memory"} {
		if !strings.Contains(why, want) {
			t.Errorf("the plan doesn't say %q: %q", want, why)
		}
	}
	for _, s := range p.Steps {
		if s.Action == resource.PlanPromote && s.NodeID != inv.Nodes[5].ID && s.NodeID != inv.Nodes[6].ID {
			t.Errorf("promoted %s", s.NodeID)
		}
	}
	// One machine less, and no plan: the refusal names the volume.
	inv.Nodes = inv.Nodes[:6]
	if _, err := topology.PlanPromote(inv); !errors.Is(err, topology.ErrRefused) || !strings.Contains(err.Error(), "shop/data-db-0") {
		t.Errorf("err %v", err)
	}
}

func TestPlanPromote_RefusalsAndNothing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		inv     func() topology.Inventory
		refused string // "" is nothing to plan
	}{
		{"one machine", oneNode, ""},
		{"two machines: two members are worse than one", twoNodes, ""},
		{"three members already", threeMembers, ""},
		{"a machine unhealthy", func() topology.Inventory {
			inv := oneNode()
			workers(&inv, resource.PoolApps, 3)
			inv.Nodes[3].Healthy = false
			return inv
		}, "unhealthy"},
		{"halfway, and its agent is silent", func() topology.Inventory {
			inv := oneNode()
			workers(&inv, resource.PoolApps, 3)
			inv.Unfinished = []topology.NodeView{inv.Nodes[3]}
			inv.Unfinished[0].Healthy = false
			inv.Nodes = inv.Nodes[:3]
			return inv
		}, "agent isn't connected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := topology.PlanPromote(tc.inv())
			if tc.refused == "" && !errors.Is(err, topology.ErrNothingToPlan) {
				t.Errorf("err %v, want nothing to plan", err)
			}
			if tc.refused != "" && (!errors.Is(err, topology.ErrRefused) || !strings.Contains(err.Error(), tc.refused)) {
				t.Errorf("err %v, want a refusal about %q", err, tc.refused)
			}
		})
	}
}

// After a stop at the second promotion the cluster has two members: the
// next plan finishes that machine, with a snapshot and no conversion, and
// a machine asking to join waits for it.
func TestPlanPromote_FinishesTheOneLeftHalfway(t *testing.T) {
	inv := twoNodes()
	inv.Nodes[1].Role, inv.Datastore = resource.NodeRoleControlPlane, resource.DatastoreReplicated
	workers(&inv, resource.PoolApps, 1)
	half := node("half", resource.NodeRoleWorker, "10.10.0.77/24", 8, "ssd")
	inv.Unfinished = []topology.NodeView{half}
	p, err := topology.PlanPromote(inv)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Steps) != 3 || p.Steps[0].Action != resource.PlanBackupDatastore || p.Steps[1].NodeID != "half" || !strings.Contains(p.Steps[1].Why, "goes on here") {
		t.Errorf("steps %s", stepList(p))
	}
	inv.Pending = []topology.NodeView{node("new", "", "10.10.0.88/24", 8, "ssd")}
	if rec := topology.Recommend(inv)[0]; rec.Plan != nil || !strings.Contains(strings.Join(rec.Reasons, " "), "half was being promoted") {
		t.Errorf("a new machine beside one halfway: %+v", rec)
	}
}

// Constitution 6: the approval never lets three members stand for the
// platform's or the apps' availability.
func TestPromotionConsequence(t *testing.T) {
	inv := oneNode()
	workers(&inv, resource.PoolApps, 2)
	workers(&inv, resource.PoolPlatform, 1)
	for want, promoted := range map[string][]string{
		"beside the control plane": {inv.Nodes[1].ID, inv.Nodes[3].ID},
		"left in the Apps pool":    {inv.Nodes[1].ID, inv.Nodes[2].ID},
		"run everything":           {inv.Nodes[1].ID, inv.Nodes[2].ID, inv.Nodes[3].ID},
	} {
		got := topology.PromotionConsequence(inv, promoted)
		if !strings.Contains(got, want) || !strings.Contains(got, "Only the Kubernetes control plane") || !strings.Contains(got, "sign-in, secrets and the gateway keep one copy") {
			t.Errorf("%v: %q", promoted, got)
		}
	}
}

// A demotion installs the machine again too, so a member with a volume's
// only copy isn't the one.
func TestPlanDown_KeepsVolumes(t *testing.T) {
	inv := threeMembers()
	four := node("d", resource.NodeRoleControlPlane, "10.10.0.44/24", 16, "nvme")
	inv.Nodes = append(inv.Nodes, four)
	p, err := topology.PlanDown(inv, "")
	if err != nil {
		t.Fatal(err)
	}
	weakest := p.Steps[0].NodeID
	for i := range inv.Nodes {
		if inv.Nodes[i].ID == weakest {
			inv.Nodes[i].Volumes = []string{"shop/data"}
		}
	}
	if p, err = topology.PlanDown(inv, ""); err != nil || p.Steps[0].NodeID == weakest {
		t.Errorf("demotes %v, %v", p.Steps, err)
	}
	for i := range inv.Nodes {
		inv.Nodes[i].Volumes = []string{"shop/data"}
	}
	if _, err := topology.PlanDown(inv, ""); !errors.Is(err, topology.ErrRefused) || !strings.Contains(err.Error(), "shop/data") {
		t.Errorf("err %v", err)
	}
}
