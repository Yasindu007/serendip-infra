package openchoreo

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// TestRelayLive starts an image that only the registry has on every machine
// of a throwaway cluster (spec 041 T004), one of them closed to other work.
// SERENDIP_PLACEMENT_KUBECONFIG names the cluster, which must be called
// t041-place.
func TestRelayLive(t *testing.T) {
	path := os.Getenv("SERENDIP_PLACEMENT_KUBECONFIG")
	if path == "" {
		t.Skip("SERENDIP_PLACEMENT_KUBECONFIG isn't set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := kubernetes.LoadConfig(path)
	must(err)
	client, err := kubernetes.NewClient(cfg)
	must(err)
	if _, err := client.Get(ctx, "/api/v1/nodes/t041-place-control-plane"); err != nil {
		t.Fatalf("not the throwaway cluster: %v", err)
	}
	t.Cleanup(func() {
		c, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		_ = client.Delete(c, "/api/v1/namespaces/"+BuildsNamespace)
	})
	must(ensureNamespace(ctx, client, BuildsNamespace))
	must(ensureRegistry(ctx, client))

	pods := "/api/v1/namespaces/" + BuildsNamespace + "/pods"
	run := func(name string, spec map[string]any, want string) {
		t.Helper()
		_, err := client.Create(ctx, pods, kubernetes.Object{APIVersion: "v1", Kind: "Pod", Metadata: kubernetes.ObjectMeta{Name: name}, Spec: mustJSON(spec)})
		must(err)
		var last string
		for range 180 {
			o, err := client.Get(ctx, pods+"/"+name)
			must(err)
			var st struct {
				Phase string `json:"phase"`
			}
			must(json.Unmarshal(o.Status, &st))
			if last = string(o.Status); st.Phase == want {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Fatalf("%s isn't %s: %s", name, want, last)
	}
	run("push", map[string]any{"restartPolicy": "OnFailure", "containers": []any{map[string]any{"name": "c", "image": "gcr.io/go-containerregistry/crane:v0.21.9",
		"args": []string{"copy", "--insecure", "--platform=linux/amd64", "registry.k8s.io/pause:3.10", pushRegistry + "/serendip/t004:1"}}}}, "Succeeded")
	must(ensureRelay(ctx, client))
	if _, err := client.Get(ctx, daemonSetsPath(BuildsNamespace)+"/"+relayName); errors.Is(err, kubernetes.ErrNotFound) {
		t.Fatal("no relay")
	}
	for _, m := range []string{"t041-place-control-plane", "t041-place-worker", "t041-place-worker2", "t041-place-worker3"} {
		run("pull-"+m, map[string]any{"nodeName": m, "terminationGracePeriodSeconds": 0, "containers": []any{map[string]any{"name": "c",
			"image": pullRegistry + "/serendip/t004:1", "imagePullPolicy": "Always"}}}, "Running")
	}
}
