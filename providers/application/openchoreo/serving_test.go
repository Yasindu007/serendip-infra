package openchoreo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// openSpec is an app with a port open to the outside, beside another.
var openSpec = resource.ComponentSpec{Image: "nginx:1", Ports: []resource.ComponentPort{{Name: "admin", Port: 9000}, {Name: "http", Port: 80, Expose: true}}}

func servingGiven(t *testing.T, api *fakeAPI) string {
	t.Helper()
	v, ok := bindingOf(t, api).ComponentTypeEnvironmentConfigs[servingProperty]
	if !ok {
		return ""
	}
	return string(mustJSON(v))
}

// oldType takes the serving property out of the installed type, as in a
// version of Serendip before it.
func (f *fakeAPI) oldType() {
	old := componentTypeSpec()
	delete(old["environmentConfigs"].(map[string]any)["openAPIV3Schema"].(map[string]any)["properties"].(map[string]any), servingProperty)
	f.put(clusterPath("clustercomponenttypes")+"/"+componentTypeName, kubernetes.Object{Metadata: kubernetes.ObjectMeta{Name: componentTypeName}, Spec: mustJSON(old)})
}

func TestDeploy_ServingAtTheFirstDeploy(t *testing.T) {
	for name, tt := range map[string]struct {
		spec resource.ComponentSpec
		want string
	}{
		"an open port":              {openSpec, `{"port":80,"spread":true,"stopAfter":5}`},
		"none open":                 {webSpec, `{"spread":true,"stopAfter":5}`},
		"none open, a path is said": {resource.ComponentSpec{Image: "a:1", Ports: webSpec.Ports, HealthPath: "/healthz"}, `{"port":80,"spread":true,"stopAfter":5}`},
	} {
		t.Run(name, func(t *testing.T) {
			api := newFakeAPI().withComponentType()
			p := NewProvider(newTestKubeClient(t, api.handler(t)), testGateway)
			for range 2 {
				if _, err := p.Deploy(context.Background(), testApp(), testComp(tt.spec), testEnv(), testDeployment(resource.DeploymentSpec{}), reconcile.DeployExtras{}); err != nil {
					t.Fatal(err)
				}
				if got := servingGiven(t, api); got != tt.want {
					t.Errorf("serving = %s, want %s", got, tt.want)
				}
			}
			var rel kubernetes.Object
			for path, o := range api.objects {
				if strings.Contains(path, "/componentreleases/") {
					rel = o
				}
			}
			if got := healthPath(rel); got != tt.spec.HealthPath {
				t.Errorf("the release's health path = %q", got)
			}
		})
	}
}

// An app that runs from before isn't restarted by an update of Serendip, nor
// by a change of how many copies it has; what restarts it anyway brings it.
func TestDeploy_ServingWaitsForADeploy(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*resource.Component, *resource.Deployment, *reconcile.DeployExtras)
		want   bool
	}{
		"nothing changes": {func(*resource.Component, *resource.Deployment, *reconcile.DeployExtras) {}, false},
		"more copies": {func(_ *resource.Component, d *resource.Deployment, _ *reconcile.DeployExtras) {
			d.Spec.Overrides.Config = map[string]any{"replicas": 2}
		}, false},
		"another image": {func(c *resource.Component, _ *resource.Deployment, _ *reconcile.DeployExtras) {
			c.Spec.Image = "nginx:2"
		}, true},
		"a health path": {func(c *resource.Component, _ *resource.Deployment, _ *reconcile.DeployExtras) {
			c.Spec.HealthPath = "/up"
		}, true},
		"a faster recovery": {func(c *resource.Component, _ *resource.Deployment, _ *reconcile.DeployExtras) {
			c.Spec.Recovery = resource.RecoveryFast
		}, true},
		"a variable": {func(_ *resource.Component, d *resource.Deployment, _ *reconcile.DeployExtras) {
			d.Spec.Overrides.Env = map[string]string{"A": "2"}
		}, true},
		"a secret's value": {func(_ *resource.Component, _ *resource.Deployment, x *reconcile.DeployExtras) {
			x.SecretEnvVersion = "v2"
		}, true},
		"another pool": {func(_ *resource.Component, _ *resource.Deployment, x *reconcile.DeployExtras) { x.Pool = "gpu" }, true},
	} {
		t.Run(name, func(t *testing.T) {
			api := newFakeAPI().withComponentType()
			api.oldType()
			client := newTestKubeClient(t, api.handler(t))
			comp, d, x := testComp(openSpec), testDeployment(resource.DeploymentSpec{}), reconcile.DeployExtras{}
			deploy := func(p *Provider) {
				t.Helper()
				if _, err := p.Deploy(context.Background(), testApp(), comp, testEnv(), d, x); err != nil {
					t.Fatal(err)
				}
			}
			deploy(NewProvider(client, testGateway))
			if got := servingGiven(t, api); got != "" {
				t.Fatalf("the type from before was given %s", got)
			}
			// The update: a new type, and so a new release with the same in it.
			api.withComponentType()
			p := NewProvider(client, testGateway)
			before := bindingOf(t, api).ReleaseName
			deploy(p)
			deploy(p)
			if got := servingGiven(t, api); got != "" || bindingOf(t, api).ReleaseName == before {
				t.Fatalf("the update itself gave %q", got)
			}
			tt.change(&comp, &d, &x)
			deploy(p)
			deploy(p)
			if got := servingGiven(t, api) != ""; got != tt.want {
				t.Errorf("given: %v, want %v", got, tt.want)
			}
		})
	}
}

