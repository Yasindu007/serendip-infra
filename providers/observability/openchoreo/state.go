package openchoreo

import (
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/providers/internal/statekeeper"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// The package's three stores, for a move to another machine (spec 041 T009).
// Each moves alone, so the others keep serving.

// LogState is where logs and traces are kept.
func LogState(client *kubernetes.Client) reconcile.StateKeeper {
	return statekeeper.Keeper{Client: client, Namespace: PlaneNamespace, Collection: "statefulsets", Name: "openobserve",
		Claims: map[string]string{"data": "data-openobserve-0"}}
}

// MetricState is where metrics are kept.
func MetricState(client *kubernetes.Client) reconcile.StateKeeper {
	return statekeeper.Keeper{Client: client, Namespace: PlaneNamespace, Collection: "deployments", Name: "openchoreo-observability-prometheus",
		Claims: map[string]string{"data": "openchoreo-observability-prometheus"}}
}

// ObserverState is the part that answers queries for both.
func ObserverState(client *kubernetes.Client) reconcile.StateKeeper {
	return statekeeper.Keeper{Client: client, Namespace: PlaneNamespace, Collection: "deployments", Name: "observer",
		Claims: map[string]string{"data": "observer-alerts-data"}}
}
