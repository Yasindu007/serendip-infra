package kubernetes

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
)

// What a person's kubectl may do through Serendip (ADR 0040). This table is
// the only list: Serendip's check reads it, and so do the cluster's roles
// (accessRoles). What isn't here is refused.

// allowed is one group's resources that take the same verbs.
type allowed struct {
	group     string
	resources []string // "deployments", "deployments/scale"
	verbs     []string
	need      clusteraccess.Need
	// place says where: everywhere (reading), or not in the platform's.
	place place
}

type place int

const (
	anywhere place = iota
	// outside: in a namespace that isn't the platform's.
	outside
	// clusterWide: the resource belongs to no namespace.
	clusterWide
)

var (
	looking  = []string{"get", "list", "watch"}
	changing = []string{"create", "update", "patch"}
)

var accessList = []allowed{
	{"", []string{"pods", "services", "persistentvolumeclaims", "events", "resourcequotas", "limitranges"}, looking, clusteraccess.Read, anywhere},
	{"", []string{"nodes", "namespaces", "persistentvolumes"}, looking, clusteraccess.Read, clusterWide},
	// The platform's own hold settings that may be sensitive, and a list of
	// every namespace's would have them too.
	{"", []string{"configmaps"}, looking, clusteraccess.Read, outside},
	{"apps", []string{"deployments", "replicasets", "statefulsets", "daemonsets", "controllerrevisions"}, looking, clusteraccess.Read, anywhere},
	{"apps", []string{"deployments/scale", "statefulsets/scale"}, []string{"get"}, clusteraccess.Read, anywhere},
	{"batch", []string{"jobs", "cronjobs"}, looking, clusteraccess.Read, anywhere},
	{"autoscaling", []string{"horizontalpodautoscalers"}, looking, clusteraccess.Read, anywhere},
	{"policy", []string{"poddisruptionbudgets"}, looking, clusteraccess.Read, anywhere},
	{"networking.k8s.io", []string{"networkpolicies"}, looking, clusteraccess.Read, anywhere},
	{"events.k8s.io", []string{"events"}, looking, clusteraccess.Read, anywhere},
	{"storage.k8s.io", []string{"storageclasses"}, looking, clusteraccess.Read, clusterWide},
	{"metrics.k8s.io", []string{"pods"}, []string{"get", "list"}, clusteraccess.Read, anywhere},
	{"metrics.k8s.io", []string{"nodes"}, []string{"get", "list"}, clusteraccess.Read, clusterWide},
	// What may I do, and who am I: kubectl asks these. They change nothing.
	{"authorization.k8s.io", []string{"selfsubjectaccessreviews", "selfsubjectrulesreviews"}, []string{"create"}, clusteraccess.Read, clusterWide},
	{"authentication.k8s.io", []string{"selfsubjectreviews"}, []string{"create"}, clusteraccess.Read, clusterWide},

	{"", []string{"pods/log"}, []string{"get"}, clusteraccess.Logs, anywhere},

	{"", []string{"pods", "services", "configmaps", "persistentvolumeclaims"}, changing, clusteraccess.Change, outside},
	{"apps", []string{"deployments", "statefulsets"}, changing, clusteraccess.Change, outside},
	{"apps", []string{"deployments/scale", "statefulsets/scale"}, []string{"update", "patch"}, clusteraccess.Change, outside},
	{"batch", []string{"jobs", "cronjobs"}, changing, clusteraccess.Change, outside},
	{"autoscaling", []string{"horizontalpodautoscalers"}, changing, clusteraccess.Change, outside},
	{"networking.k8s.io", []string{"networkpolicies"}, changing, clusteraccess.Change, outside},
	{"", []string{"namespaces"}, []string{"create"}, clusteraccess.Change, clusterWide},
	// Only one its controller makes again: the cluster's rule looks.
	{"", []string{"pods"}, []string{"delete"}, clusteraccess.Change, outside},

	{"", []string{"pods/exec", "pods/attach"}, []string{"create", "get"}, clusteraccess.Shell, outside},
	{"", []string{"pods/portforward"}, []string{"create", "get"}, clusteraccess.Forward, outside},
}

// elsewhere says where Serendip does what people ask for most.
var elsewhere = map[string]string{
	"secrets":                    "Nobody reads or writes Secrets with kubectl. Use Secrets in Serendip (serendip secret …)",
	"serviceaccounts":            "An app's identity comes from Serendip",
	"serviceaccounts/token":      "Serendip gives no tokens of the cluster's. Use an API key or a workload identity of Serendip's",
	"roles":                      "Who may do what is set in Serendip (Access)",
	"rolebindings":               "Who may do what is set in Serendip (Access)",
	"clusterroles":               "Who may do what is set in Serendip (Access)",
	"clusterrolebindings":        "Who may do what is set in Serendip (Access)",
	"certificatesigningrequests": "Serendip gives no certificates of the cluster's",
	"httproutes":                 "An app's addresses are set in Serendip (the app's ports)",
	"ingresses":                  "An app's addresses are set in Serendip (the app's ports)",
	"pods/eviction":              "Emptying a machine is a drain in Serendip, with its Approval (serendip node drain)",
	"nodes":                      "Machines are changed in Serendip (serendip node …)",
	"helmcharts":                 "A chart installs with the cluster's own rights. Use a package of Serendip's",
}

