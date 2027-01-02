package api_test

import (
	"context"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/api"
	"github.com/serendip-infra/serendip-infra/core/identity"
	computekube "github.com/serendip-infra/serendip-infra/providers/compute/kubernetes"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// TestLiveKubectl has the real kubectl go through Serendip's own handlers to
// a real, throwaway cluster. Only signing in is a stand-in.
//
//	SERENDIP_ACCESS_KUBECONFIG=… go test ./api -run TestLiveKubectl -v
func TestLiveKubectl(t *testing.T) {
	path := os.Getenv("SERENDIP_ACCESS_KUBECONFIG")
	if path == "" {
		t.Skip("SERENDIP_ACCESS_KUBECONFIG isn't set: needs a throwaway cluster")
	}
	cfg, err := kube.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	client, err := kube.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := computekube.NewProvider(client, computekube.Config{PlatformNamespaces: map[string][]string{"kube-system": {"cluster"}, "platform-one": {"x"}},
		ManagedLabels: []string{"example.dev/component", "example.dev/project"}, EnvironmentLabel: "example.dev/environment", ReservedNames: []string{"serendip-", "kube-"}})
	if err := p.EnsureAccessRules(t.Context()); err != nil {
		t.Fatal(err)
	}
	w := newClusterWorldOn(t, p)
	w.gate.env = w.id["dev"]
	to, _ := url.Parse(w.url)
	front := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(to)) // kubectl sends a token over TLS only
	t.Cleanup(front.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: front.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "config")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	command := func(ctx context.Context, token string, args ...string) *exec.Cmd {
		c := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", empty, "--cache-dir", filepath.Join(dir, "cache"), "--server", front.URL + "/v1/cluster", "--certificate-authority", ca, "--token", token}, args...)...)
		c.WaitDelay = time.Second
		return c
	}
	ctl := func(token, stdin string, args ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		c := command(ctx, token, args...)
		c.Stdin = strings.NewReader(stdin)
		out, err := c.CombinedOutput()
		return string(out), err
	}
	can := func(want, token, stdin string, args ...string) string {
		t.Helper()
		out, err := ctl(token, stdin, args...)
		if err != nil || !strings.Contains(out, want) {
			t.Errorf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return out
	}
	cannot := func(why, token, stdin string, args ...string) {
		t.Helper()
		if out, err := ctl(token, stdin, args...); err == nil || !strings.Contains(out, why) {
			t.Errorf("kubectl %s went on, or didn't say %q: %v\n%s", strings.Join(args, " "), why, err, out)
		}
	}
	const owner, reader = "tok-admin", "tok-member"
	ns := fmt.Sprintf("live-kubectl-%d", time.Now().Unix()%100000)
	can("created", owner, "", "create", "namespace", ns)
	t.Cleanup(func() {
		_ = client.Delete(context.Background(), "/api/v1/namespaces/"+ns)
	})
	in := func(args ...string) []string { return append([]string{"-n", ns}, args...) }
	app := func(image string) string {
		return `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web"},"spec":{"replicas":1,"selector":{"matchLabels":{"app":"web"}},"template":{"metadata":{"labels":{"app":"web"}},"spec":{"terminationGracePeriodSeconds":1,"containers":[{"name":"c","image":"` + image + `","command":["sh","-c","echo hello from web; sleep 3600"]}]}}}}`
	}
	const image = "registry.k8s.io/e2e-test-images/busybox:1.36.1-1"
	can("created", owner, app(image), in("create", "-f", "-")...)
	can("successfully rolled out", owner, "", in("rollout", "status", "deployment/web", "--timeout=50s")...)

	// Everyday work.
	can("web-", reader, "", in("get", "pods", "-o", "wide")...)
	can("NAME", reader, "", "get", "nodes")
	can("Replicas:", reader, "", in("describe", "deployment", "web")...)
	can("hello from web", owner, "", in("logs", "deployment/web")...)
	can("yes", owner, "", in("auth", "can-i", "list", "pods")...)
	can("scaled", owner, "", in("scale", "deployment/web", "--replicas=2")...)
	can("restarted", owner, "", in("rollout", "restart", "deployment/web")...)
	can("configured", owner, app(image), in("apply", "-f", "-")...)
	can("serverside-applied", owner, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"c"},"data":{"a":"b"}}`, in("apply", "--server-side", "-f", "-")...)
	can("annotated", owner, "", in("annotate", "deployment/web", "note=x")...)
	can("successfully rolled out", owner, "", in("rollout", "status", "deployment/web", "--timeout=50s")...)

	// What isn't.
	cannot("needs an Approval", owner, "", in("scale", "deployment/web", "--replicas=0")...)
	cannot("needs an Approval", owner, "", in("patch", "deployment/web", "-p", `{"spec":{"replicas":0}}`)...)
	cannot("needs an Approval", owner, "", in("delete", "deployment/web")...)
	cannot("needs an Approval", owner, "", "delete", "namespace", ns)
	cannot("Secrets", owner, "", in("get", "secrets")...)
	cannot("Secrets", owner, "", in("create", "secret", "generic", "s", "--from-literal=a=b")...)
	cannot("no tokens", owner, "", in("create", "token", "default")...)
	cannot("Access", owner, "", in("create", "rolebinding", "x", "--clusterrole=cluster-admin", "--user=me")...)
	cannot("the platform's own", owner, "", "-n", "kube-system", "create", "configmap", "x")
	// kubectl says it, and ends as if it had worked.
	if out, _ := ctl(owner, "", "cordon", "serendip-t010-control-plane"); !strings.Contains(out, "Machines are changed in Serendip") {
		t.Errorf("cordon: %s", out)
	}
	cannot("serendip/clusteraccess/write", reader, "", in("scale", "deployment/web", "--replicas=3")...)
	cannot("serendip/components/logs/read", reader, "", in("logs", "deployment/web")...)
	cannot("", owner, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"root"},"spec":{"hostPID":true,"containers":[{"name":"c","image":"`+image+`"}]}}`, in("create", "-f", "-")...)

	// A shell, then a port-forward, over kubectl's own websockets.
	cannot("password", owner, "", in("exec", "deployment/web", "--", "echo", "hi")...)
	r, _ := http.NewRequest("POST", w.url+"/v1/clusteraccess/confirm", nil)
	r.Header.Set("Authorization", "Bearer "+owner)
	r.Header.Set(api.SignInProofHeader, "proof:sub-admin")
	if res, err := w.client.Do(r); err != nil || res.StatusCode != 204 {
		t.Fatalf("the password: %v %v", res, err)
	}
	can("hi there", owner, "echo hi there\nexit\n", in("exec", "-i", "deployment/web", "--", "sh")...)
	can("created", owner, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"http"},"spec":{"terminationGracePeriodSeconds":1,"containers":[{"name":"c","image":"`+image+`","command":["sh","-c","echo served > /tmp/index.html; httpd -f -p 8080 -h /tmp"]}]}}`, in("create", "-f", "-")...)
	can("condition met", owner, "", in("wait", "--for=condition=Ready", "pod/http", "--timeout=40s")...)
	fctx, stop := context.WithCancel(t.Context())
	defer stop()
	forward := command(fctx, owner, in("port-forward", "pod/http", "18123:8080")...)
	out, _ := forward.StdoutPipe()
	if err := forward.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := out.Read(make([]byte, 100)); err != nil {
		t.Fatalf("port-forward: %v", err)
	}
	res, err := http.Get("http://127.0.0.1:18123/index.html")
	if err != nil {
		t.Errorf("through port-forward: %v", err)
	} else {
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if string(b) != "served\n" {
			t.Errorf("through port-forward: %q", b)
		}
	}
	stop()
	_ = forward.Wait()
	cannot("its controller makes again", owner, "", in("delete", "pod", "http", "--wait=false")...)
	pod, err := ctl(owner, "", in("get", "pods", "-l", "app=web", "-o", "name")...)
	if err != nil {
		t.Fatal(pod)
	}
	can("deleted", owner, "", in("delete", strings.Fields(pod)[0], "--wait=false")...)

	// Blocking somebody ends what they have open (criterion 13).
	watch := command(t.Context(), reader, in("get", "pods", "--watch-only")...)
	if err := watch.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = watch.Wait(); close(ended) }()
	select {
	case <-ended:
		t.Fatal("the watch ended by itself")
	case <-time.After(3 * time.Second):
	}
	w.access.Set("sub-member", identity.AccessState{Blocked: true, Version: 1})
	began := time.Now()
	select {
	case <-ended:
		t.Logf("a blocked person's watch ended after %s", time.Since(began).Round(time.Millisecond))
	case <-time.After(10 * time.Second):
		_ = watch.Process.Kill()
		t.Error("a blocked person's watch went on for 10 s")
	}

	all := strings.Join(w.entries(), "\n")
	for _, s := range []string{"spec.replicas=2", "| session | done |", "portforward", "| session | done | " + ns, ns + "/configmaps c |"} {
		if !strings.Contains(all, s) {
			t.Errorf("no entry with %q in\n%s", s, all)
		}
	}
	if strings.Contains(all, "hello from web") {
		t.Error("an entry has a value")
	}
}
