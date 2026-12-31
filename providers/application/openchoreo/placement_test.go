package openchoreo

import (
	"context"
	"testing"

	"github.com/serendip-infra/serendip-infra/providers/internal/helm/helmtest"
)

func TestCharts_PlacementAndRequests(t *testing.T) {
	fake := &fakeHelmRunner{}
	d := &Deployer{run: fake.run, client: newFakeTrustBootstrapClient(t)}
	if err := d.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, args := range fake.calls {
		ws := helmtest.Rendered(t, args)
		helmtest.Requests(t, ws)
		if i == 0 {
			continue // cert-manager runs in the platform's pool like any service
		}
		for _, w := range ws {
			if w.Kind == "Job" {
				continue // runs once, at the install
			}
			if w.Pod.Affinity["nodeAffinity"] == nil || len(w.Pod.Tolerations) == 0 {
				t.Errorf("%s %s: affinity %v, tolerations %v", w.Kind, w.Name, w.Pod.Affinity, w.Pod.Tolerations)
			}
		}
	}
}
