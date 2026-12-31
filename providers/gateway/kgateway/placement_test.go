package kgateway

import (
	"reflect"
	"testing"

	"github.com/serendip-infra/serendip-infra/providers/internal/helm/helmtest"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

func TestChart_PlacementAndRequests(t *testing.T) {
	ws := helmtest.Rendered(t, controllerArgs())
	helmtest.Requests(t, ws)
	for _, w := range ws {
		if !reflect.DeepEqual(w.Pod.Affinity["nodeAffinity"].(map[string]any)["requiredDuringSchedulingIgnoredDuringExecution"],
			kubernetes.OnPrimary()["nodeAffinity"].(map[string]any)["requiredDuringSchedulingIgnoredDuringExecution"]) || len(w.Pod.Tolerations) != 1 {
			t.Errorf("%s: affinity %v, tolerations %v", w.Name, w.Pod.Affinity, w.Pod.Tolerations)
		}
	}
}
