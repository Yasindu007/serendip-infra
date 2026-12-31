package topology

import (
	"testing"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

func TestRecommendPool(t *testing.T) {
	cp := NodeView{ID: "m1", Role: resource.NodeRoleControlPlane, Pool: resource.PoolControlPlane}
	in := func(pool string) NodeView {
		return NodeView{ID: "w-" + pool, Role: resource.NodeRoleWorker, Pool: pool}
	}
	for _, tc := range []struct {
		name  string
		nodes []NodeView
		mem   int64
		want  string
	}{
		{"the second machine", []NodeView{cp}, 8 << 30, resource.PoolApps},
		{"the third", []NodeView{cp, in(resource.PoolApps)}, 8 << 30, resource.PoolPlatform},
		{"a small third", []NodeView{cp, in(resource.PoolApps)}, 2 << 30, resource.PoolApps},
		{"the fourth", []NodeView{cp, in(resource.PoolApps), in(resource.PoolPlatform)}, 8 << 30, resource.PoolApps},
		{"only a named pool", []NodeView{cp, in("gpu")}, 8 << 30, resource.PoolApps},
		{"standard-5's fourth", []NodeView{cp, cp, cp}, 8 << 30, resource.PoolApps},
		{"standard-5's fifth", []NodeView{cp, cp, cp, in(resource.PoolApps)}, 8 << 30, resource.PoolPlatform},
	} {
		if got, why := RecommendPool(tc.nodes, NodeView{ID: "new", MemoryBytes: tc.mem}); got != tc.want || why == "" {
			t.Errorf("%s: %s (%s), want %s", tc.name, got, why, tc.want)
		}
	}
}
