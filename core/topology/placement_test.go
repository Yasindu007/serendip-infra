package topology

import (
	"reflect"
	"slices"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

func TestPlace(t *testing.T) {
	pools := func(appsBorrow, gpuBorrows bool) []PoolView {
		return []PoolView{
			{ID: resource.PoolControlPlane, Name: "control-plane", Role: resource.PoolRoleControlPlane},
			{ID: resource.PoolPlatform, Name: "platform", Role: resource.PoolRolePlatform},
			{ID: resource.PoolApps, Name: "apps", Role: resource.PoolRoleApps, Borrows: appsBorrow},
			{ID: "p-gpu", Name: "gpu", Role: resource.PoolRoleApps, Borrows: gpuBorrows},
		}
	}
	cp := func(name string, keeps ...string) MachineView {
		return MachineView{Name: name, Pool: resource.PoolControlPlane, Primary: name == "m1", On: true, Keeps: keeps}
	}
	in := func(name, pool string, on bool, keeps ...string) MachineView {
		return MachineView{Name: name, Pool: pool, On: on, Keeps: keeps}
	}
	platform, apps := resource.PoolPlatform, resource.PoolApps

	for _, tc := range []struct {
		name     string
		pools    []PoolView
		machines []MachineView
		want     Placement
	}{
		{"one machine: nothing is written", pools(true, false), []MachineView{cp("m1")},
			Placement{Machines: []MachineSetup{{Name: "m1"}}}},
		{"control-plane machines alone are every pool", pools(true, false), []MachineView{cp("m1"), cp("m2"), cp("m3")},
			Placement{Machines: []MachineSetup{{Name: "m1"}, {Name: "m2"}, {Name: "m3"}}}},
		{"one machine serves a named pool that borrows", pools(true, true), []MachineView{cp("m1")},
			Placement{Machines: []MachineSetup{{Name: "m1", Serves: []string{"gpu"}}}, Lenders: map[string][]string{"p-gpu": {"m1"}}}},
		{"no platform machine: its services stay beside the control plane, which lends nothing", pools(true, false),
			[]MachineView{cp("m1"), in("m2", apps, false)},
			Placement{Split: true, Strict: true, Machines: []MachineSetup{
				{Name: "m1", Pool: "control-plane", Primary: true, Serves: []string{"platform"}, Keeps: []string{"platform"}},
				{Name: "m2", Pool: "apps", Serves: []string{"apps"}, Keeps: []string{"apps"}},
			}}},
		{"every pool has its machine", pools(true, false),
			[]MachineView{cp("m1"), in("m4", platform, true), in("m5", apps, true), in("m6", "p-gpu", true)},
			Placement{Split: true, Machines: []MachineSetup{
				{Name: "m1", Pool: "control-plane", Primary: true, Taint: TaintControlPlane},
				{Name: "m4", Pool: "platform", Serves: []string{"platform"}, Keeps: []string{"platform"}},
				{Name: "m5", Pool: "apps", Serves: []string{"apps"}, Keeps: []string{"apps"}},
				{Name: "m6", Pool: "gpu", Serves: []string{"gpu"}, Keeps: []string{"gpu"}, Taint: TaintPool},
			}}},
		{"a volume on a control-plane machine keeps its taint off, and apps strict", pools(true, false),
			[]MachineView{cp("m1", "platform"), in("m4", platform, true), in("m5", apps, true)},
			Placement{Split: true, Strict: true, Machines: []MachineSetup{
				{Name: "m1", Pool: "control-plane", Primary: true, Keeps: []string{"platform"}},
				{Name: "m4", Pool: "platform", Serves: []string{"platform"}, Keeps: []string{"platform"}},
				{Name: "m5", Pool: "apps", Serves: []string{"apps"}, Keeps: []string{"apps"}},
			}}},
		{"apps borrow the platform machine, and only their work without a volume", pools(true, false),
			[]MachineView{cp("m1"), in("m4", platform, true), in("m5", apps, false), in("m6", "p-gpu", true)},
			Placement{Split: true, Lenders: map[string][]string{apps: {"m4"}}, Machines: []MachineSetup{
				{Name: "m1", Pool: "control-plane", Primary: true, Taint: TaintControlPlane},
				{Name: "m4", Pool: "platform", Serves: []string{"apps", "platform"}, Keeps: []string{"platform"}},
				{Name: "m5", Pool: "apps", Serves: []string{"apps"}, Keeps: []string{"apps"}},
				{Name: "m6", Pool: "gpu", Serves: []string{"gpu"}, Keeps: []string{"gpu"}, Taint: TaintPool},
			}}},
		{"apps that don't borrow wait, and are strict", pools(false, false),
			[]MachineView{cp("m1"), in("m4", platform, true), in("m5", apps, false)},
			Placement{Split: true, Strict: true, Machines: []MachineSetup{
				{Name: "m1", Pool: "control-plane", Primary: true, Taint: TaintControlPlane},
				{Name: "m4", Pool: "platform", Serves: []string{"platform"}, Keeps: []string{"platform"}},
				{Name: "m5", Pool: "apps", Serves: []string{"apps"}, Keeps: []string{"apps"}},
			}}},
		{"a platform machine that's off lends nothing", pools(true, true),
			[]MachineView{cp("m1"), in("m4", platform, false), in("m5", apps, false)},
			Placement{Split: true, Machines: []MachineSetup{
				{Name: "m1", Pool: "control-plane", Primary: true, Taint: TaintControlPlane},
				{Name: "m4", Pool: "platform", Serves: []string{"platform"}, Keeps: []string{"platform"}},
				{Name: "m5", Pool: "apps", Serves: []string{"apps"}, Keeps: []string{"apps"}},
			}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.want.Lenders == nil {
				tc.want.Lenders = map[string][]string{}
			}
			if got := Place(tc.pools, tc.machines); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Place:\n got %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// Files outside a named pool don't let its work start there (plan decision
// 13): it waits, and the machine holding them isn't closed on them.
func TestPlace_NamedPoolsFilesElsewhere(t *testing.T) {
	pools := []PoolView{{ID: resource.PoolControlPlane, Name: "control-plane", Role: resource.PoolRoleControlPlane},
		{ID: resource.PoolPlatform, Name: "platform", Role: resource.PoolRolePlatform},
		{ID: resource.PoolApps, Name: "apps", Role: resource.PoolRoleApps, Borrows: true}, {ID: "g", Name: "gpu", Role: resource.PoolRoleApps}}
	got := Place(pools, []MachineView{{Name: "m1", Pool: resource.PoolControlPlane, Primary: true, On: true, Keeps: []string{"gpu"}},
		{Name: "p", Pool: resource.PoolPlatform, On: true}, {Name: "a", Pool: resource.PoolApps, On: true, Keeps: []string{"gpu"}},
		{Name: "g", Pool: "g", On: true, Keeps: []string{"gpu"}}})
	for _, m := range got.Machines {
		if has := slices.Contains(m.Keeps, "gpu"); has != (m.Name == "g") {
			t.Errorf("%s keeps %v", m.Name, m.Keeps)
		}
		if m.Name == "m1" && m.Taint != TaintNone {
			t.Errorf("m1 is closed on the files it holds")
		}
	}
}

// Storage that isn't tied to one machine hasn't been verified behind the
// control plane's taint (RP-390): the machine stays open, and apps are kept
// off it by the refusals instead.
func TestPlace_UnpinnedStorageKeepsTheControlPlaneOpen(t *testing.T) {
	pools := []PoolView{{ID: resource.PoolControlPlane, Name: "control-plane", Role: resource.PoolRoleControlPlane},
		{ID: resource.PoolPlatform, Name: "platform", Role: resource.PoolRolePlatform}, {ID: resource.PoolApps, Name: "apps", Role: resource.PoolRoleApps, Borrows: true}}
	for _, storage := range []bool{false, true} {
		got := Place(pools, []MachineView{{Name: "m1", Pool: resource.PoolControlPlane, Primary: true, On: true, Storage: storage},
			{Name: "p", Pool: resource.PoolPlatform, On: true, Storage: storage}})
		if m := got.Machines[0]; (m.Taint == TaintNone) != storage || got.Strict != storage {
			t.Errorf("storage %v: %+v, strict %v", storage, m, got.Strict)
		}
	}
}
