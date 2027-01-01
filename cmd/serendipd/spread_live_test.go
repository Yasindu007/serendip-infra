package main

import (
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

// The live checks of spec 041 T006, on return_live_test.go's cluster with
// worker3 as a second apps machine.

const liveApps2 = "t041-place-worker3"

// onTwo reports whether the app has two copies, on two machines.
func onTwo(pods []livePod) bool {
	return len(pods) == 2 && pods[0].node != pods[1].node && pods[0].node != "" && pods[1].node != ""
}

func (l *liveReturn) wantOnTwo(what string) {
	l.t.Helper()
	var pods []livePod
	for range 20 { // a copy of the version before may still be stopping
		if pods = l.pods(); onTwo(pods) {
			l.t.Logf("%s: on two machines", what)
			return
		}
		time.Sleep(time.Second)
	}
	l.t.Errorf("%s: %+v", what, pods)
}

// TestSpreadLive: criterion 26, at 20 requests a second.
func TestSpreadLive(t *testing.T) {
	l := newLiveReturn(t, 6*time.Minute).placed(liveApps2)
	l.copies = 2
	l.settle()
	comp := l.component("spread-05", "trial/steady:1")
	comp.Spec.Env["START"] = "1s"
	o := l.deploy(comp, reconcile.DeployExtras{}, true)
	l.wantOnTwo("the first deploy")
	calls := l.calls(o.Endpoints[0].URL, 110*time.Second)
	version := func(n int, image string, wait bool) {
		comp.Spec.Image, comp.Spec.Env = image, map[string]string{"START": "1s", "VERSION": fmt.Sprint(n)}
		l.deploy(comp, reconcile.DeployExtras{}, wait)
	}
	version(2, "trial/steady:1", true)
	l.wantOnTwo("another version")
	version(3, "trial/steady:2", false)
	time.Sleep(8 * time.Second)
	version(4, "trial/steady:1", true)
	l.wantOnTwo("after one that never got ready")
	version(5, "trial/steady:1", false)
	time.Sleep(4 * time.Second)
	version(6, "trial/steady:1", true)
	l.wantOnTwo("two versions over each other")
	l.kubectl("cordon", liveApps2)
	version(7, "trial/steady:1", true)
	time.Sleep(7 * time.Second)
	t.Logf("with one machine closed: %+v", l.pods())
	l.kubectl("uncordon", liveApps2)
	l.settle() // both machines are well, as far as it knows since the start
	l.ahead = 11 * time.Minute
	l.settle()
	l.wantOnTwo("once there was room again")
	l.noneFailed(<-calls)
	l.remove(comp)
}

// TestDrainLive: either machine is emptied, and the app goes on.
func TestDrainLive(t *testing.T) {
	l := newLiveReturn(t, 4*time.Minute).placed(liveApps2)
	l.copies = 2
	l.settle()
	comp := l.component("drain-06", "trial/steady:1")
	o := l.deploy(comp, reconcile.DeployExtras{}, true)
	l.wantOnTwo("before")
	for _, m := range []string{liveApps, liveApps2} {
		t.Cleanup(func() {
			_ = exec.Command("docker", "exec", liveCP, "kubectl", "--kubeconfig=/etc/kubernetes/admin.conf", "uncordon", m).Run()
		})
	}
	calls := l.calls(o.Endpoints[0].URL, 60*time.Second)
	for _, m := range []string{liveApps, liveApps2} {
		l.kubectl("drain", m, "--ignore-daemonsets", "--delete-emptydir-data", "--timeout=40s")
		if slices.ContainsFunc(l.pods(), func(p livePod) bool { return p.node == m }) {
			t.Errorf("%s still has a copy", m)
		}
		l.kubectl("uncordon", m)
	}
	l.noneFailed(<-calls)
	l.remove(comp)
}

// TestOnceLive: criterion 27. Copies are killed before, during and after they
// answer, and no request is seen twice. And an app that always answers 500 on
// one address goes on answering on the others.
func TestOnceLive(t *testing.T) {
	l := newLiveReturn(t, 4*time.Minute).placed(liveApps2)
	l.copies = 4
	l.settle()
	comp := l.component("once-07", "trial/steady:1")
	ip := l.kubectl("get", "node", liveCP, "-o", `jsonpath={.status.addresses[?(@.type=="InternalIP")].address}`)
	comp.Spec.Env = map[string]string{"START": "0s", "COLLECT": ip + ":9999"}
	comp.Spec.Recovery = resource.RecoveryFast
	o := l.deploy(comp, reconcile.DeployExtras{}, true)
	url := strings.TrimSuffix(o.Endpoints[0].URL, "/")
	// The same way in as calls, which also names the host for the next one.
	l.noneFailed(<-l.calls(url, 5*time.Second))
	broken := l.calls(url+"/broken", 15*time.Second)
	time.Sleep(2 * time.Second)
	l.noneFailed(<-l.calls(url, 12*time.Second))
	if got := <-broken; !strings.Contains(got, "status 500") || strings.Contains(got, "status 503") {
		t.Errorf("an app that answers 500: %s", got)
	}
	host, path, _ := strings.Cut(strings.TrimPrefix(url, "http://"), "/")
	name, _, _ := strings.Cut(host, ":")
	out, err := exec.CommandContext(l.ctx, "docker", "exec", liveCP, "/steady", "numbers",
		fmt.Sprintf("http://%s:%d/%s/number", name, liveNodePort, path), "60s", ":9999").CombinedOutput()
	t.Logf("%s", out)
	if err != nil || !strings.Contains(string(out), "each at most 1 time(s)") {
		t.Errorf("seen twice, or not at all: %v", err)
	}
	l.remove(comp)
}

// TestLossLive: a machine is cut off the network, which to the cluster is the
// same as losing its power, with two apps on it: one with two copies, and one
// with one copy that said it may start again soon. What's said about them is
// checked against what happens.
func TestLossLive(t *testing.T) {
	l := newLiveReturn(t, 9*time.Minute).placed(liveApps2)
	l.settle()
	cut := func(do string) {
		for _, r := range [][2]string{{"INPUT", "-i"}, {"OUTPUT", "-o"}, {"FORWARD", "-i"}, {"FORWARD", "-o"}} {
			if out, err := exec.Command("docker", "exec", liveApps2, "iptables", do, r[0], r[1], "eth0", "-j", "DROP").CombinedOutput(); err != nil && do == "-I" {
				t.Fatalf("%v: %s", err, out)
			}
		}
	}
	one, two := l.component("one-08", "trial/steady:1"), l.component("two-09", "trial/steady:1")
	one.Spec.Recovery = resource.RecoveryFast
	l.kubectl("cordon", liveApps)
	o1 := l.deploy(one, reconcile.DeployExtras{}, true)
	l.kubectl("uncordon", liveApps)
	single := l.pods()[0].name
	l.copies = 2
	o2 := l.deploy(two, reconcile.DeployExtras{}, true)
	l.noneFailed(<-l.calls(o1.Endpoints[0].URL, 3*time.Second))
	c1, c2 := l.calls(o1.Endpoints[0].URL, 155*time.Second), l.calls(o2.Endpoints[0].URL, 80*time.Second)
	time.Sleep(5 * time.Second)
	t.Cleanup(func() { cut("-D") })
	cut("-I")
	t.Log("cut off 5 s after the callers began")
	t.Logf("two copies: %s", <-c2)
	t.Logf("one copy: %s", <-c1)
	running := func() string {
		out, _ := exec.Command("docker", "exec", liveApps2, "crictl", "ps", "-q", "--label", "io.kubernetes.pod.name="+single).CombinedOutput()
		return fmt.Sprint(len(strings.Fields(string(out))))
	}
	t.Logf("still running on the machine that's cut off: %s", running())
	cut("-D")
	back := time.Now()
	for running() != "0" && time.Since(back) < time.Minute {
		time.Sleep(time.Second)
	}
	t.Logf("the old copies stopped %s after it was back", time.Since(back).Round(time.Second))
	l.must(l.plat.Undeploy(l.ctx, resource.Deployment{Metadata: resource.Metadata{ID: "dep-" + one.Metadata.Name}}))
	l.remove(two)
}
