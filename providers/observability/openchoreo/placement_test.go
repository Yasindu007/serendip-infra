package openchoreo

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/serendip-infra/serendip-infra/providers/internal/helm/helmtest"
)

func TestCharts_Requests(t *testing.T) {
	file := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(file, prometheusValues, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, r := range append(append([]release{}, releases...), tracingReleaseFor()) {
		args := r.installArgs()
		for i := range args {
			if args[i] == valuesFileArg {
				args[i] = file
			}
		}
		ws := helmtest.Rendered(t, args)
		helmtest.Requests(t, ws)
		for _, w := range ws {
			if w.Kind == "DaemonSet" && len(w.Pod.Tolerations) == 0 {
				t.Errorf("%s runs on no named pool's machine", w.Name)
			}
		}
	}
}
