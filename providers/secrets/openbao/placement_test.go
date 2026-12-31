package openbao

import (
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/providers/internal/helm/helmtest"
)

func TestFilesCharts_Requests(t *testing.T) {
	for _, r := range filesReleases(fileSettings{rotate: true, every: time.Minute}) {
		ws := helmtest.Rendered(t, r.args())
		helmtest.Requests(t, ws)
		for _, w := range ws {
			if w.Kind == "DaemonSet" && len(w.Pod.Tolerations) == 0 {
				t.Errorf("%s runs on no named pool's machine", w.Name)
			}
		}
	}
}
