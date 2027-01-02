package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/api"
	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
	"github.com/serendip-infra/serendip-infra/core/event"
	"github.com/serendip-infra/serendip-infra/core/identity"
	"github.com/serendip-infra/serendip-infra/core/policy"
	"github.com/serendip-infra/serendip-infra/core/resource"
	computekube "github.com/serendip-infra/serendip-infra/providers/compute/kubernetes"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// fakeCluster is the API server: it notes what reaches it, streams a watch,
// and echoes on an upgraded connection.
type fakeCluster struct {
	mu   sync.Mutex
	got  []*http.Request
	body []string
	code int // the answer to a change; 0 is 200
}

func (c *fakeCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.got, c.body = append(c.got, r), append(c.body, string(b))
	code := c.code
	c.mu.Unlock()
	switch {
	case strings.HasSuffix(r.URL.Path, "/exec"):
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n")
		_ = rw.Flush()
		_, _ = io.Copy(conn, rw)
	case r.Method == http.MethodGet && r.URL.Query().Get("watch") != "": // as the API server
		_, _ = io.WriteString(w, "first\n")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	case code != 0 && r.Method != http.MethodGet:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = io.WriteString(w, `{"kind":"Status","message":"value sEcReT is invalid"}`)
	default:
		_, _ = io.WriteString(w, `{"kind":"List"}`)
	}
}

func (c *fakeCluster) requests() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.got) }

func (c *fakeCluster) last() *http.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got[len(c.got)-1]
}

// testGate is the real provider, with what it asks the cluster about itself
// answered by the test.
type testGate struct {
	*computekube.Provider
	mu      sync.Mutex
	guarded error
	env     string
}

func (g *testGate) Guarded(context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.guarded
}
func (g *testGate) Environment(context.Context, string) (string, error) { return g.env, nil }

type clusterWorld struct {
	*terminalWorld
	cluster *fakeCluster
	gate    *testGate
	access  *identity.Access
}

func newClusterWorld(t *testing.T) *clusterWorld {
	t.Helper()
	return newClusterWorldOn(t, nil)
}

// newClusterWorldOn has real's provider, or one for a fakeCluster.
func newClusterWorldOn(t *testing.T, real *computekube.Provider) *clusterWorld {
	t.Helper()
	c := &fakeCluster{}
	ts := httptest.NewTLSServer(c)
	t.Cleanup(ts.Close)
	client, err := kube.NewClient(kube.Config{Host: ts.URL, BearerToken: "serendips-own",
		CAData: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw})})
	if err != nil {
		t.Fatal(err)
	}
	w := &clusterWorld{cluster: c, access: identity.NewAccess(false), gate: &testGate{Provider: computekube.NewProvider(client, computekube.Config{
		PlatformNamespaces: map[string][]string{"platform": {"x"}}})}}
	if real != nil {
		w.gate.Provider = real
	}
	was := api.ClusterRecheck
	api.ClusterRecheck = 100 * time.Millisecond
	t.Cleanup(func() { api.ClusterRecheck = was })
	w.terminalWorld = newTerminalWorld(t, false, api.WithClusterAccess(w.gate), api.WithPersonAccess(w.access))
	w.grant("tok-admin", policy.OwnerRoleID, "/")
	w.grant("tok-member", policy.ReaderRoleID, "/")
	w.grant("tok-mixed", policy.ContributorRoleID, "/")
	w.noProof = true
	time.Sleep(20 * time.Millisecond)
	return w
}

