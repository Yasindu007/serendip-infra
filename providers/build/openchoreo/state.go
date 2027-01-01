package openchoreo

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/providers/internal/statekeeper"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// RegistryState stops and starts the package's image registry, for a move to
// another machine (spec 041 T009). The registry listens on its machine's own
// port, and so does the relay on every other: before it starts somewhere, the
// relay has to leave that machine.
func RegistryState(client *kubernetes.Client) reconcile.StateKeeper {
	return statekeeper.Keeper{Client: client, Namespace: BuildsNamespace, Collection: "deployments", Name: registryName,
		Claims: map[string]string{"images": registryName}, Version: registryImage,
		BeforeStart: func(ctx context.Context) error { return relayLeaves(ctx, client) }}
}

// relayLeaves keeps the relay off the machine that the registry's volume is
// on. Without a relay, or a volume tied to one machine, there's nothing to do.
func relayLeaves(ctx context.Context, client *kubernetes.Client) error {
	nodes, err := listItems(ctx, client, "/api/v1/nodes", "nodes")
	if err != nil || len(nodes) < 2 {
		return err
	}
	claim, err := client.Get(ctx, pvcsPath(BuildsNamespace)+"/"+registryName)
	if err != nil {
		return fmt.Errorf("get the registry's claim: %w", err)
	}
	var c struct {
		VolumeName string `json:"volumeName"`
	}
	if err := json.Unmarshal(claim.Spec, &c); err != nil || c.VolumeName == "" {
		return err
	}
	pv, err := client.Get(ctx, "/api/v1/persistentvolumes/"+c.VolumeName)
	if err != nil {
		return fmt.Errorf("get the registry's volume: %w", err)
	}
	var v struct {
		NodeAffinity struct {
			Required struct {
				Terms []struct {
					Expressions []struct {
						Key    string   `json:"key"`
						Values []string `json:"values"`
					} `json:"matchExpressions"`
				} `json:"nodeSelectorTerms"`
			} `json:"required"`
		} `json:"nodeAffinity"`
	}
	if err := json.Unmarshal(pv.Spec, &v); err != nil {
		return fmt.Errorf("decode the registry's volume: %w", err)
	}
	for _, t := range v.NodeAffinity.Required.Terms {
		for _, e := range t.Expressions {
			if e.Key != "kubernetes.io/hostname" || len(e.Values) != 1 {
				continue
			}
			for _, n := range nodes {
				if n.Metadata.Labels[e.Key] == e.Values[0] {
					return applyRelay(ctx, client, n.Metadata.Name)
				}
			}
		}
	}
	return nil
}
