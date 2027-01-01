package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/audit"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
	"github.com/serendip-infra/serendip-infra/providers/application/openchoreo"
	compute "github.com/serendip-infra/serendip-infra/providers/compute/kubernetes"
	"github.com/serendip-infra/serendip-infra/providers/gateway/kgateway"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// The live checks of spec 041 T005, on the throwaway kind cluster t041-place
// (SERENDIP_PLACEMENT_KUBECONFIG): the gateway and the application platform by
// Serendip's own installers, and the placement's reconciler with a clock ten
// minutes ahead. The app is testdata/trials/steady, loaded as trial/steady:1
// on every machine, and as trial/steady:2 with one that never opens its port
// (SILENT=yes) on worker2 and worker3 only. Its binary is /steady on the control-plane machine.

const (
	liveCP, livePlatform, liveApps = "t041-place-control-plane", "t041-place-worker", "t041-place-worker2"
	liveNodePort                   = 31480
	liveTypePath                   = "/apis/openchoreo.dev/v1alpha1/clustercomponenttypes/serendip-service"
	liveProject                    = "11111111-0000-4000-8000-000000000009"
)

type liveReturn struct {
	t      *testing.T
	ctx    context.Context
	client *kubernetes.Client
	plat   *openchoreo.Provider
	place  *reconcile.PlacementReconciler
	ns     sqlite.NodeStores
	apps   string // the apps machine's Node
	ahead  time.Duration
	app    resource.Application
	env    resource.Environment
	copies int // how many a deploy asks for, 0 for the type's own
}

func (l *liveReturn) must(err error) {
	l.t.Helper()
	if err != nil {
		l.t.Fatal(err)
	}
}

func liveMeta(id, name string, owner resource.Kind, ownerID string) resource.Metadata {
	return resource.Metadata{ID: id, Name: name, OwnerRefs: []resource.OwnerRef{{Kind: owner, ID: ownerID}}}
}

func newLiveReturn(t *testing.T, limit time.Duration) *liveReturn {
	t.Helper()
	path := os.Getenv("SERENDIP_PLACEMENT_KUBECONFIG")
	if path == "" {
		t.Skip("SERENDIP_PLACEMENT_KUBECONFIG isn't set")
	}
	ctx, cancel := context.WithTimeout(audit.WithActor(context.Background(), "test"), limit)
	t.Cleanup(cancel)
	l := &liveReturn{t: t, ctx: ctx}
	cfg, err := kubernetes.LoadConfig(path)
	l.must(err)
	l.client, err = kubernetes.NewClient(cfg)
	l.must(err)
	if _, err := l.client.Get(ctx, "/api/v1/nodes/"+liveCP); err != nil {
		t.Fatalf("not the throwaway cluster: %v", err)
	}
	l.plat = openchoreo.NewProvider(l.client, reconcile.GatewayEndpoint{Name: kgateway.GatewayName, Namespace: kgateway.Namespace, Host: "localhost", Port: liveNodePort})
	l.app = resource.Application{Metadata: liveMeta("11111111-0000-4000-8000-000000000001", "trial", resource.KindProject, liveProject)}
	l.env = resource.Environment{Metadata: liveMeta("33333333-0000-4000-8000-000000000001", "production", resource.KindProject, liveProject)}
	return l
}

// placed adds the pools: a platform machine, an apps machine and the rules.
// more are further apps machines.
func (l *liveReturn) placed(more ...string) *liveReturn {
	l.t.Helper()
	p := compute.NewProvider(l.client, compute.Config{PlatformNamespaces: platformPackages(), AppsNamespaces: []string{"live-builds"},
		ManagedLabels: openchoreo.ManagedLabels, ComponentLabel: openchoreo.ComponentLabel, EnvironmentLabel: openchoreo.EnvironmentLabel})
	db, err := sqlite.Open(l.ctx, filepath.Join(l.t.TempDir(), "live.db"))
	l.must(err)
	l.t.Cleanup(func() { db.Close() })
	l.must(sqlite.Migrate(l.ctx, db))
	l.ns = sqlite.NewNodeStores(db, nil)
	machines := map[string]string{liveCP: "", livePlatform: resource.PoolPlatform, liveApps: resource.PoolApps}
	for _, name := range more {
		machines[name] = resource.PoolApps
	}
	if len(more) == 0 { // another test may have left it in the pool
		l.kubectl("label", "node", liveApps2, "serendip.dev/pool-", "serendip.dev/serves-apps-", "serendip.dev/keeps-apps-")
	}
	for name, pool := range machines {
		n := resource.Node{Metadata: resource.Metadata{Name: name}, Spec: resource.NodeSpec{Role: resource.NodeRoleWorker, Pool: pool},
			Status: resource.NodeStatus{Phase: resource.NodeJoined, ClusterName: name, Ready: "True"}}
		if pool == "" {
			n.Spec.Role, n.Status.Primary = resource.NodeRoleControlPlane, true
		}
		n, err := l.ns.Nodes.Create(l.ctx, n)
		l.must(err)
		if name == liveApps {
			l.apps = n.Metadata.ID
		}
	}
	l.place = reconcile.NewPlacementReconciler(l.ns.Pools, l.ns.Nodes, p).WithClock(func() time.Time { return time.Now().Add(l.ahead) }).
		FindApps(func(context.Context, string, string) (string, error) { return "the-deployment", nil })
	return l
}