// entries are the activity rows of what was done in the cluster.
func (w *clusterWorld) entries() []string {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT actor, interface, verb, result, resource_id, coalesce(after, ''), coalesce(policy_decision, '') FROM audit_log WHERE kind = 'ClusterObject' ORDER BY rowid`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var f [7]string
		if err := rows.Scan(&f[0], &f[1], &f[2], &f[3], &f[4], &f[5], &f[6]); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, strings.Join(f[:], " | "))
	}
	return out
}

const shopPods, scaleWeb = "/v1/cluster/api/v1/namespaces/shop/pods", "/v1/cluster/apis/apps/v1/namespaces/shop/deployments/web/scale"

func (w *clusterWorld) message(token, method, path string, body any) (int, string) {
	w.t.Helper()
	code, raw := w.call(token, method, path, body)
	var s struct{ Kind, Message string }
	if code >= 400 && (json.Unmarshal([]byte(raw), &s) != nil || s.Kind != "Status") {
		w.t.Errorf("%s %s: %d %s isn't in kubectl's form", method, path, code, raw)
	}
	return code, s.Message
}

// Criteria 12, 14, 15 and 31: who may do what, and that nothing else
// reaches the cluster.
func TestClusterAccess_WhoMayDoWhat(t *testing.T) {
	w := newClusterWorld(t)
	scale := map[string]any{"spec": map[string]any{"replicas": 2}}
	for _, c := range []struct {
		name, token, method, path string
		code                      int
		says                      string
	}{
		{"a Reader lists pods", "tok-member", "GET", shopPods, 200, ""},
		{"a Reader reads discovery", "tok-member", "GET", "/v1/cluster/api", 200, ""},
		{"a Reader and a Secret", "tok-member", "GET", "/v1/cluster/api/v1/namespaces/shop/secrets/x", 403, "Nobody reads or writes Secrets with kubectl"},
		{"a Reader's change", "tok-member", "PATCH", scaleWeb, 403, "missing serendip/clusteraccess/write"},
		{"a Reader and logs", "tok-member", "GET", shopPods + "/a/log", 403, "missing serendip/components/logs/read"},
		{"a Contributor's logs", "tok-mixed", "GET", shopPods + "/a/log", 200, ""},
		{"a Contributor and the platform's logs", "tok-mixed", "GET", "/v1/cluster/api/v1/namespaces/platform/pods/a/log", 403, "platformLogs"},
		{"a Contributor's change", "tok-mixed", "PATCH", scaleWeb, 403, "missing serendip/clusteraccess/write"},
		{"an Owner's change", "tok-admin", "PATCH", scaleWeb, 200, ""},
		{"an Owner and the platform's logs", "tok-admin", "GET", "/v1/cluster/api/v1/namespaces/platform/pods/a/log", 200, ""},
		{"an Owner and a Secret", "tok-admin", "GET", "/v1/cluster/api/v1/secrets?watch=1", 403, "Nobody reads or writes Secrets"},
		{"an Owner in a platform namespace", "tok-admin", "POST", "/v1/cluster/api/v1/namespaces/platform/configmaps", 403, "the platform's own"},
		{"an Owner and a token", "tok-admin", "POST", "/v1/cluster/api/v1/namespaces/shop/serviceaccounts/a/token", 403, "gives no tokens"},
		{"an Owner and a chart", "tok-admin", "POST", "/v1/cluster/apis/helm.cattle.io/v1/namespaces/shop/helmcharts", 403, "the cluster's own rights"},
		{"an Owner deletes a Deployment", "tok-admin", "DELETE", "/v1/cluster/apis/apps/v1/namespaces/shop/deployments/web", 403, "needs an Approval"},
		{"an Owner and the kubelet", "tok-admin", "GET", "/v1/cluster/api/v1/nodes/n/proxy/pods", 403, "isn't on the list"},
		{"an Owner of a Project only", "tok-owner", "GET", shopPods, 403, "missing serendip/clusteraccess/read"},
		{"somebody without a role", "tok-nobody", "GET", shopPods, 403, "missing serendip/clusteraccess/read"},
		{"an API key that is Owner", "key-ci", "GET", shopPods, 403, "only a person"},
		{"nobody", "tok-unknown", "GET", shopPods, 401, ""},
		{"an escaped path", "tok-admin", "GET", "/v1/cluster/api/v1/namespaces/shop/pods%2Fa", 403, "isn't one kubectl sends"},
	} {
		before := w.cluster.requests()
		code, says := w.message(c.token, c.method, c.path, scale)
		if code != c.code || !strings.Contains(says, c.says) {
			t.Errorf("%s: %d %q, want %d %q", c.name, code, says, c.code, c.says)
		}
		if reached := w.cluster.requests() > before; reached != (c.code == 200) {
			t.Errorf("%s: reached the cluster: %v", c.name, reached)
		}
	}
	ai := w.entries()
	if n := strings.Join(ai, "\n"); !strings.Contains(n, "person:mixed | kubectl | ") || !strings.Contains(n, "refused") {
		t.Errorf("a refused change has no entry: %s", n)
	}
}

// An assistant is refused, whoever it acts for.
func TestClusterAccess_AnAssistantIsRefused(t *testing.T) {
	w := newPeopleWorld(t)
	got := w.do("tok-ai", http.MethodGet, shopPods, nil)
	if got.Code != http.StatusForbidden || !strings.Contains(got.Body.String(), "person") {
		t.Errorf("an assistant: %d %s", got.Code, got.Body)
	}
}

// What the cluster is told: the person, one group for that kind of request,
// and nothing that the person's tool says about who it is.
func TestClusterAccess_SpeaksForThePerson(t *testing.T) {
	w := newClusterWorld(t)
	send := func(method, path string, header map[string]string) int {
		r, _ := http.NewRequest(method, w.url+path, strings.NewReader(`{"spec":{"replicas":3}}`))
		r.Header.Set("Authorization", "Bearer tok-admin")
		r.Header.Set("Content-Type", "application/merge-patch+json")
		for k, v := range header {
			r.Header.Set(k, v)
		}
		res, err := w.client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := send("PATCH", scaleWeb+"?fieldManager=kubectl", map[string]string{"X-Remote-User": "system:admin", "X-Remote-Group": "system:masters", "Cookie": "a=b"}); code != 200 {
		t.Fatalf("a change: %d", code)
	}
	r := w.cluster.last()
	if got := r.Header.Get("Impersonate-User"); got != "serendip:person:sub-admin" {
		t.Errorf("for %q", got)
	}
	if got := r.Header.Values("Impersonate-Group"); len(got) != 1 || got[0] != "serendip:kubectl:change" {
		t.Errorf("with the groups %q", got)
	}
	if r.Header.Get("Authorization") != "Bearer serendips-own" || r.Header.Get("X-Remote-User") != "" || r.Header.Get("X-Remote-Group") != "" || r.Header.Get("Cookie") != "" {
		t.Errorf("headers passed on: %v", r.Header)
	}
	if r.URL.Path != "/apis/apps/v1/namespaces/shop/deployments/web/scale" || r.URL.RawQuery != "fieldManager=kubectl" {
		t.Errorf("asked for %s", r.URL)
	}
	if w.cluster.body[len(w.cluster.body)-1] != `{"spec":{"replicas":3}}` {
		t.Errorf("the body was changed: %s", w.cluster.body)
	}
	before := w.cluster.requests()
	for _, h := range []string{"Impersonate-User", "Impersonate-Group", "Impersonate-Extra-Scopes", "Impersonate-Uid"} {
		if code := send("PATCH", scaleWeb, map[string]string{h: "system:masters"}); code != 403 {
			t.Errorf("%s: %d", h, code)
		}
	}
	if w.cluster.requests() != before {
		t.Error("a request as somebody else reached the cluster")
	}
}

// Criterion 16: the entry comes first, says who and what without values,
// and without one there's no change.
func TestClusterAccess_TheEntryComesFirst(t *testing.T) {
	w := newClusterWorld(t)
	w.call("tok-admin", "PATCH", scaleWeb, map[string]any{"spec": map[string]any{"replicas": 3}})
	w.call("tok-admin", "POST", "/v1/cluster/api/v1/namespaces/shop/configmaps",
		map[string]any{"metadata": map[string]any{"name": "c"}, "data": map[string]string{"password": "hunter2"}})
	all := w.entries()
	if len(all) != 2 || !strings.Contains(all[0], "person:admin | kubectl | action | done | shop/deployments.apps/scale web") || !strings.Contains(all[0], "spec.replicas=3") ||
		!strings.Contains(all[1], "shop/configmaps c |") || !strings.Contains(all[1], "data.password") || strings.Contains(all[1], "hunter2") {
		t.Errorf("entries: %s", strings.Join(all, "\n"))
	}
	// A dry run changes nothing.
	w.call("tok-admin", "PATCH", scaleWeb+"?dryRun=All", map[string]any{"spec": map[string]any{"replicas": 3}})
	if got := len(w.entries()); got != 2 {
		t.Errorf("a dry run wrote %d entries", got-2)
	}
	// Refused by the cluster: that's an entry too, without its words.
	w.cluster.code = 422
	w.call("tok-admin", "PATCH", scaleWeb, map[string]any{"spec": map[string]any{"replicas": 4}})
	for range 50 { // written once the answer is out
		if all = w.entries(); len(all) == 4 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(all) != 4 || !strings.Contains(all[3], "refused") || !strings.Contains(all[3], "(422)") || strings.Contains(all[3], "sEcReT") {
		t.Errorf("after the cluster's refusal: %s", strings.Join(all, "\n"))
	}
	w.cluster.code = 0
	if _, err := w.db.Exec(`CREATE TRIGGER no_entries BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT, 'full'); END`); err != nil {
		t.Fatal(err)
	}
	before := w.cluster.requests()
	if code, says := w.message("tok-admin", "PATCH", scaleWeb, map[string]any{"spec": map[string]any{"replicas": 5}}); code != 503 || !strings.Contains(says, "wasn't passed on") {
		t.Errorf("without an entry: %d %s", code, says)
	}
	if code, _ := w.message("tok-admin", "GET", shopPods, nil); code != 200 {
		t.Errorf("reading without entries: %d", code)
	}
	if w.cluster.requests() != before+1 {
		t.Error("a change without an entry reached the cluster")
	}
}

// A change that calls itself a watch or a dry run is a change: it has its
// entry, and without one it isn't made. A refused try at a shell has one too.
func TestClusterAccess_NoChangeWithoutItsEntry(t *testing.T) {
	w := newClusterWorld(t)
	for i, c := range []struct{ method, path, says string }{
		{"PATCH", scaleWeb + "?watch=true", "| action | done |"},
		{"DELETE", shopPods + "/a?dryRun=All", "| action | done |"},
		{"GET", "/v1/cluster/api/v1/namespaces/platform/pods/a/exec?command=sh", "refused"},
	} {
		before := w.cluster.requests()
		w.call("tok-admin", c.method, c.path, map[string]any{})
		if all := w.entries(); len(all) != i+1 || !strings.Contains(all[i], c.says) {
			t.Fatalf("%s %s: %q", c.method, c.path, all)
		}
		if reached := w.cluster.requests() > before; reached != (c.says != "refused") {
			t.Errorf("%s %s reached the cluster: %v", c.method, c.path, reached)
		}
	}
	// Whoever reads the platform sees them: a key too, which can't use kubectl.
	for _, token := range []string{"tok-member", "key-ci"} {
		if code, body := w.call(token, "GET", "/v1/activity?kind=ClusterObject", nil); code != 200 || strings.Count(body, `"kind":"ClusterObject"`) != 3 {
			t.Errorf("%s reads %d %s", token, code, body)
		}
	}
	if _, err := w.db.Exec(`CREATE TRIGGER no_entries BEFORE INSERT ON audit_log BEGIN SELECT RAISE(ABORT, 'full'); END`); err != nil {
		t.Fatal(err)
	}
	before := w.cluster.requests()
	for _, c := range [][2]string{{"PATCH", scaleWeb + "?watch=true"}, {"DELETE", shopPods + "/a?dryRun=All"}} {
		if code, _ := w.message("tok-admin", c[0], c[1], map[string]any{}); code != 503 {
			t.Errorf("%s %s without an entry: %d", c[0], c[1], code)
		}
	}
	if w.cluster.requests() != before {
		t.Error("a change without an entry reached the cluster")
	}
}

func TestClusterAccess_AWatchHasAnEnd(t *testing.T) {
	was := api.ClusterSessionLimit
	api.ClusterSessionLimit = 300 * time.Millisecond
	t.Cleanup(func() { api.ClusterSessionLimit = was })
	w := newClusterWorld(t)
	r, _ := w.watch("tok-member")
	if took := ends(t, r); took > 2*time.Second {
		t.Errorf("it went on for %s", took)
	}
}

func TestClusterAccess_OnlyReadsWithoutTheClustersRules(t *testing.T) {
	w := newClusterWorld(t)
	w.gate.guarded = &clusteraccess.Refused{Why: "the protection is on report"}
	if code, says := w.message("tok-admin", "PATCH", scaleWeb, map[string]any{}); code != 403 || !strings.Contains(says, "on report") {
		t.Errorf("a change: %d %s", code, says)
	}
	w.gate.guarded = errors.New("no answer")
	if code, _ := w.message("tok-admin", "PATCH", scaleWeb, map[string]any{}); code != 503 {
		t.Errorf("a change when it can't be told: %d", code)
	}
	if code, _ := w.message("tok-admin", "GET", shopPods, nil); code != 200 {
		t.Errorf("reading: %d", code)
	}
}

func (w *clusterWorld) watch(token string) (*bufio.Reader, *http.Response) {
	w.t.Helper()
	res := w.raw(token, "GET", shopPods+"?watch=1", nil)
	w.t.Cleanup(func() { res.Body.Close() })
	return bufio.NewReader(res.Body), res
}

// ends says how long the stream still lasted.
func ends(t *testing.T, r io.Reader) time.Duration {
	t.Helper()
	began, done := time.Now(), make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, r); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("it went on for 5 s")
	}
	return time.Since(began)
}

// Criterion 13: an open watch ends when its person is blocked, and when
// their role is taken away. It outlives the server's own limits.
func TestClusterAccess_AWatchEndsWithItsPerson(t *testing.T) {
	w := newClusterWorld(t)
	first := func(r *bufio.Reader) {
		t.Helper()
		if line, err := r.ReadString('\n'); err != nil || line != "first\n" {
			t.Fatalf("the watch began with %q, %v", line, err)
		}
	}
	blocked, _ := w.watch("tok-member")
	first(blocked)
	time.Sleep(700 * time.Millisecond) // over ReadTimeout and WriteTimeout
	goes := make(chan time.Duration, 1)
	go func() { goes <- ends(t, blocked) }()
	select {
	case <-goes:
		t.Fatal("the watch ended by itself")
	case <-time.After(300 * time.Millisecond):
	}
	w.access.Set("sub-member", identity.AccessState{Blocked: true, Version: 1})
	if took := <-goes; took > time.Second {
		t.Errorf("a blocked person's watch went on for %s", took)
	}
	if code, _ := w.message("tok-member", "GET", shopPods, nil); code != 401 && code != 403 {
		t.Errorf("a blocked person's next request: %d", code)
	}

	roleless, _ := w.watch("tok-admin")
	first(roleless)
	if _, err := w.db.Exec(`DELETE FROM resources WHERE kind = ? AND spec LIKE '%sub-admin%'`, string(resource.KindRoleAssignment)); err != nil {
		t.Fatal(err)
	}
	w.bus.Publish(event.Event{Type: event.EventDeleted, Kind: resource.KindRoleAssignment})
	if took := ends(t, roleless); took > 2*time.Second {
		t.Errorf("a watch went on for %s without its role", took)
	}
}

func TestClusterAccess_StreamLimits(t *testing.T) {
	w := newClusterWorld(t)
	for i := range 10 {
		if _, res := w.watch("tok-member"); res.StatusCode != 200 {
			t.Fatalf("watch %d: %d", i+1, res.StatusCode)
		}
	}
	if code, says := w.message("tok-member", "GET", shopPods+"?watch=1", nil); code != 429 || !strings.Contains(says, "10") {
		t.Errorf("the 11th watch: %d %s", code, says)
	}
	if _, res := w.watch("tok-admin"); res.StatusCode != 200 {
		t.Errorf("somebody else's: %d", res.StatusCode)
	}
}

// shell opens a shell as kubectl does.
func (w *clusterWorld) shell(token string) (*http.Response, error) {
	r, err := http.NewRequest("GET", w.url+shopPods+"/a/exec?command=sh&stdin=1", nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	return w.client.Do(r)
}

func TestClusterAccess_AShellTakesThePasswordAndTheEnvironment(t *testing.T) {
	w := newClusterWorld(t)
	refused := func(what, token, why string) {
		t.Helper()
		res, err := w.shell(token)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != 403 || !strings.Contains(string(b), why) {
			t.Errorf("%s: %d %s", what, res.StatusCode, b)
		}
	}
	refused("without the password", "tok-admin", "password")
	refused("as a Contributor", "tok-mixed", "missing serendip/clusteraccess/shell/action")
	confirm := func(token, proof string) int {
		r, _ := http.NewRequest("POST", w.url+"/v1/clusteraccess/confirm", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set(api.SignInProofHeader, proof)
		res, err := w.client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := confirm("tok-admin", "proof:sub-member"); code != 403 {
		t.Errorf("somebody else's password: %d", code)
	}
	refused("with somebody else's password", "tok-admin", "password")
	if code := confirm("tok-admin", "proof:sub-admin"); code != 204 {
		t.Fatalf("the password: %d", code)
	}
	w.gate.env = w.id["prod"] // allows none
	refused("where terminals aren't allowed", "tok-admin", "doesn't allow terminals")
	w.gate.env = "gone"
	refused("in an Environment that nobody knows", "tok-admin", "doesn't allow terminals")
	w.gate.env = w.id["dev"]

	res, err := w.shell("tok-admin")
	if err != nil || res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("a shell: %v %v", res, err)
	}
	conn := res.Body.(io.ReadWriteCloser)
	if _, err := conn.Write([]byte("ls\n")); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || line != "ls\n" {
		t.Errorf("the shell answered %q, %v", line, err)
	}
	w.access.Set("sub-admin", identity.AccessState{Blocked: true, Version: 1})
	if took := ends(t, conn); took > time.Second {
		t.Errorf("a blocked person's shell went on for %s", took)
	}
	var sessions []string
	for range 50 { // the end is written once the handler is done
		sessions = nil
		for _, e := range w.entries() {
			if strings.Contains(e, "| session | done |") {
				sessions = append(sessions, e)
			}
		}
		if len(sessions) == 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(sessions) != 2 || strings.Contains(sessions[0], "endedBecause") || !strings.Contains(sessions[1], `"endedBecause":"notAllowed"`) || !strings.Contains(sessions[1], `"seconds"`) {
		t.Errorf("the shell's entries: %s", strings.Join(sessions, "\n"))
	}
	if strings.Contains(fmt.Sprint(sessions), "ls\\n") {
		t.Error("what was typed is in the log")
	}
}