// Rolled back to a release from before, an app has neither.
func TestDeploy_ServingNotWithAnOldRelease(t *testing.T) {
	api := newFakeAPI().withComponentType()
	api.oldType()
	p := NewProvider(newTestKubeClient(t, api.handler(t)), testGateway)
	old, err := p.CreateRelease(context.Background(), testComp(openSpec))
	if err != nil {
		t.Fatal(err)
	}
	api.withComponentType()
	for _, release := range []string{"", old.Name} {
		if _, err := p.Deploy(context.Background(), testApp(), testComp(openSpec), testEnv(), testDeployment(resource.DeploymentSpec{Release: release}), reconcile.DeployExtras{}); err != nil {
			t.Fatal(err)
		}
		if got := servingGiven(t, api) != ""; got != (release == "") {
			t.Errorf("release %q: given %v", release, got)
		}
	}
}

// An app that has the property from before copies were spread keeps what it
// has until something restarts it, and then gets all of it.
func TestDeploy_ServingGrowsWithADeploy(t *testing.T) {
	api := newFakeAPI().withComponentType()
	old := componentTypeSpec()
	props := object(old, servingDefaults...)
	delete(props, "spread")
	delete(props, "awayAfter")
	api.put(clusterPath("clustercomponenttypes")+"/"+componentTypeName, kubernetes.Object{Metadata: kubernetes.ObjectMeta{Name: componentTypeName}, Spec: mustJSON(old)})
	client := newTestKubeClient(t, api.handler(t))
	comp, d := testComp(openSpec), testDeployment(resource.DeploymentSpec{})
	p := NewProvider(client, testGateway)
	step := func(what, want string) {
		t.Helper()
		for range 2 {
			if _, err := p.Deploy(context.Background(), testApp(), comp, testEnv(), d, reconcile.DeployExtras{}); err != nil {
				t.Fatal(err)
			}
			if got := servingGiven(t, api); got != want {
				t.Errorf("%s: %s, want %s", what, got, want)
			}
		}
	}
	step("before", `{"port":80,"stopAfter":5}`)
	api.withComponentType()
	p = NewProvider(client, testGateway)
	step("the update", `{"port":80,"stopAfter":5}`)
	d.Spec.Overrides.Config = map[string]any{"replicas": 2}
	step("more copies", `{"port":80,"stopAfter":5}`)
	comp.Spec.Image = "nginx:2"
	step("another image", `{"port":80,"spread":true,"stopAfter":5}`)
}

// A binding that was deleted and made again starts the app anew, so it gets
// all of the property.
func TestSameBinding(t *testing.T) {
	p := &Provider{keptServing: map[string]kept{"d": {key: "k"}}}
	p.sameBinding("d", "u1")
	p.sameBinding("d", "u1")
	if p.serving["d"] || p.keptServing["d"].uid != "u1" {
		t.Errorf("the same one: %+v", p.keptServing)
	}
	p.sameBinding("d", "u2")
	if _, still := p.keptServing["d"]; still || !p.serving["d"] {
		t.Error("another one keeps less")
	}
}

// Without anything of its own a release is what it was, byte for byte.
func TestWithServing(t *testing.T) {
	spec := json.RawMessage(mustJSON(componentTypeSpec()))
	if got, err := withServing(spec, resource.ComponentSpec{}); err != nil || string(got) != string(spec) {
		t.Errorf("changed without a setting: %v", err)
	}
	both := resource.ComponentSpec{HealthPath: "/up", Recovery: resource.RecoveryFast}
	if got, err := withServing(json.RawMessage(`{"a":1}`), both); err != nil || string(got) != `{"a":1}` {
		t.Errorf("a type from before: %s, %v", got, err)
	}
	got, err := withServing(spec, both)
	if err != nil {
		t.Fatal(err)
	}
	release := kubernetes.Object{Spec: mustJSON(map[string]any{"componentType": map[string]any{"spec": got}})}
	if path, away := healthPath(release), awayAfter(release); path != "/up" || away != 60 {
		t.Errorf("the release has %q and %v", path, away)
	}
}

func TestNotAnswered(t *testing.T) {
	now := time.Now()
	p := &Provider{now: func() time.Time { return now }}
	at := func(after time.Duration, instance string, want bool) {
		t.Helper()
		now = now.Add(after)
		if got := p.notAnswered("d", instance); got != want {
			t.Errorf("after %s, %s: %v", after, instance, got)
		}
	}
	at(0, "web-1/0", false)
	at(29*time.Second, "web-1/0", false)
	at(time.Second, "web-1/0", true)
	at(0, "web-1/1", false) // it started again
	at(answerGrace, "web-1/1", true)

	pod := func(status string) kubernetes.Object {
		return kubernetes.Object{Metadata: kubernetes.ObjectMeta{Name: "web-1"}, Status: json.RawMessage(status)}
	}
	for status, want := range map[string]string{
		`{"containerStatuses":[{"ready":false,"restartCount":2,"state":{"running":{"startedAt":"2026-12-31T00:00:00Z"}}}]}`: "web-1/2",
		`{"containerStatuses":[{"ready":true,"state":{"running":{}}}]}`:                                                     "",
		`{"containerStatuses":[{"ready":false,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}`:                         "",
		``: "",
	} {
		if got := runsUnready(pod(status)); got != want {
			t.Errorf("%s: %q, want %q", status, got, want)
		}
	}
}
