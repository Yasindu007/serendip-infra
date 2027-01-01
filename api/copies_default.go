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
