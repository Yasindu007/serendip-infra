package localpath_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/providers/internal/statekeeper"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
	"github.com/serendip-infra/serendip-infra/providers/storage/localpath"
)

// liveService has every kind of file that a copy can get wrong.
const liveService = `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"svc","namespace":"mover-live"},"spec":{"replicas":1,
"strategy":{"type":"Recreate"},"selector":{"matchLabels":{"app":"svc"}},"template":{"metadata":{"labels":{"app":"svc"}},"spec":{
"terminationGracePeriodSeconds":1,"tolerations":[{"operator":"Exists"}],
"containers":[{"name":"c","image":"docker.io/restic/restic:0.20.0","command":["sh","-c","cd /data; if [ ! -e made ]; then mkdir -p empty a/b; head -c 200000000 /dev/urandom > big; echo x > 'a/b/with space'; printf y > \"$(printf 'a/new\\nline')\"; ln -s ../big a/link; ln -s /nowhere a/dangling; ln big a/hard; echo s > suid; chown 1000:2000 suid; chmod 4750 suid; mkdir shut; echo k > shut/key; chown -R 1000:1000 shut; chmod 600 shut/key; chmod 700 shut; touch -d '2020-01-02 03:04:05' suid; : > none; touch made; fi; echo start >> log; exec sleep 100000"],
"readinessProbe":{"exec":{"command":["test","-e","/data/made"]},"periodSeconds":1},
"volumeMounts":[{"name":"d","mountPath":"/data"}]}],
"volumes":[{"name":"d","persistentVolumeClaim":{"claimName":"svc-data"}}]}}}}`

// A move between two real machines and back: every file the same, the old
// volume kept, and gone only when it's deleted. It makes and removes its own
// namespace:
//
//	SERENDIP_MOVER_LIVE=<from>/<to> SERENDIP_KUBECONFIG=... \
//	  go test ./providers/storage/localpath -run Mover_Live -v
func TestMover_Live(t *testing.T) {
	from, to, ok := strings.Cut(os.Getenv("SERENDIP_MOVER_LIVE"), "/")
	if !ok {
		t.Skip("SERENDIP_MOVER_LIVE isn't set")
	}
	cfg, err := kubernetes.LoadConfig(os.Getenv("SERENDIP_KUBECONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := kubernetes.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	const ns = "mover-live"
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(c.Create(ctx, "/api/v1/namespaces", kubernetes.Object{APIVersion: "v1", Kind: "Namespace", Metadata: kubernetes.ObjectMeta{Name: ns}}))
	defer c.Delete(context.Background(), "/api/v1/namespaces/"+ns)
	must(c.Create(ctx, "/api/v1/namespaces/"+ns+"/persistentvolumeclaims", kubernetes.Object{APIVersion: "v1", Kind: "PersistentVolumeClaim",
		Metadata: kubernetes.ObjectMeta{Name: "svc-data", Namespace: ns, Labels: map[string]string{"app": "svc"}},
		Spec:     json.RawMessage(`{"accessModes":["ReadWriteOnce"],"resources":{"requests":{"storage":"1Gi"}}}`)}))
	var dep struct {
		Spec json.RawMessage `json:"spec"`
	}
	if err := json.Unmarshal([]byte(liveService), &dep); err != nil {
		t.Fatal(err)
	}
	// Its volume is made where it starts first.
	first := strings.Replace(string(dep.Spec), `"terminationGracePeriodSeconds"`, `"nodeSelector":{"kubernetes.io/hostname":"`+from+`"},"terminationGracePeriodSeconds"`, 1)
	dp := "/apis/apps/v1/namespaces/" + ns + "/deployments"
	must(c.Create(ctx, dp, kubernetes.Object{APIVersion: "apps/v1", Kind: "Deployment", Metadata: kubernetes.ObjectMeta{Name: "svc", Namespace: ns}, Spec: json.RawMessage(first)}))

	k := statekeeper.Keeper{Client: c, Namespace: ns, Collection: "deployments", Name: "svc", Claims: map[string]string{"data": "svc-data"}}
	m := localpath.NewMover(c)
	wait := func(what string, step func() (bool, error)) {
		t.Helper()
		start := time.Now()
		for {
			done, err := step()
			if err != nil {
				t.Fatalf("%s: %v", what, err)
			}
			if done {
				t.Logf("%-28s %6.1f s", what, time.Since(start).Seconds())
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: %v", what, ctx.Err())
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	serving := func() (bool, error) { s, err := k.State(ctx); return s.Serving, err }
	wait("first start", serving)
	must(c.Patch(ctx, dp+"/svc", map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"nodeSelector": nil}}}}))
	wait("without the selector", serving)

	move := func(from, to string) {
		t.Helper()
		mv := reconcile.VolumeMove{Service: "live", Volumes: k.StateVolumes(), From: from, To: to}
		if at, err := m.Place(ctx, mv.Volumes); err != nil || at.Machine != from {
			t.Fatalf("at %+v (%v), want %s", at, err, from)
		}
		var ready reconcile.MoveReady
		wait("prepare, still serving", func() (bool, error) {
			var err error
			ready, err = m.PrepareMove(ctx, mv)
			return ready.Ready, err
		})
		away := time.Now()
		must(nil, k.StopState(ctx))
		wait("stop", func() (bool, error) { s, err := k.State(ctx); return s.Stopped, err })
		at := time.Now()
		files, size, err := m.CopyVolumes(ctx, mv)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("copy and compare: %d files, %d MiB (%d MiB on disk) in %.1f s", files, size>>20, ready.Bytes>>20, time.Since(at).Seconds())
		wait("switch", func() (bool, error) { return m.Switch(ctx, mv, false) })
		must(nil, k.StartState(ctx))
		wait("start", serving)
		t.Logf("away for %.1f s", time.Since(away).Seconds())
		wait("end", func() (bool, error) { return m.EndMove(ctx, mv) })
		if at, err := m.Place(ctx, mv.Volumes); err != nil || at.Machine != to {
			t.Fatalf("at %+v (%v), want %s", at, err, to)
		}
		if n, ok := m.UsedBytes(ctx, mv.Volumes); !ok || n < 100<<20 {
			t.Errorf("used %d (%v)", n, ok)
		}
		kept, err := m.KeptVolumes(ctx)
		if err != nil || len(kept) != 1 || kept[0].Machine != from || kept[0].Service != "live" {
			t.Fatalf("kept %+v (%v)", kept, err)
		}
		wait("delete the old volume", func() (bool, error) { return m.DeleteKept(ctx, kept[0].Volume) })
	}
	move(from, to)
	move(to, from)
}
