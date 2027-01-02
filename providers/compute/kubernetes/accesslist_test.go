package kubernetes

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
)

// What's on the list, and that everything else is refused.
func TestAccessList_Read(t *testing.T) {
	p := NewProvider(nil, accessConfig())
	const app = "/api/v1/namespaces/shop/"
	for _, c := range []struct {
		request string
		need    clusteraccess.Need // "" is refused
		says    string
	}{
		{"GET /version", clusteraccess.Read, ""},
		{"GET /openapi/v3/apis/apps/v1", clusteraccess.Read, ""},
		{"GET /api/v1/pods", clusteraccess.Read, ""},
		{"GET " + app + "pods/a", clusteraccess.Read, ""},
		{"GET " + app + "pods/a/log?follow=true", clusteraccess.Logs, ""},
		{"GET /api/v1/namespaces/platform-one/pods/a/log", clusteraccess.PlatformLogs, ""},
		{"GET /api/v1/namespaces/platform-one/pods", clusteraccess.Read, ""},
		{"GET " + app + "configmaps", clusteraccess.Read, ""},
		{"GET /api/v1/configmaps", "", "name a namespace"},
		{"GET /api/v1/namespaces/platform-one/configmaps/a", "", "the platform's own"},
		{"GET /api/v1/nodes", clusteraccess.Read, ""},
		{"GET /apis/metrics.k8s.io/v1beta1/nodes", clusteraccess.Read, ""},
		{"GET " + app + "secrets", "", "Secrets"},
		{"GET " + app + "secrets/a?watch=1", "", "Secrets"},
		{"POST " + app + "secrets", "", "Secrets"},
		{"GET /api/v1/watch/secrets", "", "list"},
		{"GET " + app + "serviceaccounts/a", "", "identity"},
		{"POST " + app + "serviceaccounts/a/token", "", "no tokens"},
		{"GET /api/v1/nodes/n/proxy/pods", "", "list"},
		{"GET /api/v1/nodes/n/proxy", "", "Machines"},
		{"GET " + app + "pods/a/proxy", "", "list"},
		{"GET " + app + "services/a/proxy/x", "", "list"},
		{"GET /metrics", "", "list"},
		{"GET /logs/", "", "sends"},
		{"GET /api/v1/namespaces/shop/pods/../secrets", "", "sends"},
		{"GET /api//v1/secrets", "", "sends"},
		{"GET /api/v1/namespaces/shop/pods%2f..%2fsecrets", "", "sends"},
		{"POST " + app + "pods", clusteraccess.Change, ""},
		{"POST /api/v1/namespaces/kube-system/pods", "", "the platform's own"},
		{"PATCH /apis/apps/v1/namespaces/shop/deployments/web", clusteraccess.Change, ""},
		{"PUT /apis/apps/v1/namespaces/shop/deployments/web/scale", clusteraccess.Change, ""},
		{"PATCH /apis/apps/v1/namespaces/shop/deployments/web/status", "", "list"},
		{"DELETE /apis/apps/v1/namespaces/shop/deployments/web", "", "Approval"},
		{"DELETE " + app + "pods/a", clusteraccess.Change, ""},
		{"DELETE " + app + "pods", "", "Approval"},
		{"DELETE /api/v1/namespaces/shop", "", "Approval"},
		{"POST " + app + "pods/a/eviction", "", "drain"},
		{"PATCH " + app + "pods/a/ephemeralcontainers", "", "list"},
		{"POST " + app + "pods/a/exec?command=sh", clusteraccess.Shell, ""},
		{"GET " + app + "pods/a/attach", clusteraccess.Shell, ""},
		{"GET " + app + "pods/a/portforward", clusteraccess.Forward, ""},
		{"POST /api/v1/namespaces/platform-one/pods/a/exec", "", "the platform's own"},
		{"POST /api/v1/namespaces", clusteraccess.Change, ""},
		{"PATCH /api/v1/namespaces/shop", "", "list"},
		{"PUT /api/v1/namespaces/shop/finalize", "", "list"},
		{"PATCH /api/v1/nodes/n", "", "Machines"},
		{"POST /apis/rbac.authorization.k8s.io/v1/namespaces/shop/roles", "", "Access"},
		{"POST /apis/rbac.authorization.k8s.io/v1/clusterrolebindings", "", "Access"},
		{"POST /apis/certificates.k8s.io/v1/certificatesigningrequests", "", "certificates"},
		{"POST /apis/helm.cattle.io/v1/namespaces/shop/helmcharts", "", "chart"},
		{"POST /apis/gateway.networking.k8s.io/v1/namespaces/shop/httproutes", "", "addresses"},
		{"POST /apis/admissionregistration.k8s.io/v1/validatingadmissionpolicies", "", "list"},
		{"POST /apis/brand.new/v1/namespaces/shop/things", "", "list"},
		{"POST /apis/authorization.k8s.io/v1/selfsubjectaccessreviews", clusteraccess.Read, ""},
		{"POST /apis/authorization.k8s.io/v1/subjectaccessreviews", "", "list"},
		{"POST /apis/extensions/v1beta1/namespaces/shop/deployments", "", "list"},
		{"OPTIONS /api/v1/pods", "", "list"},
	} {
		method, path, _ := strings.Cut(c.request, " ")
		r := httptest.NewRequest(method, "http://x/", strings.NewReader("{}"))
		bare, query, _ := strings.Cut(path, "?")
		r.URL.RawQuery = query
		got, err := p.Read(r, bare)
		if got.Need != c.need || (err == nil) != (c.need != "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %q, %v (want %q %q)", c.request, got.Need, err, c.need, c.says)
		}
		if err == nil && got.Stream != (strings.Contains(query, "watch") || strings.Contains(query, "follow") || got.Need == clusteraccess.Shell || got.Need == clusteraccess.Forward) {
			t.Errorf("%s: stream %v", c.request, got.Stream)
		}
	}
}

