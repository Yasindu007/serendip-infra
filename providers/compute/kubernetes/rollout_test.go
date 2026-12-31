package kubernetes

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

func TestNoneFewer(t *testing.T) {
	for _, tt := range []struct {
		max    any
		copies int32
		want   bool
	}{
		{float64(0), 5, true}, {float64(1), 5, false}, {"25%", 1, true}, {"25%", 3, true}, {"25%", 4, false},
		{"0%", 50, true}, {"x%", 1, false}, {"1", 1, false}, {nil, 1, false},
	} {
		if got := noneFewer(tt.max, tt.copies); got != tt.want {
			t.Errorf("noneFewer(%v, %d) = %v", tt.max, tt.copies, got)
		}
	}
}

func TestAppOf(t *testing.T) {
	yes := true
	pod := func(kind, name, hash string) kube.ObjectMeta {
		return kube.ObjectMeta{Labels: map[string]string{"pod-template-hash": hash}, OwnerReferences: []kube.OwnerReference{{Kind: kind, Name: name, Controller: &yes}}}
	}
	for want, m := range map[string]kube.ObjectMeta{"web-prod": pod("ReplicaSet", "web-prod-5d9f", "5d9f")} {
		if got := appOf(m); got != want {
			t.Errorf("appOf = %q, want %q", got, want)
		}
	}
	for _, m := range []kube.ObjectMeta{pod("StatefulSet", "db-5d9f", "5d9f"), pod("ReplicaSet", "bare", "5d9f"), pod("ReplicaSet", "bare", ""), {}} {
		if got := appOf(m); got != "" {
			t.Errorf("appOf(%+v) = %q", m, got)
		}
	}
}

func liveApp(strategy, containers, annotations string, replicas int) string {
	return `{"metadata":{"name":"web","generation":7},"spec":{"replicas":` + string(rune('0'+replicas)) + `,"strategy":` + strategy +
		`,"template":{"metadata":{"annotations":` + annotations + `},"spec":{"containers":[` + containers + `]}}},
		"status":{"observedGeneration":7,"replicas":1,"updatedReplicas":1,"availableReplicas":1}}`
}

const (
	rolling = `{"type":"RollingUpdate","rollingUpdate":{"maxSurge":1,"maxUnavailable":0}}`
	whole   = `{"name":"main","readinessProbe":{"tcpSocket":{"port":80}},"lifecycle":{"preStop":{"sleep":{"seconds":5}}}}`
)

func TestRollout(t *testing.T) {
	var object, patched string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/apps/v1/namespaces/a/deployments/web" {
			http.Error(w, `{}`, http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPatch {
			b, _ := io.ReadAll(r.Body)
			patched = string(b)
		}
		_, _ = io.WriteString(w, object)
	}))
	t.Cleanup(srv.Close)
	client, err := kube.NewClient(kube.Config{Host: srv.URL, CAData: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})})
	if err != nil {
		t.Fatal(err)
	}
	p := NewProvider(client, Config{})
	read := func(o string) reconcile.AppRollout {
		t.Helper()
		object = o
		ro, err := p.Rollout(t.Context(), "a", "web")
		if err != nil {
			t.Fatal(err)
		}
		return ro
	}
	for name, tt := range map[string]struct{ strategy, containers, hold string }{
		"can":                {rolling, whole, ""},
		"beside another":     {rolling, `{"name":"mesh"},` + whole, ""},
		"no check":           {rolling, `{"name":"main","lifecycle":{"preStop":{"sleep":{"seconds":5}}}}`, holdNoCheck},
		"deployed before":    {rolling, `{"name":"main"}`, holdOld},
		"stops first":        {`{"type":"Recreate"}`, whole, holdOneStep},
		"one may be missing": {`{"type":"RollingUpdate","rollingUpdate":{"maxUnavailable":1}}`, whole, holdOneStep},
	} {
		if ro := read(liveApp(tt.strategy, tt.containers, `{}`, 1)); ro.Hold != tt.hold || !ro.Done || ro.Updated != 1 {
			t.Errorf("%s: %+v, want hold %q", name, ro, tt.hold)
		}
	}
	was := read(liveApp(rolling, whole, `{"x":"1"}`, 1))
	marked := read(liveApp(rolling, whole, `{"x":"1","kubectl.kubernetes.io/restartedAt":"m"}`, 2))
	if marked.Marker != "m" || marked.Version != was.Version || marked.Done {
		t.Errorf("our mark and one copy more: %+v, before %+v", marked, was)
	}
	if other := read(liveApp(rolling, whole, `{"x":"2"}`, 1)); other.Version == was.Version {
		t.Error("a deploy has the same version")
	}
	for marker, want := range map[string]any{"m": "m", "": nil} {
		if _, err := p.Restart(t.Context(), "a", "web", marker); err != nil {
			t.Fatal(err)
		}
		var body map[string]map[string]map[string]map[string]map[string]any
		if err := json.Unmarshal([]byte(patched), &body); err != nil || !strings.Contains(patched, "restartedAt") {
			t.Fatalf("%s: %v", patched, err)
		}
		if got := body["spec"]["template"]["metadata"]["annotations"][annotationRestartedAt]; got != want {
			t.Errorf("marker %q sends %v", marker, got)
		}
	}
	_, err = p.Rollout(t.Context(), "a", "gone")
	if _, err2 := p.Restart(t.Context(), "a", "gone", "m"); !errors.Is(err, reconcile.ErrNotInCluster) || !errors.Is(err2, reconcile.ErrNotInCluster) {
		t.Errorf("an app that went: %v, %v", err, err2)
	}
}
