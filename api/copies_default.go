package api

import (
	"context"
	"errors"
	"maps"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// copiesDefault gives a new app its copies (spec 041 plan decision 6).
type copiesDefault struct {
	pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus]
}

// machines is how many of the pool's are on.
func (c copiesDefault) machines(ctx context.Context, pool string) (int, error) {
	if c.pools == nil {
		return 0, nil
	}
	p, err := c.pools.Get(ctx, pool)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return p.Status.On, err
}

// askedCopies are a new Deployment's overrides when somebody said how many
// copies it gets, so the default leaves it alone. The platform's schema isn't
// asked, as it isn't for the default: its one component type always takes
// replicas, and a promotion shouldn't need the cluster to be read.
func askedCopies(n *int) resource.DeploymentOverrides {
	if n == nil {
		return resource.DeploymentOverrides{}
	}
	// A float64, as the decoder gives a hand-made Deployment's.
	return resource.DeploymentOverrides{Config: map[string]any{"replicas": float64(*n)}}
}

// runsCopies is how many copies d says it runs: one when it doesn't say, the
// platform's own default.
func runsCopies(d resource.Deployment) any {
	if n, said := d.Spec.Overrides.Config["replicas"]; said && n != nil {
		return n
	}
	return float64(1)
}

// set writes replicas in a new Deployment's own configuration, so that it's
// seen and can be changed like any other. What was asked for stays, and so
// does everything that already runs.
func (c copiesDefault) set(ctx context.Context, d *resource.Deployment, comp resource.Component, env resource.Environment) error {
	if _, asked := d.Spec.Overrides.Config["replicas"]; asked || !env.Spec.Production {
		return nil
	}
	on, err := c.machines(ctx, resource.AppPool(comp.Spec, env.Spec))
	if err != nil {
		return err
	}
	n, _ := topology.DefaultCopies(env.Spec.Production, comp.Spec.Answers(), len(comp.Spec.Volumes) > 0, on)
	if n < 2 {
		return nil
	}
	config := maps.Clone(d.Spec.Overrides.Config)
	if config == nil {
		config = map[string]any{}
	}
	config["replicas"] = n
	d.Spec.Overrides.Config = config
	return nil
}