// asked is a request in the API server's words.
type asked struct {
	verb, group, resource, namespace, name string
}

func (a asked) String() string {
	s := a.resource
	if a.group != "" {
		base, sub, _ := strings.Cut(a.resource, "/")
		s = base + "." + a.group
		if sub != "" {
			s += "/" + sub
		}
	}
	if a.name != "" {
		s += " " + a.name
	}
	return s
}

// plainPath is every path the list's requests have. Anything cleverer
// (escapes, doubled slashes, dots) could be read differently by the API
// server, so it isn't passed on.
var plainPath = regexp.MustCompile(`^(/[A-Za-z0-9]([A-Za-z0-9._:-]*[A-Za-z0-9])?)+$`)

// discovery is what every tool reads first, and holds no object.
var discovery = regexp.MustCompile(`^/(version|api|apis|api/v1|apis/[a-z0-9.-]+|apis/[a-z0-9.-]+/v[a-z0-9]+|openapi/v[23]|openapi/v3/[A-Za-z0-9./-]+)$`)

// parse reads a method and path as the API server does.
func parse(method, path string, watch bool) (asked, bool) {
	var a asked
	p := strings.Split(strings.TrimPrefix(path, "/"), "/")
	switch {
	case len(p) > 2 && p[0] == "api" && p[1] == "v1":
		p = p[2:]
	case len(p) > 3 && p[0] == "apis":
		a.group, p = p[1], p[3:]
	default:
		return a, false
	}
	if p[0] == "namespaces" && len(p) > 2 && !(len(p) == 3 && (p[2] == "status" || p[2] == "finalize")) {
		a.namespace, p = p[1], p[2:]
	}
	if len(p) > 3 {
		return a, false
	}
	a.resource = p[0]
	if len(p) > 1 {
		a.name = p[1]
	}
	if len(p) > 2 {
		a.resource += "/" + p[2]
	}
	switch method {
	case http.MethodGet:
		a.verb = "list"
		if a.name != "" {
			a.verb = "get"
		}
		if watch && a.name == "" {
			a.verb = "watch"
		}
	case http.MethodPost:
		a.verb = "create"
	case http.MethodPut:
		a.verb = "update"
	case http.MethodPatch:
		a.verb = "patch"
	case http.MethodDelete:
		a.verb = "delete"
		if a.name == "" {
			a.verb = "deletecollection"
		}
	default:
		return a, false
	}
	return a, true
}

func refuse(format string, args ...any) error {
	return &clusteraccess.Refused{Why: fmt.Sprintf(format, args...)}
}

// Read implements clusteraccess.Gate.
func (p *Provider) Read(r *http.Request, path string) (clusteraccess.Request, error) {
	var none clusteraccess.Request
	if !plainPath.MatchString(path) || strings.Contains(path, "..") {
		return none, refuse("this path isn't one kubectl sends")
	}
	q := r.URL.Query()
	if r.Method == http.MethodGet && discovery.MatchString(path) {
		return clusteraccess.Request{Need: clusteraccess.Read, Verb: "get", Object: path}, nil
	}
	// The API server looks at these on a GET only. A change that has them is
	// a change all the same, and gets its entry.
	watch := r.Method == http.MethodGet && len(q["watch"]) > 0 && !slices.Equal(q["watch"], []string{"false"}) && !slices.Equal(q["watch"], []string{"0"})
	a, ok := parse(r.Method, path, watch)
	if !ok {
		return none, refuse("this isn't on the list of what kubectl may do through Serendip")
	}
	rule, err := p.onList(a)
	if err != nil {
		return none, err
	}
	out := clusteraccess.Request{Need: rule.need, Verb: a.verb, Object: a.String(), Place: a.namespace,
		// A delete can say in its body that it isn't one, whatever the query says.
		DryRun: slices.Equal(q["dryRun"], []string{"All"}) && r.Method != http.MethodDelete}
	if rule.need == clusteraccess.Logs && p.platformPlace(a.namespace) {
		out.Need = clusteraccess.PlatformLogs
	}
	// A watch by name is asked for with a field selector, so any watch
	// parameter counts.
	out.Stream = watch || rule.need == clusteraccess.Shell || rule.need == clusteraccess.Forward ||
		rule.need == clusteraccess.Logs && len(q["follow"]) > 0
	if rule.need == clusteraccess.Change {
		var made string
		if out.Changes, made, err = changes(r); err != nil {
			return none, err
		}
		if a.name == "" && made != "" { // a create names it in its body
			out.Object += " " + made
		}
	}
	return out, nil
}

