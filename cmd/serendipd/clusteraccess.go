package main

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
	"github.com/serendip-infra/serendip-infra/providers/application/openchoreo"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// clusterGate is a person's kubectl (spec 041): the compute capability
// passes it on, and the application platform says whose apps are where and
// whether its own objects are protected.
type clusterGate struct {
	clusteraccess.Gate
	protection   func(ctx context.Context, user string) (resource.ProtectionInCluster, error)
	environments func(ctx context.Context) ([]resource.Environment, error)
	names        openchoreo.Names
}

func newClusterGate(db *sql.DB, kube *kubeWiring) clusterGate {
	environments := sqlite.NewStore[resource.EnvironmentSpec, resource.EnvironmentStatus](db, resource.KindEnvironment)
	return clusterGate{Gate: kube.compute, protection: openchoreo.NewProtector(kube.client).Protection, names: kube.names,
		environments: func(ctx context.Context) ([]resource.Environment, error) {
			return environments.List(ctx, store.ListOptions{})
		}}
}

// Guarded asks the cluster itself, not what was last seen of it.
func (g clusterGate) Guarded(ctx context.Context) error {
	in, err := g.protection(ctx, kubernetes.ClusterUser)
	if err != nil {
		return err
	}
	if in != resource.InClusterEnforce {
		return &clusteraccess.Refused{Why: fmt.Sprintf("kubectl only reads while the cluster doesn't refuse changes to the platform's own objects (Settings, Protection: %s)", in)}
	}
	return g.Gate.Guarded(ctx)
}

// Environment finds the Environment by the platform's name for it.
func (g clusterGate) Environment(ctx context.Context, place string) (string, error) {
	label, err := g.Gate.Environment(ctx, place)
	if err != nil || label == "" {
		return "", err
	}
	all, err := g.environments(ctx)
	if err != nil {
		return "", err
	}
	if id := openchoreo.EnvironmentOf(g.names, all, label); id != "" {
		return id, nil
	}
	// An app's place that nobody can name allows nothing.
	return "unknown:" + label, nil
}