// Nothing in the query keeps a change from being one.
func TestAccessList_AChangeStaysOne(t *testing.T) {
	p := NewProvider(nil, accessConfig())
	const pod, web = "/api/v1/namespaces/shop/pods/a", "/apis/apps/v1/namespaces/shop/deployments/web"
	for _, c := range []struct {
		method, path, query string
		dry                 bool
	}{
		{"PATCH", web, "watch=true", false}, {"POST", "/api/v1/namespaces/shop/configmaps", "watch=1&follow=true", false}, {"DELETE", pod, "watch=true", false},
		{"DELETE", pod, "dryRun=All", false}, {"PATCH", web, "dryRun=", false}, {"PATCH", web, "dryRun=None", false}, {"PATCH", web, "dryRun=All&dryRun=x", false},
		{"PATCH", web, "dryRun=All", true},
	} {
		got, err := p.Read(httptest.NewRequest(c.method, "http://x/?"+c.query, strings.NewReader("{}")), c.path)
		if err != nil || got.Need != clusteraccess.Change || got.Stream || got.DryRun != c.dry {
			t.Errorf("%s %s?%s: %+v, %v", c.method, c.path, c.query, got, err)
		}
	}
}

// An entry names what's changed, never what it's changed to, but for the
// number of copies.
func TestAccessList_Changes(t *testing.T) {
	p := NewProvider(nil, accessConfig())
	for _, c := range []struct{ kind, body, want string }{
		{"application/strategic-merge-patch+json", `{"spec":{"replicas":3,"template":{"spec":{"containers":[{"name":"c","env":[{"name":"P","value":"secret"}]}]}}}}`,
			"spec.replicas=3 spec.template.spec.containers"},
		{"application/json-patch+json", `[{"op":"replace","path":"/spec/replicas","value":0},{"op":"add","path":"/metadata/labels/a","value":"secret"}]`,
			"metadata.labels.a spec.replicas=0"},
		{"application/json", `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"x","annotations":{"k":"secret"}},"data":{"password":"secret"}}`,
			"data.password metadata.annotations.k metadata.name"},
		{"application/apply-patch+yaml", "spec:\n  a: secret", "(not JSON: the fields aren't listed)"},
	} {
		r := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.kind)
		got, err := p.Read(r, "/apis/apps/v1/namespaces/shop/deployments/web")
		if err != nil || strings.Join(got.Changes, " ") != c.want {
			t.Errorf("%s: %q, %v, want %q", c.body, got.Changes, err, c.want)
		}
	}
	r := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader("x"))
	r.Header.Set("Content-Type", "application/vnd.kubernetes.protobuf")
	if _, err := p.Read(r, "/apis/apps/v1/namespaces/shop/deployments/web"); err == nil {
		t.Error("a change that can't be read was let through")
	}
	// The binary form: a name for a Namespace, and a Scale's number.
	message := func(n byte, b string) string { return string([]byte{n<<3 | 2, byte(len(b))}) + b }
	envelope := func(object string) string { return "k8s\x00" + message(1, message(1, "v1")) + message(2, object) }
	for _, c := range []struct{ method, path, body, object, want string }{
		{"POST", "/api/v1/namespaces", envelope(message(1, message(1, "shop"))), "namespaces shop", "(in the cluster's binary form: the fields aren't listed)"},
		{"PUT", "/apis/apps/v1/namespaces/shop/deployments/web/scale", envelope(message(1, message(1, "web")) + message(2, "\x08\x03")), "deployments.apps/scale web", "spec.replicas=3"},
		{"PUT", "/apis/apps/v1/namespaces/shop/deployments/web/scale", envelope(message(1, message(1, "web")) + message(2, "")), "deployments.apps/scale web", "spec.replicas=0"},
	} {
		r := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		r.Header.Set("Content-Type", "application/vnd.kubernetes.protobuf")
		got, err := p.Read(r, c.path)
		if err != nil || got.Object != c.object || strings.Join(got.Changes, " ") != c.want {
			t.Errorf("%s: %+v, %v", c.path, got, err)
		}
	}
}