// onList finds a on the list.
func (p *Provider) onList(a asked) (allowed, error) {
	for _, rule := range accessList {
		if rule.group != a.group || !slices.Contains(rule.resources, a.resource) || !slices.Contains(rule.verbs, a.verb) {
			continue
		}
		switch {
		case rule.place == clusterWide && a.namespace != "", rule.place != clusterWide && a.namespace == "" && a.name != "":
			continue
		case rule.place == outside && a.namespace == "":
			return rule, refuse("name a namespace (-n): %s of every namespace would include the platform's", a.resource)
		case rule.place == outside && p.platformPlace(a.namespace):
			return rule, refuse("%s is the platform's own: kubectl may look there, and nothing more", a.namespace)
		}
		return rule, nil
	}
	why := elsewhere[a.resource]
	base, _, _ := strings.Cut(a.resource, "/")
	if why == "" {
		why = elsewhere[base]
	}
	switch {
	case a.verb == "delete" || a.verb == "deletecollection":
		why = "Deleting needs an Approval, which Serendip asks for: delete it there. kubectl deletes one pod at a time, that its controller makes again"
	case why == "":
		why = "It isn't on the list of what kubectl may do through Serendip (docs/guides/kubectl.md)"
	}
	return allowed{}, refuse("%s %s isn't possible here. %s", a.verb, a, why)
}

// platformPlace says whether ns is one of the platform's own.
func (p *Provider) platformPlace(ns string) bool { return slices.Contains(p.protectedNamespaces(), ns) }

// storageNamespace is where a development cluster's own storage starts pods
// on the machine's disk as claims come. Nothing shows that beforehand.
const storageNamespace = "local-path-storage"

// protectedNamespaces are the platform's and the cluster's own, sorted.
func (p *Provider) protectedNamespaces() []string {
	out := append(slices.Collect(maps.Keys(p.cfg.PlatformNamespaces)), systemNamespaces...)
	out = append(out, storageNamespace)
	slices.Sort(out)
	return slices.Compact(out)
}

// maxChangeBytes is the most a change may hold: the API's own limit.
const maxChangeBytes = 1 << 20

// changes reads the fields a change writes. Values aren't kept, as they may
// be secret, but for how many copies it asks for, and the object's name.
func changes(r *http.Request) (out []string, name string, err error) {
	if r.Body == nil || r.Method == http.MethodDelete {
		return nil, "", nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxChangeBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("read the change: %w", err)
	}
	if len(raw) > maxChangeBytes {
		return nil, "", refuse("the change is larger than 1 MiB")
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
	kind, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
	if strings.Contains(kind, "protobuf") {
		return protoChanges(raw, strings.HasSuffix(r.URL.Path, "/scale"))
	}
	var doc any
	if json.Unmarshal(raw, &doc) != nil {
		return []string{"(not JSON: the fields aren't listed)"}, "", nil // YAML, from an older tool
	}
	if ops, ok := doc.([]any); ok { // a JSON patch
		for _, o := range ops {
			if m, ok := o.(map[string]any); ok {
				if at, ok := m["path"].(string); ok {
					out = append(out, field(strings.ReplaceAll(strings.Trim(at, "/"), "/", "."), m["value"]))
				}
			}
		}
	} else {
		fields("", doc, 0, &out)
		if m, ok := doc.(map[string]any); ok {
			meta, _ := m["metadata"].(map[string]any)
			name, _ = meta["name"].(string)
			if len(name) > 253 {
				name = name[:253]
			}
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > maxFields {
		out = append(out[:maxFields:maxFields], fmt.Sprintf("and %d more", len(out)-maxFields))
	}
	return out, name, nil
}

const (
	maxFields = 30
	// fieldDepth is how deep fields are named: spec.template.spec.containers.
	fieldDepth = 4
)

func field(path string, v any) string {
	if n, ok := v.(float64); ok && (path == "spec.replicas" || path == "spec.minReplicas" || path == "spec.maxReplicas") {
		return fmt.Sprintf("%s=%g", path, n)
	}
	if len(path) > 120 {
		path = path[:120] + "…"
	}
	return path
}

// fields names what doc holds. A map of free keys (a ConfigMap's, labels)
// is named by its keys, never by what they hold.
func fields(at string, doc any, depth int, out *[]string) {
	m, ok := doc.(map[string]any)
	if !ok || len(m) == 0 || depth == fieldDepth {
		*out = append(*out, field(at, doc))
		return
	}
	for k, v := range m {
		if depth == 0 && (k == "apiVersion" || k == "kind" || k == "status") {
			continue
		}
		next := k
		if at != "" {
			next = at + "." + k
		}
		if next == "metadata.managedFields" || next == "metadata.resourceVersion" || next == "metadata.uid" || next == "metadata.creationTimestamp" || next == "metadata.generation" {
			continue
		}
		if next == "metadata.annotations" || next == "metadata.labels" {
			keys, _ := v.(map[string]any)
			for key := range keys {
				*out = append(*out, field(next+"."+key, nil))
			}
			continue
		}
		fields(next, v, depth+1, out)
	}
}
