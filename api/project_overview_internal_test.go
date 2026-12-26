package api

import (
	"context"
	"fmt"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/policy"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
)

// countedStore serves items and counts the reads.
type countedStore[S, St any] struct {
	store.Store[S, St]
	items []resource.Resource[S, St]
	reads *int
}

func (c countedStore[S, St]) List(_ context.Context, o store.ListOptions) ([]resource.Resource[S, St], error) {
	*c.reads++
	var out []resource.Resource[S, St]
	for _, it := range c.items {
		if o.OwnerID == "" || (len(it.Metadata.OwnerRefs) > 0 && it.Metadata.OwnerRefs[0].ID == o.OwnerID) {
			out = append(out, it)
		}
	}
	return out, nil
}

func (c countedStore[S, St]) Get(_ context.Context, id string) (resource.Resource[S, St], error) {
	*c.reads++
	for _, it := range c.items {
		if it.Metadata.ID == id {
			return it, nil
		}
	}
	return resource.Resource[S, St]{}, store.ErrNotFound
}

// 20 Components in 4 Environments take as many reads and access decisions
// as one in one.
func TestProjectOverview_ReadsAreBounded(t *testing.T) {
	run := func(comps, envs int) (reads, decisions int) {
		meta := func(kind resource.Kind, id string, ownerKind resource.Kind, owner string) resource.Metadata {
			return resource.Metadata{ID: id, Name: id, Kind: kind, OwnerRefs: []resource.OwnerRef{{Kind: ownerKind, ID: owner}}}
		}
		h := &overviewHandler{
			projects:  countedStore[resource.ProjectSpec, resource.ProjectStatus]{reads: &reads, items: []resource.Project{{Metadata: resource.Metadata{ID: "p", Name: "p"}}}},
			apps:      countedStore[resource.ApplicationSpec, resource.ApplicationStatus]{reads: &reads, items: []resource.Application{{Metadata: meta(resource.KindApplication, "a", resource.KindProject, "p")}}},
			alerts:    countedStore[resource.AlertSpec, resource.AlertStatus]{reads: &reads},
			incidents: countedStore[resource.IncidentSpec, resource.IncidentStatus]{reads: &reads},
			numbers:   func(context.Context, []string) (map[string]map[string]int, error) { reads++; return nil, nil },
		}
		var es []resource.Environment
		var cs []resource.Component
		var ds []resource.Deployment
		for e := range envs {
			es = append(es, resource.Environment{Metadata: meta(resource.KindEnvironment, fmt.Sprint("e", e), resource.KindProject, "p")})
		}
		for c := range comps {
			cs = append(cs, resource.Component{Metadata: meta(resource.KindComponent, fmt.Sprint("c", c), resource.KindApplication, "a")})
			for e := range envs {
				ds = append(ds, resource.Deployment{Metadata: meta(resource.KindDeployment, fmt.Sprint("d", c, "-", e), resource.KindEnvironment, fmt.Sprint("e", e)),
					Spec: resource.DeploymentSpec{Component: fmt.Sprint("c", c)}})
			}
		}
		h.envs = countedStore[resource.EnvironmentSpec, resource.EnvironmentStatus]{reads: &reads, items: es}
		h.comps = countedStore[resource.ComponentSpec, resource.ComponentStatus]{reads: &reads, items: cs}
		h.deploys = countedStore[resource.DeploymentSpec, resource.DeploymentStatus]{reads: &reads, items: ds}
		ctx := context.WithValue(context.Background(), deciderKey{}, decider(func(context.Context, policy.Action, resource.Scope) (bool, error) { decisions++; return true, nil }))
		ctx = context.WithValue(ctx, readFilterKey{}, readFilter(func(context.Context, resource.Kind, string) (bool, error) { decisions++; return true, nil }))
		out, err := h.overview(ctx, "p")
		if err != nil || len(out.Deployments) != comps*envs || len(out.Components) != comps {
			t.Fatalf("overview = %d components, %d deployments, %v", len(out.Components), len(out.Deployments), err)
		}
		return reads, decisions
	}
	oneReads, oneDecisions := run(1, 1)
	reads, decisions := run(20, 4)
	if reads != oneReads || reads > 8 || decisions != oneDecisions {
		t.Errorf("20×4 took %d reads and %d decisions, 1×1 took %d and %d; want the same, at most 8 reads", reads, decisions, oneReads, oneDecisions)
	}
}