func (l *liveReturn) pass() (again bool) {
	l.t.Helper()
	err := l.place.Reconcile(l.ctx, reconcile.PlacementRef)
	var r reconcile.RequeueAfter
	if again = errors.As(err, &r); !again {
		l.must(err)
	}
	return again
}

func (l *liveReturn) settle() {
	l.t.Helper()
	for l.pass() {
		time.Sleep(time.Second)
	}
}

// off takes the apps machine away as Serendip sees it, or brings it back,
// and lets the placement follow.
func (l *liveReturn) off(off bool) {
	l.t.Helper()
	n, err := l.ns.Nodes.Get(l.ctx, l.apps)
	l.must(err)
	n.Status.Ready = "True"
	if off {
		n.Status.Ready = "False"
	}
	_, err = l.ns.Nodes.Update(l.ctx, n)
	l.must(err)
	_, err = l.client.Patch(l.ctx, "/api/v1/nodes/"+liveApps, map[string]any{"spec": map[string]any{"unschedulable": off}})
	l.must(err)
	l.settle()
}

func (l *liveReturn) component(name, image string) resource.Component {
	c := resource.Component{Metadata: liveMeta("22222222-0000-4000-8000-0000000000"+name[len(name)-2:], name, resource.KindApplication, l.app.Metadata.ID)}
	c.Spec = resource.ComponentSpec{Image: image, Env: map[string]string{"START": "4s"}, Ports: []resource.ComponentPort{{Name: "http", Port: 8080, Expose: true}}}
	return c
}

// deploy runs comp once, or with wait until it's ready.
func (l *liveReturn) deploy(comp resource.Component, x reconcile.DeployExtras, wait bool) reconcile.DeploymentObservation {
	l.t.Helper()
	d := resource.Deployment{Metadata: liveMeta("dep-"+comp.Metadata.Name, comp.Metadata.Name, resource.KindEnvironment, l.env.Metadata.ID)}
	d.Spec.Component = comp.Metadata.ID
	if l.copies > 0 {
		d.Spec.Overrides.Config = map[string]any{"replicas": l.copies}
	}
	for {
		_, _, _, err := l.plat.EnsureApplication(l.ctx, l.app)
		l.must(err)
		_, err = l.plat.EnsureComponent(l.ctx, l.app, comp)
		l.must(err)
		o, err := l.plat.Deploy(l.ctx, l.app, comp, l.env, d, x)
		l.must(err)
		if !wait || o.Ready && !o.RolloutPending && len(o.Endpoints) == 1 {
			return o
		}
		time.Sleep(time.Second)
	}
}

