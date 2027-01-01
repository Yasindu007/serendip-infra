// Package statekeeper is the reconcile.StateKeeper of a service that's one
// Deployment or StatefulSet with files, and that serves once its pod is
// ready.
package statekeeper

import (
	"context"
	"fmt"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// Keeper stops and starts one workload.
type Keeper struct {
	Client    *kubernetes.Client
	Namespace string
	// Collection is "deployments" or "statefulsets".
	Collection, Name string
	// Claims are its volumes' claims, by the volume's name.
	Claims  map[string]string
	Version string
	// BeforeStart, when set, is run before each start.
	BeforeStart func(ctx context.Context) error
}

var _ reconcile.StateKeeper = Keeper{}

func (k Keeper) workload() kubernetes.Workload {
	return kubernetes.Workload{Namespace: k.Namespace, Path: "/apis/apps/v1/namespaces/" + k.Namespace + "/" + k.Collection + "/" + k.Name}
}

func (k Keeper) StateVolumes() []reconcile.StateVolume {
	var out []reconcile.StateVolume
	for name, claim := range k.Claims {
		out = append(out, reconcile.StateVolume{Name: name, Partition: k.Namespace, Claim: claim})
	}
	return out
}

func (k Keeper) StateVersion() string { return k.Version }

func (k Keeper) StopState(ctx context.Context) error { return k.replicas(ctx, 0) }

func (k Keeper) StartState(ctx context.Context) error {
	if k.BeforeStart != nil {
		if err := k.BeforeStart(ctx); err != nil {
			return fmt.Errorf("before %s starts: %w", k.Name, err)
		}
	}
	return k.replicas(ctx, 1)
}

func (k Keeper) replicas(ctx context.Context, n int) error {
	if err := k.Client.SetReplicas(ctx, k.workload(), n); err != nil {
		return fmt.Errorf("%s: set replicas to %d: %w", k.Name, n, err)
	}
	return nil
}

func (k Keeper) State(ctx context.Context) (reconcile.StateService, error) {
	w, err := k.Client.WorkloadState(ctx, k.workload())
	if err != nil {
		return reconcile.StateService{}, fmt.Errorf("%s: state: %w", k.Name, err)
	}
	return reconcile.StateService{Stopped: w.Stopped, Serving: w.Ready}, nil
}
