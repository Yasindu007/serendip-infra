package ops

import (
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// A machine of a named pool joins closed to other work (spec 041).
func TestWorkerEnv_NamedPool(t *testing.T) {
	if poolKey != kubernetes.LabelPool {
		t.Errorf("poolKey %q, the placement's %q", poolKey, kubernetes.LabelPool)
	}
	params := map[string]string{"version": testVersion, "server": testServer, "pool": "gpu", "dedicated": "true"}
	p, err := readJoinParams(params)
	if err != nil {
		t.Fatal(err)
	}
	if env := strings.Join(workerEnv(p, "t"), "\n"); !strings.Contains(env, " --node-label=serendip.dev/pool=gpu --node-taint=serendip.dev/pool=gpu:NoSchedule") {
		t.Errorf("env %s", env)
	}
	delete(params, "dedicated")
	if p, err = readJoinParams(params); err != nil {
		t.Fatal(err)
	}
	if env := strings.Join(workerEnv(p, "t"), "\n"); !strings.Contains(env, "--node-label=") || strings.Contains(env, "--node-taint") {
		t.Errorf("a built-in pool: %s", env)
	}
	for _, bad := range []string{"gpu --token=x", "GPU", "-gpu", "gpu:NoSchedule", strings.Repeat("a", 41)} {
		params["pool"] = bad
		if _, err := readJoinParams(params); err == nil {
			t.Errorf("pool %q was taken", bad)
		}
	}
}
