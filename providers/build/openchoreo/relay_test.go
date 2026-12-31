package openchoreo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

const relayPath = "/apis/apps/v1/namespaces/serendip-builds/daemonsets/serendip-registry-relay"

func TestInstall_RelayOnOtherMachines(t *testing.T) {
	ctx := context.Background()
	e := newTestEnv(t)
	e.healthy()
	check := func() {
		t.Helper()
		if state, err := e.inst.Install(ctx, instance(fingerprint())); err != nil || !state.Ready {
			t.Fatalf("Install() = %+v, %v", state, err)
		}
	}
	registryOn := func(node string) {
		e.api.put("/api/v1/namespaces/serendip-builds/pods/registry", kubernetes.Object{
			Metadata: kubernetes.ObjectMeta{Name: "registry", Namespace: BuildsNamespace, Labels: registryLabels()},
			Spec:     json.RawMessage(`{"nodeName":"` + node + `"}`)})
	}
	registryOn("m1")
	e.api.put("/api/v1/nodes/m1", kubernetes.Object{Metadata: kubernetes.ObjectMeta{Name: "m1"}})
	check()
	if e.api.has(relayPath) || e.api.count("APPLY") != 0 {
		t.Error("one machine got a relay")
	}
	e.api.put("/api/v1/nodes/m2", kubernetes.Object{Metadata: kubernetes.ObjectMeta{Name: "m2"}})
	check()
	if spec := string(e.api.objects[relayPath].Spec); !strings.Contains(spec, `"operator":"NotIn","values":["m1"]`) || !strings.Contains(spec, `"127.0.0.1:5000"`) {
		t.Errorf("relay %s", spec)
	}
	e.api.reset()
	check()
	if n := e.api.count("APPLY"); n != 0 {
		t.Errorf("a second check applied %d objects", n)
	}
	registryOn("m2")
	check()
	if spec := string(e.api.objects[relayPath].Spec); !strings.Contains(spec, `"values":["m2"]`) {
		t.Errorf("after the registry moved: %s", spec)
	}
	if err := e.inst.Uninstall(ctx, "pi-1"); err != nil {
		t.Fatal(err)
	}
	if e.api.has(relayPath) {
		t.Error("the relay outlived the package")
	}
}
