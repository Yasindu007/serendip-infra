package topology_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

func serviceNode(id string, pool string, mem int64) topology.NodeView {
	return topology.NodeView{ID: id, Role: resource.NodeRoleWorker, Pool: pool, Healthy: true, MemoryBytes: mem}
}

func moveInventory(pool ...topology.NodeView) topology.Inventory {
	p := topology.NodeView{ID: "cp-1", Role: resource.NodeRoleControlPlane, Primary: true, Healthy: true}
	return topology.Inventory{Version: "1", Nodes: append([]topology.NodeView{p, serviceNode("app-1", resource.PoolApps, 8<<30)}, pool...)}
}

func TestPlanMoveServices(t *testing.T) {
	small, big := serviceNode("plat-1", resource.PoolPlatform, 8<<30), serviceNode("plat-2", resource.PoolPlatform, 16<<30)
	sick := big
	sick.Healthy = false
	closed := small
	closed.Cordoned = true
	at := func(ms ...string) []topology.ServicePlace {
		var out []topology.ServicePlace
		for i, m := range ms {
			out = append(out, topology.ServicePlace{Name: string(rune('a' + i)), Title: "T", Machine: m})
		}
		return out
	}
	tests := []struct {
		name     string
		inv      topology.Inventory
		services []topology.ServicePlace
		to       string // "" for no plan
		moved    string
		err      error
	}{
		{"3/1/1: all to the one machine", moveInventory(small), at("cp-1", "cp-1"), "plat-1", "ab", nil},
		{"3/2/2: all to the same one", moveInventory(small, big), at("cp-1", "cp-1"), "plat-2", "ab", nil},
		{"the rest follow what's there", moveInventory(small, big), at("plat-1", "cp-1"), "plat-1", "b", nil},
		{"off an apps machine too", moveInventory(small), at("app-1"), "plat-1", "a", nil},
		{"all there", moveInventory(small, big), at("plat-1", "plat-2"), "", "", topology.ErrNothingToPlan},
		{"no such pool", moveInventory(), at("cp-1"), "", "", topology.ErrNothingToPlan},
		{"its machine is away", moveInventory(small, sick), at("plat-2", "cp-1"), "", "", topology.ErrUnhealthy},
		{"cordoned", moveInventory(closed), at("cp-1"), "", "", topology.ErrRefused},
		{"the files' machine is unknown", moveInventory(small), at("gone"), "", "", topology.ErrUnhealthy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec, err := topology.PlanMoveServices(tt.inv, tt.services)
			if !errors.Is(err, tt.err) {
				t.Fatalf("err %v, want %v", err, tt.err)
			}
			if err != nil {
				return
			}
			moved := ""
			for _, s := range spec.Steps {
				if s.Action == resource.PlanMoveService {
					moved += s.Service
					if s.NodeID != tt.to {
						t.Errorf("%s goes to %s, want %s", s.Service, s.NodeID, tt.to)
					}
				}
			}
			if moved != tt.moved || spec.Steps[0].Action != resource.PlanBackupPlatform {
				t.Errorf("moved %q after %s, want %q after a backup", moved, spec.Steps[0].Action, tt.moved)
			}
		})
	}
}

func TestPlanDeleteOldVolumes_WaitsForAMachineThatsAway(t *testing.T) {
	inv := moveInventory(serviceNode("plat-1", resource.PoolPlatform, 1))
	svc := topology.ServicePlace{Name: "a", Title: "T", Machine: "plat-1"}
	old := []topology.OldVolumes{{Service: svc, Machine: "cp-1", Volumes: []string{"v2", "v1"}}, {Service: svc, Machine: "gone", Volumes: []string{"v3"}}}
	spec, err := topology.PlanDeleteOldVolumes(inv, old)
	if err != nil || len(spec.Steps) != 1 || !slices.Equal(spec.Steps[0].Volumes, []string{"v1", "v2"}) {
		t.Fatalf("%+v (%v), want cp-1's two volumes only", spec.Steps, err)
	}
	if _, err := topology.PlanDeleteOldVolumes(inv, old[1:]); !errors.Is(err, topology.ErrNothingToPlan) {
		t.Fatalf("err %v, want nothing to plan", err)
	}
}

func TestMoveConsequence_SaysWhatStillStopsWithOneMachine(t *testing.T) {
	svc := topology.ServicePlace{Name: "a", Title: "Sign-in", Interrupts: "nobody can sign in", Machine: "cp-1"}
	got := topology.MoveConsequence(moveInventory(), "plat-1", []topology.ServiceSize{{Service: svc, Bytes: 2 << 30}, {Service: svc, Bytes: -1}}, []string{"The local model (it runs where the GPU is)"})
	for _, want := range []string{"2.0 GiB", "how long isn't known", "nobody can sign in", "isn't high availability", "losing plat-1 stops all", "losing cp-1 stops Serendip", "Not moved: The local model"} {
		if !strings.Contains(got, want) {
			t.Errorf("doesn't say %q: %s", want, got)
		}
	}
}

func TestAvailability_SinglePointsNameEachMachine(t *testing.T) {
	inv := moveInventory(serviceNode("plat-1", resource.PoolPlatform, 1))
	r := topology.Availability(topology.AvailabilityInput{Nodes: inv.Nodes, Services: []topology.ServiceView{
		{Package: "identity", Nodes: []string{"plat-1"}},
		{Package: "gateway", Nodes: []string{"cp-1", "cp-1"}},
		{Package: "cluster", Nodes: []string{"cp-1", "plat-1"}},
	}})
	want := []topology.SinglePoint{{Machine: "cp-1", Stops: []string{"gateway", "serendip"}}, {Machine: "plat-1", Stops: []string{"identity"}}}
	if !slices.EqualFunc(r.SinglePoints, want, func(a, b topology.SinglePoint) bool { return a.Machine == b.Machine && slices.Equal(a.Stops, b.Stops) }) {
		t.Fatalf("%+v, want %+v", r.SinglePoints, want)
	}
}