// The cluster's roles are the same list, and hold nothing that the findings
// showed a way around with.
func TestAccessList_Roles(t *testing.T) {
	roles, bindings := accessRoles()
	if len(roles) != len(allNeeds) || len(bindings) != len(roles) {
		t.Fatalf("%d roles, %d bindings", len(roles), len(bindings))
	}
	for i, role := range roles {
		if s := bindings[i].Subjects; len(s) != 1 || s[0].Name != accessGroup(allNeeds[i]) {
			t.Errorf("%s is given to %v", role.Metadata.Name, s)
		}
		for _, r := range role.Rules {
			for _, res := range r.Resources {
				base, sub, _ := strings.Cut(res, "/")
				if strings.Contains(res+strings.Join(r.Verbs, "")+strings.Join(r.APIGroups, ""), "*") || sub == "proxy" || sub == "token" || sub == "ephemeralcontainers" ||
					slices.Contains([]string{"secrets", "serviceaccounts", "roles", "rolebindings", "clusterroles", "clusterrolebindings", "certificatesigningrequests", "helmcharts", "httproutes"}, base) {
					t.Errorf("%s allows %v %v", role.Metadata.Name, r.Verbs, res)
				}
			}
			for _, v := range r.Verbs {
				if slices.Contains([]string{"impersonate", "bind", "escalate", "deletecollection"}, v) || v == "delete" && !slices.Equal(r.Resources, []string{"pods"}) {
					t.Errorf("%s allows %s on %v", role.Metadata.Name, v, r.Resources)
				}
			}
		}
	}
}

func TestPodRules_Resting(t *testing.T) {
	for name, c := range map[string]struct {
		pod  string
		fine bool
	}{
		"plain":          {`{"containers":[{"name":"c"}]}`, true},
		"a low port":     {`{"containers":[{"name":"c","securityContext":{"capabilities":{"add":["NET_BIND_SERVICE"]}}}]}`, true},
		"the network":    {`{"hostNetwork":true}`, false},
		"its processes":  {`{"hostPID":true}`, false},
		"its files":      {`{"volumes":[{"hostPath":{"path":"/"}}]}`, false},
		"privileged":     {`{"initContainers":[{"securityContext":{"privileged":true}}]}`, false},
		"a capability":   {`{"containers":[{"securityContext":{"capabilities":{"add":["SYS_ADMIN"]}}}]}`, false},
		"a host port":    {`{"containers":[{"ports":[{"hostPort":80}]}]}`, false},
		"no seccomp":     {`{"securityContext":{"seccompProfile":{"type":"Unconfined"}}}`, false},
		"a sysctl":       {`{"securityContext":{"sysctls":[{"name":"kernel.x"}]}}`, false},
		"an SELinux one": {`{"securityContext":{"seLinuxOptions":{"type":"spc_t"}}}`, false},
	} {
		var s securedPod
		if err := decode([]byte(c.pod), &s); err != nil {
			t.Fatal(err)
		}
		if s.failsBaseline() == c.fine {
			t.Errorf("%s: fails = %v", name, !c.fine)
		}
	}
}

// Nothing a caller sends makes the reader of the binary form run past it.
func FuzzProtoChanges(f *testing.F) {
	f.Add([]byte("k8s\x00\x12\x06\x0a\x04\x0a\x02ab"))
	f.Add([]byte("k8s\x00\x12\xff\xff\xff\xff\xff\xff\xff\xff\xff\x01"))
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, scale := range []bool{true, false} {
			if _, name, _ := protoChanges(b, scale); len(name) > 253 {
				t.Errorf("name of %d", len(name))
			}
		}
	})
}
