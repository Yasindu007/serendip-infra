package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
)

// Node pools (spec 041 plan decision 1): the generic routes, decided at "/",
// where only an Owner writes them. A machine changes pool through an
// Approval, never here.
func newNodePoolHandler(stores sqlite.NodeStores) *ResourceHandler[resource.NodePoolSpec, resource.NodePoolStatus] {
	return NewResourceHandler[resource.NodePoolSpec, resource.NodePoolStatus](stores.Pools, "nodepools").
		WithServerStatus().WithServerFields(nodePoolFields)
}

// nodePoolFields: a pool made here is for apps, and a pool keeps its name
// and what it's for.
func nodePoolFields(p, current *resource.NodePool) error {
	if current == nil {
		p.Metadata.ID = ""
		if p.Spec.Role == "" {
			p.Spec.Role = resource.PoolRoleApps
		}
		if p.Spec.Role != resource.PoolRoleApps {
			return fmt.Errorf("%w: spec.role: a new pool is for apps; the control plane and the platform have theirs", resource.ErrValidation)
		}
	} else {
		if p.Spec.Role == "" {
			p.Spec.Role = current.Spec.Role
		}
		if p.Spec.Role != current.Spec.Role {
			return fmt.Errorf("%w: spec.role: a pool stays what it was made for", resource.ErrValidation)
		}
		if p.Metadata.Name != current.Metadata.Name {
			return fmt.Errorf("%w: metadata.name: a pool keeps its name, which its machines carry in the cluster", resource.ErrValidation)
		}
	}
	return resource.ValidateNodePool(p.Metadata, p.Spec)
}

// poolChecker checks the pool an app or an Environment asks for.
type poolChecker struct {
	pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus]
}

// check lets want through when it's a pool for apps the caller may read, or
// it isn't changed: someone who may not read the pool can still change the
// rest. was is the pool asked for until now.
func (c poolChecker) check(ctx context.Context, want, was string) (context.Context, error) {
	if want == "" || want == was {
		return ctx, nil
	}
	bad := func(format string, args ...any) (context.Context, error) {
		return ctx, deployRefuse(http.StatusBadRequest, "validation failed", "spec.pool: "+format, args...)
	}
	if err := resource.ValidatePoolRef(want); err != nil {
		return bad("the ID of a pool for apps")
	}
	read, at := action(resource.KindNodePool, "read"), resource.Scope{Kind: resource.KindNodePool, ID: want}
	ctx, ok, err := allowedNoted(ctx, read, at)
	if err != nil {
		return ctx, err
	}
	if !ok {
		return ctx, deployRefuse(http.StatusForbidden, "forbidden", "missing %s at %s: asking for a pool needs reading it", read.Name, at)
	}
	p, err := c.pools.Get(ctx, want)
	if errors.Is(err, store.ErrNotFound) {
		return bad("NodePool %s not found", want)
	}
	if err != nil {
		return ctx, err
	}
	if p.Spec.Role != resource.PoolRoleApps {
		return bad("%s isn't for apps", p.Metadata.Name)
	}
	return ctx, nil
}
