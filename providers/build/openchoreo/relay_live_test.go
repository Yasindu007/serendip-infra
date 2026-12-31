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
// t041-place; with SERENDIP_RELAY_KEEP set, what it made stays.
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
		if os.Getenv("SERENDIP_RELAY_KEEP") != "" {
			return // for a look at it by hand
		}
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

	// The registry is off: a relay still gives what it has, and one that
	// starts meanwhile waits, then works within seconds of the registry.
	scale := func(n int) {
		t.Helper()
		_, err := client.Patch(ctx, deploymentsPath(BuildsNamespace)+"/"+registryName, map[string]any{"spec": map[string]any{"replicas": n}})
		must(err)
	}
	named := func(app string) []kubernetes.Object {
		t.Helper()
		list, err := listItems(ctx, client, pods+"?labelSelector=app.kubernetes.io/name%3D"+app, "pods")
		must(err)
		return list
	}
	scale(0)
	for range 60 {
		if len(named(registryName)) == 0 {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	run("cached", map[string]any{"nodeName": "t041-place-control-plane", "terminationGracePeriodSeconds": 0, "containers": []any{map[string]any{"name": "c",
		"image": pullRegistry + "/serendip/t004:1", "imagePullPolicy": "Always"}}}, "Running")
	for _, p := range named(relayName) {
		must(client.Delete(ctx, pods+"/"+p.Metadata.Name))
	}
	time.Sleep(15 * time.Second)
	relays := named(relayName)
	if len(relays) != 3 {
		t.Fatalf("%d relays, want 3", len(relays))
	}
	scale(1)
	start := time.Now()
	for {
		ready := 0
		for _, p := range named(relayName) {
			var st struct {
				ContainerStatuses []struct {
					Ready        bool `json:"ready"`
					RestartCount int  `json:"restartCount"`
				} `json:"containerStatuses"`
			}
			must(json.Unmarshal(p.Status, &st))
			for _, c := range st.ContainerStatuses {
				if c.RestartCount > 0 {
					t.Fatalf("%s restarted while it waited", p.Metadata.Name)
				}
				if c.Ready {
					ready++
				}
			}
		}
		if ready == 3 {
			break
		}
		if time.Since(start) > 45*time.Second {
			t.Fatalf("%d of 3 relays are ready 45 s after the registry was started", ready)
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Logf("the relays were ready %s after the registry was started", time.Since(start).Round(time.Second))
	run("after", map[string]any{"nodeName": "t041-place-worker3", "terminationGracePeriodSeconds": 0, "containers": []any{map[string]any{"name": "c",
		"image": pullRegistry + "/serendip/t004:1", "imagePullPolicy": "Always"}}}, "Running")
}