func (l *liveReturn) kubectl(args ...string) string {
	l.t.Helper()
	out, err := exec.CommandContext(l.ctx, "docker", append([]string{"exec", liveCP, "kubectl", "--kubeconfig=/etc/kubernetes/admin.conf"}, args...)...).CombinedOutput()
	if err != nil {
		l.t.Fatalf("kubectl %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

type livePod struct{ namespace, name, node, phase string }

// pods are the app's copies that aren't on their way out. Each test has one
// app at a time.
func (l *liveReturn) pods() (out []livePod) {
	l.t.Helper()
	raw := l.kubectl("get", "pods", "-A", "-l", openchoreo.ComponentLabel, "-o",
		`jsonpath={range .items[*]}{.metadata.namespace} {.metadata.name} {.spec.nodeName}/{.status.phase} {.metadata.deletionTimestamp}{"\n"}{end}`)
	for line := range strings.Lines(raw) {
		if f := strings.Fields(line); len(f) == 3 {
			node, phase, _ := strings.Cut(f[2], "/")
			out = append(out, livePod{f[0], f[1], node, phase})
		}
	}
	return out
}

// calls sends 20 requests a second through the gateway.
func (l *liveReturn) calls(url string, long time.Duration) <-chan string {
	host, path, _ := strings.Cut(strings.TrimPrefix(url, "http://"), "/")
	name, _, _ := strings.Cut(host, ":")
	done := make(chan string, 1)
	script := fmt.Sprintf("ip=$(getent ahostsv4 %s | awk '{print $1; exit}'); grep -q ' %s$' /etc/hosts || echo \"$ip %s\" >> /etc/hosts; /steady call http://%s:%d/%s %s", livePlatform, name, name, name, liveNodePort, path, long)
	go func() {
		out, err := exec.CommandContext(l.ctx, "docker", "exec", liveCP, "sh", "-c", script).CombinedOutput()
		if err != nil {
			out = append(out, err.Error()...)
		}
		done <- string(out)
	}()
	return done
}

func (l *liveReturn) remove(comp resource.Component) {
	l.t.Helper()
	l.must(l.plat.Undeploy(l.ctx, resource.Deployment{Metadata: resource.Metadata{ID: "dep-" + comp.Metadata.Name}}))
	for len(l.pods()) > 0 {
		time.Sleep(time.Second)
	}
}

// borrowed is what the apps pool says runs on a borrowed machine. Kind's own
// storage helper is outside its pool too, and isn't in it.
func (l *liveReturn) borrowed() []resource.PoolWork {
	l.t.Helper()
	p, err := l.ns.Pools.Get(l.ctx, resource.PoolApps)
	l.must(err)
	return slices.DeleteFunc(p.Status.Outside, func(w resource.PoolWork) bool { return w.Reason != resource.PoolWorkBorrowed })
}

// noneFailed checks what a caller printed.
func (l *liveReturn) noneFailed(out string) {
	l.t.Helper()
	l.t.Log(out)
	if !strings.Contains(out, " requests, 0 failed") {
		l.t.Error("requests failed")
	}
}

// TestReturnLiveInstall puts the platform on the cluster. A few minutes, once.
func TestReturnLiveInstall(t *testing.T) {
	l := newLiveReturn(t, 15*time.Minute)
	path := os.Getenv("SERENDIP_PLACEMENT_KUBECONFIG")
	gd, err := kgateway.NewDeployer(l.client, path)
	l.must(err)
	l.must(gd.Ensure(l.ctx))
	pd, err := openchoreo.NewDeployer(l.client, path)
	l.must(err)
	l.must(pd.Ensure(l.ctx))
	gw := kgateway.NewProvider(l.client, "localhost", liveNodePort, openchoreo.GatewayProxyLabels())
	for {
		ep, ok, _, msg, err := gw.EnsureGateway(l.ctx)
		if err == nil && ok {
			l.must(ensurePlatformFoundations(l.ctx, l.client, openchoreo.NewDataPlane(l.client), ep))
			return
		}
		if l.ctx.Err() != nil {
			t.Fatal(msg, err)
		}
		time.Sleep(3 * time.Second)
	}
}

// TestReturnLive: criterion 19 on kind. An app on a borrowed machine goes
// back at 20 requests a second, and none fails. Run it with -count=3, and
// once with SERENDIP_RETURN_REAL=1, which waits the ten minutes.
func TestReturnLive(t *testing.T) {
	long, limit := 40*time.Second, 3*time.Minute
	wait := os.Getenv("SERENDIP_RETURN_REAL") != ""
	if wait {
		long, limit = 11*time.Minute+30*time.Second, 15*time.Minute
	}
	l := newLiveReturn(t, limit).placed()
	comp := l.component("steady-01", "trial/steady:1")
	l.off(true)
	o := l.deploy(comp, reconcile.DeployExtras{}, true)
	if pods := l.pods(); len(pods) != 1 || pods[0].node != livePlatform {
		t.Fatalf("before: %+v", pods)
	}
	l.off(false)
	calls := l.calls(o.Endpoints[0].URL, long)
	time.Sleep(3 * time.Second)
	began := time.Now()
	if !wait {
		l.ahead = 11 * time.Minute
	}
	for {
		l.settle()
		if len(l.borrowed()) == 0 {
			break
		}
		time.Sleep(5 * time.Second)
	}
	t.Logf("back after %s", time.Since(began).Round(time.Second))
	l.noneFailed(<-calls)
	if pods := l.pods(); len(pods) != 1 || pods[0].node != liveApps {
		t.Errorf("after: %+v", pods)
	}
	if o := l.deploy(comp, reconcile.DeployExtras{}, false); !o.Ready {
		t.Errorf("afterwards: %+v", o)
	}
	l.remove(comp)
}

// TestReturnLiveNeverReady: the new copy never opens its port, so the old
// one goes on, and the app is as it was afterwards.
func TestReturnLiveNeverReady(t *testing.T) {
	l := newLiveReturn(t, 3*time.Minute).placed()
	comp := l.component("silent-02", "trial/steady:2")
	l.off(true)
	o := l.deploy(comp, reconcile.DeployExtras{}, true)
	l.off(false)
	before := l.pods()
	calls := l.calls(o.Endpoints[0].URL, 45*time.Second)
	l.ahead = 11 * time.Minute
	for range 3 {
		l.pass()
		time.Sleep(time.Second)
	}
	time.Sleep(15 * time.Second)
	during := l.pods()
	mid := l.deploy(comp, reconcile.DeployExtras{}, false)
	t.Logf("with a new copy that isn't ready: %+v, the app %v %s %s", during, mid.Ready, mid.Reason, mid.Message)
	l.ahead = 20 * time.Minute
	l.pass() // given up, and written
	l.pass() // undone
	time.Sleep(10 * time.Second)
	after := l.pods()
	l.noneFailed(<-calls)
	p, err := l.ns.Pools.Get(l.ctx, resource.PoolApps)
	l.must(err)
	if len(during) != 2 || !slices.Equal(before, after) || len(p.Status.Stayed) != 1 || p.Status.Returning != nil {
		t.Errorf("before %+v, during %+v, after %+v, status %+v", before, during, after, p.Status)
	}
	l.remove(comp)
}

// TestReturnLiveUpdate: an app from before isn't restarted by an update of
// Serendip, and gets its check with its next deploy; and an app that gets a
// volume, and loses it, changes how it's replaced.
func TestReturnLiveUpdate(t *testing.T) {
	l := newLiveReturn(t, 4*time.Minute)
	comp := l.component("update-03", "trial/steady:1")
	obj, err := l.client.Get(l.ctx, liveTypePath)
	l.must(err)
	var spec map[string]any
	l.must(json.Unmarshal(obj.Spec, &spec))
	props := spec["environmentConfigs"].(map[string]any)["openAPIV3Schema"].(map[string]any)["properties"].(map[string]any)
	delete(props, "serendipServing")
	spec["resources"] = slices.DeleteFunc(spec["resources"].([]any), func(r any) bool {
		return strings.Contains(fmt.Sprint(r.(map[string]any)["template"]), "PodDisruptionBudget")
	})
	for _, r := range spec["resources"].([]any) {
		if r := r.(map[string]any); r["id"] == "deployment" {
			ds := r["template"].(map[string]any)["spec"].(map[string]any)
			ds["strategy"] = `${size(environmentConfigs.serendipVolumes) > 0 ? dyn({"type": "Recreate"}) : oc_omit()}`
			pod := ds["template"].(map[string]any)["spec"].(map[string]any)
			delete(pod, "tolerations")
			delete(pod, "topologySpreadConstraints")
			c := pod["containers"].([]any)[0].(map[string]any)
			delete(c, "readinessProbe")
			delete(c, "lifecycle")
		}
	}
	raw, err := json.Marshal(spec)
	l.must(err)
	_, err = l.client.Apply(l.ctx, liveTypePath, kubernetes.Object{APIVersion: obj.APIVersion, Kind: obj.Kind,
		Metadata: kubernetes.ObjectMeta{Name: "serendip-service"}, Spec: raw}, kubernetes.FieldManager)
	l.must(err)
	t.Cleanup(func() { _ = openchoreo.EnsurePlatformDefaults(context.Background(), l.client) })
	o := l.deploy(comp, reconcile.DeployExtras{}, true)
	was := l.pods()
	ns := was[0].namespace

	l.must(openchoreo.EnsurePlatformDefaults(l.ctx, l.client))
	n := l.deploy(comp, reconcile.DeployExtras{}, true)
	time.Sleep(10 * time.Second)
	how := func() string {
		return l.kubectl("get", "deploy", "-n", ns, "-l", openchoreo.ComponentLabel, "-o",
			`jsonpath={range .items[*]}{.metadata.name}{" "}{.spec.strategy}{" "}{.spec.template.spec.containers[0].readinessProbe}{" "}{.spec.template.spec.containers[0].lifecycle}{"\n"}{end}`)
	}
	now := l.pods()
	t.Logf("after the update: %s", how())
	if o.Release == n.Release || !slices.Equal(was, now) {
		t.Errorf("the update: release %s to %s, copies %+v to %+v", o.Release, n.Release, was, now)
	}

	comp.Spec.Env["START"] = "3s"
	l.deploy(comp, reconcile.DeployExtras{}, true)
	if got := how(); !strings.Contains(got, `"tcpSocket":{"port":8080}`) || !strings.Contains(got, `"sleep":{"seconds":5}`) || !strings.Contains(got, `"maxUnavailable":0`) {
		t.Errorf("after a deploy: %s", got)
	}

	path := "/api/v1/namespaces/" + ns + "/persistentvolumeclaims"
	t.Cleanup(func() { _ = l.client.Delete(context.Background(), path+"/live") })
	claim, err := json.Marshal(map[string]any{"accessModes": []string{"ReadWriteOnce"}, "resources": map[string]any{"requests": map[string]string{"storage": "10Mi"}}})
	l.must(err)
	_, err = l.client.Create(l.ctx, path, kubernetes.Object{APIVersion: "v1", Kind: "PersistentVolumeClaim",
		Metadata: kubernetes.ObjectMeta{Name: "live"}, Spec: claim})
	l.must(err)
	l.deploy(comp, reconcile.DeployExtras{Volumes: []reconcile.PodVolume{{Name: "data", Claim: "live", MountPath: "/data"}}}, true)
	if got := how(); !strings.Contains(got, `"Recreate"`) || strings.Contains(got, `"preStop"`) || !strings.Contains(got, "tcpSocket") {
		t.Errorf("with files: %s", got)
	}
	l.deploy(comp, reconcile.DeployExtras{DetachClaims: []string{"live"}}, true)
	if got := how(); !strings.Contains(got, `"maxUnavailable":0`) || !strings.Contains(got, `"preStop"`) {
		t.Errorf("without files again: %s", got)
	}
	l.remove(comp)
}

// TestReturnLiveFlaps: the apps machine stops reporting three times, each
// seen by the cluster itself. Ten minutes aren't enough after that, an hour
// is. Kubernetes takes most of a minute to notice each.
func TestReturnLiveFlaps(t *testing.T) {
	l := newLiveReturn(t, 8*time.Minute).placed()
	kubelet := func(do string) {
		out, err := exec.CommandContext(l.ctx, "docker", "exec", liveApps, "systemctl", do, "kubelet").CombinedOutput()
		if err != nil {
			t.Fatalf("%s the kubelet: %v: %s", do, err, out)
		}
	}
	t.Cleanup(func() { _ = exec.Command("docker", "exec", liveApps, "systemctl", "start", "kubelet").Run() })
	comp := l.component("flaps-04", "trial/steady:1")
	l.off(true)
	l.deploy(comp, reconcile.DeployExtras{}, true)
	l.off(false)
	for i := range 3 {
		for _, step := range []struct{ do, ready string }{{"stop", "Unknown"}, {"start", "True"}} {
			kubelet(step.do)
			for l.kubectl("get", "node", liveApps, "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`) != step.ready {
				time.Sleep(time.Second)
			}
			// Every other failure is over before a pass looks.
			if i%2 == 0 || step.do == "start" {
				l.pass()
			}
		}
	}
	n, err := l.ns.Nodes.Get(l.ctx, l.apps)
	l.must(err)
	l.ahead = 50 * time.Minute
	l.pass()
	p, err := l.ns.Pools.Get(l.ctx, resource.PoolApps)
	l.must(err)
	t.Logf("failures %v, 50 minutes later %+v", n.Status.Placement.Failures, l.borrowed())
	if len(n.Status.Placement.Failures) != 3 || p.Status.Returning != nil || len(l.borrowed()) != 1 {
		t.Errorf("used after 50 minutes: %+v", p.Status)
	}
	l.ahead = 61 * time.Minute
	l.settle()
	if pods := l.pods(); len(pods) != 1 || pods[0].node != liveApps {
		t.Errorf("not back after an hour: %+v", pods)
	}
	l.remove(comp)
}
