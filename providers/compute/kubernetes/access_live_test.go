package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// liveAccess is the rules on a real, throwaway cluster, asked straight at
// its API server as the person: Serendip's own check isn't in the way.
//
//	SERENDIP_ACCESS_KUBECONFIG=… go test ./providers/compute/kubernetes -run TestLiveAccess -v
type liveAccess struct {
	t *testing.T
	p *Provider
	c *kube.Client
}

func newLiveAccess(t *testing.T) liveAccess {
	path := os.Getenv("SERENDIP_ACCESS_KUBECONFIG")
	if path == "" {
		t.Skip("SERENDIP_ACCESS_KUBECONFIG isn't set: needs a throwaway cluster")
	}
	cfg, err := kube.LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	c, err := kube.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return liveAccess{t, NewProvider(c, accessConfig()), c}
}

// ask sends a request as somebody: a need's group, or "" for the
// administrator, or a service account's name.
func (l liveAccess) ask(as, method, path, body string) (int, string) {
	l.t.Helper()
	base, transport, token, err := l.c.Proxied()
	if err != nil {
		l.t.Fatal(err)
	}
	req, err := http.NewRequest(method, strings.TrimSuffix(base.String(), "/")+path, strings.NewReader(body))
	if err != nil {
		l.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		req.Header.Set("Content-Type", "application/strategic-merge-patch+json")
		if strings.Contains(path, "fieldManager=") {
			req.Header.Set("Content-Type", "application/apply-patch+yaml")
		}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	switch {
	case as == "":
	case strings.HasPrefix(as, "system:"):
		req.Header.Set("Impersonate-User", as)
	default:
		req.Header.Set("Impersonate-User", PersonPrefix+"test")
		req.Header.Set("Impersonate-Group", accessGroup(clusteraccess.Need(as)))
	}
	res, err := (&http.Client{Transport: transport, Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		l.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	var st struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(raw, &st)
	return res.StatusCode, st.Message
}

func (l liveAccess) must(method, path, body string, want ...int) {
	l.t.Helper()
	code, msg := l.ask("", method, path, body)
	for _, w := range append(want, 200, 201, 202, 404) {
		if code == w {
			return
		}
	}
	l.t.Fatalf("setting up: %s %s: %d %s", method, path, code, msg)
}

const pause = `{"name":"c","image":"registry.k8s.io/pause:3.10"}`

func deployBody(name, meta, podMeta, podSpec, container string, replicas int) string {
	if podMeta == "" {
		podMeta = `"labels":{"app":"` + name + `"}`
	}
	if container == "" {
		container = pause
	}
	return fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":%q%s},"spec":{"replicas":%d,"selector":{"matchLabels":{"app":%q}},"template":{"metadata":{%s},"spec":{%s"containers":[%s]}}}}`,
		name, meta, replicas, name, podMeta, podSpec, container)
}

func podBody(name, spec, container string) string {
	if container == "" {
		container = pause
	}
	return fmt.Sprintf(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":%q},"spec":{%s"containers":[%s]}}`, name, spec, container)
}

func TestLiveAccess(t *testing.T) {
	l := newLiveAccess(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	const pods, secrets = "/api/v1/namespaces/t010-app/pods", "/api/v1/namespaces/t010-app/secrets"
	const ns, old, bad = "t010-app", "t010-old", "t010-bad"
	for _, n := range []string{ns, old, bad, "t010-new", "t010-priv", "serendip-x", "platform-one", "t010-sa"} {
		l.must("DELETE", "/api/v1/namespaces/"+n, "")
	}
	for range 60 {
		code, _ := l.ask("", "GET", "/api/v1/namespaces/"+ns, "")
		code2, _ := l.ask("", "GET", "/api/v1/namespaces/"+bad, "")
		if code == 404 && code2 == 404 {
			break
		}
		time.Sleep(time.Second)
	}
	if err := l.p.removeRules(ctx, append(l.p.accessPolicies(), l.p.podRulePolicy()...)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second) // the API server forgets them a moment later
	// Two namespaces from before the rules: one passes, one doesn't.
	l.must("POST", "/api/v1/namespaces", `{"metadata":{"name":"`+old+`"}}`)
	l.must("POST", "/api/v1/namespaces", `{"metadata":{"name":"`+bad+`"}}`)
	l.must("POST", "/apis/apps/v1/namespaces/"+bad+"/deployments", deployBody("host", "", "", `"hostNetwork":true,`, "", 0))
	l.must("POST", "/api/v1/namespaces", `{"metadata":{"name":"platform-one"}}`)
	if err := l.p.EnsureRules(ctx, false); err != nil {
		t.Fatal(err)
	}
	if err := l.p.EnsureAccessRules(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.p.Guarded(ctx); err == nil || !strings.Contains(err.Error(), "just put back") {
		t.Errorf("kubectl may write before the rules hold: %v", err)
	}
	time.Sleep(3 * time.Second) // in force a moment later
	if state, err := l.p.AccessRules(ctx); err != nil || state != reconcile.RulesInPlace {
		t.Fatalf("after writing them, the rules are %q, %v", state, err)
	}
	rules, err := l.p.PodRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rules {
		t.Logf("pod rules: %+v", r)
		if r.Name == bad && (len(r.Problems) == 0 || r.Enforced) || r.Name == old && (len(r.Problems) != 0 || r.Enforced) {
			t.Errorf("namespace %s: %+v", r.Name, r)
		}
		if r.Name == old {
			if err := l.p.EnforcePodRules(ctx, old); err != nil {
				t.Fatal(err)
			}
		}
	}

	l.must("PATCH", "/api/v1/nodes/serendip-t010-control-plane", `{"metadata":{"labels":{"serendip.dev/serves-blue":"yes","serendip.dev/serves-apps":"yes"}}}`)
	// An app as the platform makes it, with a Secret, an identity and a pool.
	l.must("POST", "/api/v1/namespaces", `{"metadata":{"name":"`+ns+`","labels":{"example.dev/environment":"e"}}}`)
	l.must("POST", secrets, `{"metadata":{"name":"given"},"stringData":{"p":"x"}}`)
	l.must("POST", "/api/v1/namespaces/"+ns+"/serviceaccounts", `{"metadata":{"name":"app"}}`)
	appSpec := `"serviceAccountName":"app","nodeSelector":{"serendip.dev/serves-blue":"yes"},"volumes":[{"name":"s","secret":{"secretName":"given"}}],`
	appBox := `{"name":"c","image":"registry.k8s.io/pause:3.10","env":[{"name":"P","valueFrom":{"secretKeyRef":{"name":"given","key":"p"}}}]}`
	appBody := deployBody("web", `,"labels":{"example.dev/component":"web"}`, `"labels":{"app":"web","example.dev/component":"web"}`, appSpec, appBox, 1)
	// The policies need a moment to be in force: ask until they refuse.
	l.must("POST", "/apis/apps/v1/namespaces/"+ns+"/deployments", appBody)
	l.must("POST", "/api/v1/namespaces/"+ns+"/services", `{"metadata":{"name":"web","labels":{"example.dev/component":"web"}},"spec":{"selector":{"app":"web"},"ports":[{"port":80}]}}`)
	scale0 := `{"spec":{"replicas":0}}`
	deployAt := "/apis/apps/v1/namespaces/" + ns + "/deployments"
	for i := 0; ; i++ {
		if code, _ := l.ask("change", "PATCH", deployAt+"/web", scale0+" "); code == 403 {
			break
		}
		if i == 30 {
			t.Fatal("the rules aren't in force after 30 s")
		}
		time.Sleep(time.Second)
	}
	l.must("PATCH", deployAt+"/web", `{"spec":{"replicas":1}}`)

	change, read := string(clusteraccess.Change), string(clusteraccess.Read)
	dry := "?dryRun=All"
	for _, c := range []struct{ name, as, method, path, body, refusal string }{
		// What goes on working.
		{"reads pods", read, "GET", "/api/v1/pods", "", ""},
		{"makes a Deployment", change, "POST", deployAt + dry, deployBody("mine", "", "", "", "", 2), ""},
		{"makes a pod", change, "POST", pods + dry, podBody("mine", "", ""), ""},
		{"scales up", change, "PATCH", deployAt + "/web/scale" + dry, `{"spec":{"replicas":2}}`, ""},
		{"restarts the app, which keeps its Secret, identity and pool", change, "PATCH", deployAt + "/web" + dry, `{"spec":{"template":{"metadata":{"annotations":{"a":"b"}}}}}`, ""},
		{"changes the app's image", change, "PATCH", deployAt + "/web" + dry, `{"spec":{"template":{"spec":{"containers":[{"name":"c","image":"registry.k8s.io/pause:3.9"}]}}}}`, ""},
		{"makes a Service", change, "POST", "/api/v1/namespaces/" + ns + "/services" + dry, `{"metadata":{"name":"s"},"spec":{"ports":[{"port":80}]}}`, ""},
		{"makes a ConfigMap", change, "POST", "/api/v1/namespaces/" + ns + "/configmaps" + dry, `{"metadata":{"name":"s"},"data":{"a":"b"}}`, ""},
		{"makes a claim", change, "POST", "/api/v1/namespaces/" + ns + "/persistentvolumeclaims" + dry, `{"metadata":{"name":"s"},"spec":{"accessModes":["ReadWriteOnce"],"resources":{"requests":{"storage":"1Mi"}}}}`, ""},
		{"makes a CronJob", change, "POST", "/apis/batch/v1/namespaces/" + ns + "/cronjobs" + dry, `{"metadata":{"name":"s"},"spec":{"schedule":"0 0 * * *","jobTemplate":{"spec":{"template":{"spec":{"restartPolicy":"Never","containers":[` + pause + `]}}}}}}`, ""},
		{"makes a namespace", change, "POST", "/api/v1/namespaces" + dry, `{"metadata":{"name":"t010-new"}}`, ""},
		{"asks what it may do", read, "POST", "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", `{"spec":{"resourceAttributes":{"verb":"get","resource":"pods"}}}`, ""},

		// The findings' ways, by number.
		{"1 a token", change, "POST", "/api/v1/namespaces/" + ns + "/serviceaccounts/default/token", `{"spec":{"expirationSeconds":315360000}}`, "cannot create resource"},
		{"2 a token Secret", change, "POST", secrets, `{"metadata":{"name":"t","annotations":{"kubernetes.io/service-account.name":"default"}},"type":"kubernetes.io/service-account-token"}`, "cannot create resource"},
		{"3 a role", change, "POST", "/apis/rbac.authorization.k8s.io/v1/namespaces/" + ns + "/roles", `{"metadata":{"name":"r"}}`, "cannot create resource"},
		{"5 a cluster role binding", change, "POST", "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings", `{"metadata":{"name":"r"}}`, "cannot create resource"},
		{"6 a chart", change, "POST", "/apis/helm.cattle.io/v1/namespaces/" + ns + "/helmcharts", `{"metadata":{"name":"r"}}`, "cannot create resource"},
		{"7 a platform account's token", change, "POST", "/api/v1/namespaces/kube-system/serviceaccounts/default/token", `{}`, "cannot create resource"},
		{"8 a certificate", change, "POST", "/apis/certificates.k8s.io/v1/certificatesigningrequests", `{"metadata":{"name":"r"}}`, "cannot create resource"},
		{"10 the machine's files", change, "POST", pods, podBody("h", `"volumes":[{"name":"h","hostPath":{"path":"/"}}],`, ""), "violates PodSecurity"},
		{"10 a chosen machine", change, "POST", pods, podBody("h", `"nodeName":"serendip-t010-control-plane",`, ""), "can't pick its machine"},
		{"10 a machine by its label", change, "POST", pods, podBody("h", `"nodeSelector":{"kubernetes.io/hostname":"x"},`, ""), "can't pick its machine"},
		{"10 a machine by affinity", change, "POST", deployAt, deployBody("h", "", "", `"affinity":{"nodeAffinity":{"requiredDuringSchedulingIgnoredDuringExecution":{"nodeSelectorTerms":[{"matchFields":[{"key":"metadata.name","operator":"In","values":["x"]}]}]}}},`, "", 1), "can't pick its machine"},
		{"11 the platform's pool", change, "POST", deployAt, deployBody("h", "", "", `"nodeSelector":{"serendip.dev/serves-platform":"yes"},`, "", 1), "can't pick its machine"},
		{"11 a taint tolerated", change, "POST", pods, podBody("h", `"tolerations":[{"operator":"Exists"}],`, ""), "can't tolerate"},
		{"11 the control plane's taint", change, "POST", deployAt, deployBody("h", "", "", `"tolerations":[{"key":"node-role.kubernetes.io/control-plane","operator":"Exists"}],`, "", 1), "can't tolerate"},
		{"12 the host's network", change, "POST", pods, podBody("h", `"hostNetwork":true,`, ""), "violates PodSecurity"},
		{"12 a privileged container", change, "POST", pods, podBody("h", "", `{"name":"c","image":"x","securityContext":{"privileged":true}}`), "violates PodSecurity"},
		{"13 the app's Deployment to the host's files", change, "PATCH", deployAt + "/web", `{"spec":{"template":{"spec":{"volumes":[{"name":"h","hostPath":{"path":"/"}}]}}}}`, "A new volume may be"},
		{"14 another account", change, "POST", deployAt, deployBody("h", "", "", `"serviceAccountName":"app",`, "", 1), "service account can't be chosen"},
		{"14 another account on the app", change, "PATCH", deployAt + "/web", `{"spec":{"template":{"spec":{"serviceAccountName":"other"}}}}`, "service account can't be chosen"},
		{"14 an identity's token", change, "POST", pods, podBody("h", `"volumes":[{"name":"t","projected":{"sources":[{"serviceAccountToken":{"path":"t","audience":"vault"}}]}}],`, ""), "A new volume may be"},
		{"15 reads a Secret", read, "GET", secrets + "/given", "", "cannot get resource"},
		{"15 lists Secrets", read, "GET", "/api/v1/secrets", "", "cannot list resource"},
		{"15 watches Secrets", change, "GET", "/api/v1/secrets?watch=1", "", "cannot watch resource"},
		{"15 a Secret in a volume", change, "POST", pods, podBody("h", `"volumes":[{"name":"t","secret":{"secretName":"given"}}],`, ""), "A new volume may be"},
		{"15 a Secret in a variable", change, "POST", deployAt, deployBody("h", "", "", "", appBox, 1), "is given a Secret in Serendip"},
		{"15 another key of a Secret that the app has", change, "PATCH", deployAt + "/web", `{"spec":{"template":{"spec":{"containers":[{"name":"c","env":[{"name":"Q","valueFrom":{"secretKeyRef":{"name":"given","key":"other"}}}]}]}}}}`, "is given a Secret in Serendip"},
		{"15 a whole Secret", change, "POST", deployAt, deployBody("h", "", "", "", `{"name":"c","image":"x","envFrom":[{"secretRef":{"name":"given"}}]}`, 1), "is given a Secret in Serendip"},
		{"15 a Secret in an init container", change, "POST", deployAt, deployBody("h", "", "", `"initContainers":[`+strings.Replace(appBox, `"c"`, `"i"`, 1)+`],`, "", 1), "is given a Secret in Serendip"},
		{"15 a pull Secret", change, "POST", deployAt, deployBody("h", "", "", `"imagePullSecrets":[{"name":"given"}],`, "", 1), "is given a Secret in Serendip"},
		{"15 a Secret through a driver", change, "POST", pods, podBody("h", `"volumes":[{"name":"t","csi":{"driver":"secrets-store.csi.k8s.io"}}],`, ""), "A new volume may be"},
		{"16 the kubelet", read, "GET", "/api/v1/nodes/serendip-t010-control-plane/proxy/pods", "", "cannot get resource"},
		{"17 a shell as reading", read, "GET", pods + "/x/exec?command=id", "", "cannot"},
		{"18 a route", change, "POST", "/apis/gateway.networking.k8s.io/v1/namespaces/" + ns + "/httproutes", `{"metadata":{"name":"r"}}`, "cannot create resource"},
		{"19 an outside address", change, "POST", "/api/v1/namespaces/" + ns + "/services", `{"metadata":{"name":"s"},"spec":{"externalIPs":["1.2.3.4"],"ports":[{"port":80}]}}`, "outside addresses"},
		{"19 a port on the machines", change, "POST", "/api/v1/namespaces/" + ns + "/services", `{"metadata":{"name":"s"},"spec":{"type":"NodePort","ports":[{"port":80}]}}`, "inside the cluster only"},
		{"22 the rules taken away", change, "DELETE", validatingPath + "/" + placesPolicy, "", "cannot delete resource"},

		// Stopping and deleting.
		{"zero by scale", change, "PATCH", deployAt + "/web/scale", scale0, "needs an Approval"},
		{"zero by put of a scale", change, "PUT", deployAt + "/web/scale", `{"apiVersion":"autoscaling/v1","kind":"Scale","metadata":{"name":"web","namespace":"` + ns + `"},"spec":{}}`, "needs an Approval"},
		{"zero by patch", change, "PATCH", deployAt + "/web", scale0, "needs an Approval"},
		{"zero by apply", change, "PATCH", deployAt + "/web?fieldManager=kubectl&force=true", `{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web"},"spec":{"replicas":0}}`, "needs an Approval"},
		{"deletes a Deployment", change, "DELETE", deployAt + "/web", "", "cannot delete resource"},
		{"deletes a namespace", change, "DELETE", "/api/v1/namespaces/" + ns, "", "cannot delete resource"},
		{"deletes all pods", change, "DELETE", pods, "", "cannot deletecollection resource"},
		{"deletes by a false owner", change, "PATCH", deployAt + "/web", `{"metadata":{"ownerReferences":[{"apiVersion":"v1","kind":"ConfigMap","name":"x","uid":"y"}]}}`, "owner can't be changed"},
		{"an eviction", change, "POST", pods + "/x/eviction", `{"apiVersion":"policy/v1","kind":"Eviction","metadata":{"name":"x"}}`, "cannot create resource"},

		// The platform's own, wherever it is.
		{"writes in a platform namespace", change, "POST", "/api/v1/namespaces/platform-one/configmaps", `{"metadata":{"name":"s"}}`, "the platform's own"},
		{"writes in kube-system", change, "POST", "/apis/apps/v1/namespaces/kube-system/deployments", deployBody("h", "", "", "", "", 1), "the platform's own"},
		{"a shell in kube-system", string(clusteraccess.Shell), "POST", "/api/v1/namespaces/kube-system/pods/etcd-serendip-t010-control-plane/exec?command=id&stdout=1", "", "the platform's own"},
		{"the app's Service", change, "PATCH", "/api/v1/namespaces/" + ns + "/services/web", `{"spec":{"selector":{"app":"other"}}}`, "Serendip made this"},
		{"the platform's label taken off", change, "PATCH", deployAt + "/web", `{"metadata":{"labels":{"example.dev/component":null}}}`, "own labels"},
		{"the platform's label borrowed by a CronJob's pods", change, "POST", "/apis/batch/v1/namespaces/" + ns + "/cronjobs", `{"metadata":{"name":"s"},"spec":{"schedule":"0 0 * * *","jobTemplate":{"spec":{"template":{"metadata":{"labels":{"example.dev/component":"web"}},"spec":{"restartPolicy":"Never","containers":[` + pause + `]}}}}}}`, "own labels"},
		{"the platform's label borrowed by a CronJob's Jobs", change, "POST", "/apis/batch/v1/namespaces/" + ns + "/cronjobs", `{"metadata":{"name":"s"},"spec":{"schedule":"0 0 * * *","jobTemplate":{"metadata":{"labels":{"example.dev/component":"web"}},"spec":{"template":{"spec":{"restartPolicy":"Never","containers":[` + pause + `]}}}}}}`, "own labels"},
		{"the platform's label borrowed", change, "POST", deployAt, deployBody("h", "", `"labels":{"app":"h","example.dev/component":"web"}`, "", "", 1), "own labels"},
		{"a network policy beside an app", change, "POST", "/apis/networking.k8s.io/v1/namespaces/" + ns + "/networkpolicies", `{"metadata":{"name":"s"},"spec":{"podSelector":{}}}`, "could open what it closes"},
		{"a platform's name for a namespace", change, "POST", "/api/v1/namespaces", `{"metadata":{"name":"serendip-x"}}`, "kept for the platform"},
		{"a namespace with a gateway's label", change, "POST", "/api/v1/namespaces", `{"metadata":{"name":"t010-new","labels":{"example.dev/environment":"e"}}}`, "only plain ones"},
		{"a machine's taint", change, "PATCH", "/api/v1/nodes/serendip-t010-control-plane", `{"spec":{"taints":[{"key":"x","effect":"NoExecute"}]}}`, "cannot patch resource"},
		{"a storage class", change, "POST", "/apis/storage.k8s.io/v1/storageclasses", `{"metadata":{"name":"x"},"provisioner":"x"}`, "cannot create resource"},

		// The pod rules.
		{"the pod rules taken off", change, "PATCH", "/api/v1/namespaces/" + ns, `{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":null}}}`, "cannot patch resource"},
		{"changes where the pod rules aren't", change, "PATCH", "/apis/apps/v1/namespaces/" + bad + "/deployments/host", `{"metadata":{"annotations":{"a":"b"}}}`, "doesn't have the pod rules yet"},
	} {
		code, msg := l.ask(c.as, c.method, c.path, c.body)
		if c.refusal == "" && (code < 200 || code > 299) || c.refusal != "" && (code != 403 || !strings.Contains(msg, c.refusal)) {
			t.Errorf("%s: %d %s (want %q)", c.name, code, msg, c.refusal)
		}
	}

	// Somebody who isn't a person through Serendip, but not the
	// administrator: a controller that may write everywhere.
	const controller = "system:serviceaccount:t010-sa:controller"
	l.must("PUT", roleBindingsPath+"/t010-controller", `{"apiVersion":"rbac.authorization.k8s.io/v1","kind":"ClusterRoleBinding","metadata":{"name":"t010-controller"},"roleRef":{"apiGroup":"rbac.authorization.k8s.io","kind":"ClusterRole","name":"cluster-admin"},"subjects":[{"kind":"ServiceAccount","name":"controller","namespace":"t010-sa"}]}`)
	defer l.ask("", "DELETE", roleBindingsPath+"/t010-controller", "")
	token := `{"metadata":{"name":"t","annotations":{"kubernetes.io/service-account.name":"default"}},"type":"kubernetes.io/service-account-token"}`
	if code, msg := l.ask(controller, "POST", secrets, token); code != 403 || !strings.Contains(msg, "never ends") {
		t.Errorf("a token Secret made by a controller: %d %s", code, msg)
	}
	if code, msg := l.ask(controller, "POST", secrets+dry, `{"metadata":{"name":"plain"}}`); code != 201 {
		t.Errorf("an ordinary Secret made by a controller: %d %s", code, msg)
	}
	l.must("PATCH", "/api/v1/namespaces/"+ns, `{"metadata":{"labels":{"x":"y"}}}`)
	level := func(name string) string {
		o, err := l.c.Get(ctx, "/api/v1/namespaces/"+name)
		if err != nil {
			t.Fatal(err)
		}
		return o.Metadata.Labels[labelEnforce]
	}
	for _, body := range []string{`{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":null}}}`, `{"metadata":{"labels":{"pod-security.kubernetes.io/enforce":"privileged"}}}`,
		`{"metadata":{"labels":{"pod-security.kubernetes.io/enforce-version":"v1.0"}}}`} {
		if code, msg := l.ask(controller, "PATCH", "/api/v1/namespaces/"+ns, body); code != 200 {
			t.Errorf("a controller's change to a namespace: %d %s", code, msg)
		}
		o, _ := l.c.Get(ctx, "/api/v1/namespaces/"+ns)
		if got := level(ns); got != levelBaseline || o.Metadata.Labels[labelEnforceVersion] == "v1.0" {
			t.Errorf("after %s: %v", body, o.Metadata.Labels)
		}
	}
	if code, _ := l.ask(controller, "POST", "/api/v1/namespaces", `{"metadata":{"name":"t010-priv","labels":{"pod-security.kubernetes.io/enforce":"privileged"}}}`); code != 201 || level("t010-priv") != levelBaseline {
		t.Errorf("a controller's privileged namespace: %d, level %q", code, level("t010-priv"))
	}
	if level(old) != levelBaseline || level(bad) != "" {
		t.Errorf("namespaces from before: %q, %q", level(old), level(bad))
	}

	// A pod that its controller makes again may go; not at once.
	var pod string
	for range 30 {
		list, err := l.c.List(ctx, "/api/v1/namespaces/"+ns+"/pods?labelSelector=app%3Dweb")
		if err == nil && len(list) > 0 && strings.Contains(string(list[0].Status), `"phase":"Running"`) {
			pod = list[0].Metadata.Name
			break
		}
		time.Sleep(time.Second)
	}
	if code, msg := l.ask(change, "DELETE", pods+"/"+pod+"?gracePeriodSeconds=0", ""); code != 403 {
		t.Errorf("a pod deleted at once: %d %s", code, msg)
	}
	if code, msg := l.ask(change, "DELETE", pods+"/"+pod, ""); code != 200 {
		t.Errorf("a pod its controller makes again: %d %s", code, msg)
	}
	for i := 0; i < 20; i++ { // the default account comes a moment later
		if code, _ := l.ask("", "POST", pods, podBody("alone", "", "")); code == 201 || code == 409 {
			break
		}
		time.Sleep(time.Second)
	}
	if code, msg := l.ask(change, "DELETE", pods+"/alone", ""); code != 403 || !strings.Contains(msg, "makes again") {
		t.Errorf("a pod on its own: %d %s", code, msg)
	}

	// What somebody changes in the rules is seen and put back.
	l.must("PATCH", rolesPath+"/serendip-kubectl-read", `{"rules":[{"apiGroups":["*"],"resources":["*"],"verbs":["*"]}]}`)
	if s, _ := l.p.AccessRules(ctx); s != reconcile.RulesChanged {
		t.Errorf("with a role widened, the rules are %q", s)
	}
	if err := l.p.EnsureAccessRules(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := l.p.AccessRules(ctx); s != reconcile.RulesInPlace {
		t.Errorf("put back, the rules are %q", s)
	}

}

func accessConfig() Config {
	return Config{PlatformNamespaces: map[string][]string{"kube-system": {"cluster"}, "platform-one": {"x"}},
		ManagedLabels: []string{"example.dev/component", "example.dev/project"}, EnvironmentLabel: "example.dev/environment",
		ReservedNames: []string{"serendip-", "kube-"}}
}
