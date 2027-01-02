package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/topology"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// Placement by node pools (spec 041, ADR 0038). The API server itself adds
// a pod's pool as it's made (MutatingAdmissionPolicy, stable since
// Kubernetes 1.36), so nothing has to run for it and no chart is changed.
//
// A machine has a label for each pool it takes work from (serves-), and one
// for each pool whose work with a volume may run on it (keeps-). A pod must
// match its pool's, and prefers its own pool's machines.

const (
	// annotationTaint says the control plane's taint is Serendip's, so it
	// takes away only its own.
	annotationTaint = kube.PoolLabelPrefix + "taint"
	noSchedule      = "NoSchedule"

	poolPlatform = "platform"
	poolApps     = "apps"
)

// The priority classes (plan decision 14). Apps are below everything that
// has no class, so a platform service that missed its own still comes
// first, and they never push anything out.
const (
	priorityPlatform      = "serendip-platform"
	priorityApps          = "serendip-apps"
	priorityPlatformValue = 1000000
	priorityAppsValue     = -100
)

const (
	admissionPath        = "/apis/admissionregistration.k8s.io/v1/"
	priorityClassesPath  = "/apis/scheduling.k8s.io/v1/priorityclasses"
	mutatingPath         = admissionPath + "mutatingadmissionpolicies"
	mutatingBindingPath  = admissionPath + "mutatingadmissionpolicybindings"
	validatingPath       = admissionPath + "validatingadmissionpolicies"
	validatingBindPath   = admissionPath + "validatingadmissionpolicybindings"
	placePlatformPolicy  = "serendip-place-platform"
	placeAppsPolicy      = "serendip-place-apps"
	appsInPoolPolicy     = "serendip-apps-in-their-pool"
	appsInPoolMessage    = "This app wasn't given its node pool, so it could start on a machine it mustn't be on. Serendip puts the placement rule back within a minute, and the app starts then."
	placementPolicyGroup = "admissionregistration.k8s.io/v1"
)

// systemNamespaces hold the cluster's own work, which no pool is for.
var systemNamespaces = []string{"kube-system", "kube-public", "kube-node-lease"}

var _ reconcile.Placer = (*Provider)(nil)

// rule is one object of the rules, and where it lives.
type rule struct {
	collection string
	object     kube.Object
}

func (r rule) path() string { return r.collection + "/" + r.object.Metadata.Name }

// platformPlaced are the namespaces of the platform's own services. Builds
// are apps' work.
func (p *Provider) platformPlaced() []string {
	var out []string
	for ns := range p.cfg.PlatformNamespaces {
		if !slices.Contains(systemNamespaces, ns) && !slices.Contains(p.cfg.AppsNamespaces, ns) {
			out = append(out, ns)
		}
	}
	slices.Sort(out)
	return out
}

func celList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// CEL over the pod being made.
const (
	celNotDaemon = `!object.metadata.?ownerReferences.orValue([]).exists(o, o.kind == 'DaemonSet')`
	celNotSent   = `object.spec.?nodeName.orValue('') == ''`
	// celHasPool: its own template says where it runs, by pool or by
	// machine.
	celHasPool = `(object.spec.?nodeSelector.orValue({}).exists(k, k == 'kubernetes.io/hostname' || k.startsWith('` + kube.PoolLabelPrefix + `')) || ` +
		`object.spec.?affinity.?nodeAffinity.?requiredDuringSchedulingIgnoredDuringExecution.?nodeSelectorTerms.orValue([]).exists(t, ` +
		`size(t.?matchFields.orValue([])) > 0 || t.?matchExpressions.orValue([]).exists(e, e.key == 'kubernetes.io/hostname' || e.key.startsWith('` + kube.PoolLabelPrefix + `'))))`
	celHasVolume   = `object.spec.?volumes.orValue([]).exists(v, has(v.persistentVolumeClaim) || has(v.ephemeral))`
	celHasPriority = `object.spec.?priorityClassName.orValue('') != ''`
)

// placePatch gives a pod its pool, unless its template does, and its
// priority, unless it has one. The priority's own number and preemption go
// with its name: Kubernetes has filled those in by then, and refuses a pod
// where they don't match.
func placePatch(pool string) string {
	const pref = "Object.spec.affinity.nodeAffinity.preferredDuringSchedulingIgnoredDuringExecution"
	return `(variables.hasPool ? [] : ` +
		`(has(object.spec.nodeSelector) ? [] : [JSONPatch{op: "add", path: "/spec/nodeSelector", value: {}}]) + ` +
		`[JSONPatch{op: "add", path: "/spec/nodeSelector/" + jsonpatch.escapeKey((variables.hasVolume ? "` + kube.LabelKeeps + `" : "` + kube.LabelServes + `") + "` + pool + `"), value: "yes"}] + ` +
		`(has(object.spec.affinity) ? [] : [JSONPatch{op: "add", path: "/spec/affinity", value: Object.spec.affinity{}}]) + ` +
		`(has(object.spec.affinity) && has(object.spec.affinity.nodeAffinity) ? [] : [JSONPatch{op: "add", path: "/spec/affinity/nodeAffinity", value: Object.spec.affinity.nodeAffinity{}}]) + ` +
		`(object.spec.?affinity.?nodeAffinity.?preferredDuringSchedulingIgnoredDuringExecution.hasValue() ? [] : ` +
		`[JSONPatch{op: "add", path: "/spec/affinity/nodeAffinity/preferredDuringSchedulingIgnoredDuringExecution", value: []}]) + ` +
		`[JSONPatch{op: "add", path: "/spec/affinity/nodeAffinity/preferredDuringSchedulingIgnoredDuringExecution/-", value: ` + pref + `{weight: 100, ` +
		`preference: ` + pref + `.preference{matchExpressions: [` + pref + `.preference.matchExpressions{key: "` + kube.LabelPool + `", operator: "In", values: ["` + pool + `"]}]}}}]) + ` +
		`(variables.hasPriority ? [] : [` +
		`JSONPatch{op: "add", path: "/spec/priorityClassName", value: params.metadata.name}, ` +
		`JSONPatch{op: "add", path: "/spec/priority", value: params.value}, ` +
		`JSONPatch{op: "add", path: "/spec/preemptionPolicy", value: params.preemptionPolicy}])`
}

// podsMade matches pods as they're made. Every field the API server would
// fill in is written out, so what it answers can be compared.
func podsMade() map[string]any {
	return map[string]any{
		"matchPolicy": "Equivalent", "namespaceSelector": map[string]any{}, "objectSelector": map[string]any{},
		"resourceRules": []any{map[string]any{"apiGroups": []string{""}, "apiVersions": []string{"v1"}, "operations": []string{"CREATE"},
			"resources": []string{"pods"}, "scope": "*"}},
	}
}

func named(name, expression string) map[string]any {
	return map[string]any{"name": name, "expression": expression}
}

func rawJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(fmt.Sprintf("compute: encode a rule: %v", err)) // only maps and strings
	}
	return b
}

// placeRules are the two policies that place work, each before the binding
// that puts it in force. A binding's parameter is the priority class: with
// the class gone the policy is passed over, and pods still start.
func (p *Provider) placeRules() []rule {
	platform := celList(p.platformPlaced())
	var out []rule
	for _, r := range []struct{ name, pool, class, where string }{
		{placePlatformPolicy, poolPlatform, priorityPlatform, `request.namespace in ` + platform},
		{placeAppsPolicy, poolApps, priorityApps, `!(request.namespace in ` + platform + `) && !(request.namespace in ` + celList(systemNamespaces) + `)`},
	} {
		out = append(out, rule{mutatingPath, kube.Object{
			APIVersion: placementPolicyGroup, Kind: "MutatingAdmissionPolicy", Metadata: kube.ObjectMeta{Name: r.name},
			Spec: rawJSON(map[string]any{
				// A rule that fails costs a preference, never a start.
				"failurePolicy": "Ignore", "reinvocationPolicy": "Never",
				"paramKind":        map[string]any{"apiVersion": "scheduling.k8s.io/v1", "kind": "PriorityClass"},
				"matchConstraints": podsMade(),
				"matchConditions": []any{named("whose", r.where), named("not-a-daemonset", celNotDaemon),
					named("not-sent-to-a-machine", celNotSent)},
				"variables": []any{named("hasPool", celHasPool), named("hasVolume", celHasVolume), named("hasPriority", celHasPriority)},
				"mutations": []any{map[string]any{"patchType": "JSONPatch", "jsonPatch": map[string]any{"expression": placePatch(r.pool)}}},
			}),
		}}, rule{mutatingBindingPath, kube.Object{
			APIVersion: placementPolicyGroup, Kind: "MutatingAdmissionPolicyBinding", Metadata: kube.ObjectMeta{Name: r.name},
			Spec: rawJSON(map[string]any{"policyName": r.name,
				"paramRef": map[string]any{"name": r.class, "parameterNotFoundAction": "Allow"}}),
		}})
	}
	return out
}

// strictRules refuse an app's pod that wasn't given a pool. They cover apps
// and builds only: a mistake here can't stop the platform's services.
func (p *Provider) strictRules() []rule {
	labels := make([]string, 0, len(p.cfg.ManagedLabels))
	labels = append(labels, p.cfg.ManagedLabels...)
	slices.Sort(labels)
	where := `request.namespace in ` + celList(p.cfg.AppsNamespaces) +
		` || namespaceObject.metadata.?labels.orValue({}).exists(l, l in ` + celList(labels) + `)`
	// The platform's namespaces are left out before any expression runs, so
	// one that fails can't reach them.
	constraints := podsMade()
	constraints["namespaceSelector"] = map[string]any{"matchExpressions": []any{map[string]any{
		"key": "kubernetes.io/metadata.name", "operator": "NotIn", "values": append(p.platformPlaced(), systemNamespaces...)}}}
	return []rule{
		{validatingPath, kube.Object{
			APIVersion: placementPolicyGroup, Kind: "ValidatingAdmissionPolicy", Metadata: kube.ObjectMeta{Name: appsInPoolPolicy},
			Spec: rawJSON(map[string]any{
				"failurePolicy":    "Fail",
				"matchConstraints": constraints,
				"matchConditions": []any{named("not-a-daemonset", celNotDaemon),
					named("not-sent-to-a-machine", celNotSent)},
				"variables": []any{named("covered", where)},
				"validations": []any{map[string]any{"expression": "!variables.covered || " + celHasPool,
					"reason": "Forbidden", "message": appsInPoolMessage}},
			}),
		}},
		{validatingBindPath, kube.Object{
			APIVersion: placementPolicyGroup, Kind: "ValidatingAdmissionPolicyBinding", Metadata: kube.ObjectMeta{Name: appsInPoolPolicy},
			Spec: rawJSON(map[string]any{"policyName": appsInPoolPolicy, "validationActions": []string{"Deny"}}),
		}},
	}
}

// priorityClass is a whole object: its fields are at the top.
type priorityClass struct {
	APIVersion       string          `json:"apiVersion"`
	Kind             string          `json:"kind"`
	Metadata         kube.ObjectMeta `json:"metadata"`
	Value            int32           `json:"value"`
	PreemptionPolicy string          `json:"preemptionPolicy"`
	GlobalDefault    bool            `json:"globalDefault"`
	Description      string          `json:"description"`
}

func priorityClasses() []priorityClass {
	class := func(name string, value int32, preempts, about string) priorityClass {
		return priorityClass{APIVersion: "scheduling.k8s.io/v1", Kind: "PriorityClass", Metadata: kube.ObjectMeta{Name: name},
			Value: value, PreemptionPolicy: preempts, Description: about}
	}
	return []priorityClass{
		class(priorityPlatform, priorityPlatformValue, "PreemptLowerPriority", "Serendip's platform services. They take the place of apps when a machine is full."),
		class(priorityApps, priorityAppsValue, "Never", "Apps and builds. They never push anything out."),
	}
}

// Rules says what the cluster holds of the rules.
func (p *Provider) Rules(ctx context.Context, strict bool) (reconcile.PlacementRules, error) {
	state := reconcile.RulesInPlace
	worse := func(s reconcile.PlacementRules) {
		if state != reconcile.RulesMissing {
			state = s
		}
	}
	for _, c := range priorityClasses() {
		got, err := p.getClass(ctx, c.Metadata.Name)
		switch {
		case errors.Is(err, kube.ErrNotFound):
			worse(reconcile.RulesMissing)
		case err != nil:
			return "", err
		case got.Value != c.Value || got.PreemptionPolicy != c.PreemptionPolicy || got.GlobalDefault:
			worse(reconcile.RulesChanged)
		}
	}
	want := p.placeRules()
	if strict {
		want = append(want, p.strictRules()...)
	}
	for _, r := range want {
		got, err := p.client.Get(ctx, r.path())
		if errors.Is(err, kube.ErrNotFound) || err == nil && got.Metadata.DeletionTimestamp != "" {
			worse(reconcile.RulesMissing)
			continue
		}
		if err != nil {
			return "", ruleError("read", r, err)
		}
		patch, err := kube.SpecPatch(got.Spec, r.object.Spec)
		if err != nil {
			return "", ruleError("read", r, err)
		}
		if patch != nil {
			worse(reconcile.RulesChanged)
		}
	}
	if !strict {
		for _, r := range p.strictRules() {
			if _, err := p.client.Get(ctx, r.path()); err == nil {
				worse(reconcile.RulesChanged)
			} else if !errors.Is(err, kube.ErrNotFound) {
				return "", ruleError("read", r, err)
			}
		}
	}
	if state == reconcile.RulesMissing {
		// An API the cluster doesn't serve answers "not found" as well.
		if served, err := p.placementServed(ctx); err != nil {
			return "", err
		} else if !served {
			return reconcile.RulesNotAvailable, nil
		}
	}
	return state, nil
}

func (p *Provider) placementServed(ctx context.Context) (bool, error) {
	_, err := p.client.List(ctx, mutatingPath)
	var se *kube.StatusError
	if errors.Is(err, kube.ErrNotFound) || errors.As(err, &se) && se.Code == http.StatusNotFound {
		return false, nil
	}
	if err != nil {
		return false, notAllowed(fmt.Errorf("list placement rules: %w", err))
	}
	return true, nil
}

func (p *Provider) getClass(ctx context.Context, name string) (priorityClass, error) {
	var c priorityClass
	raw, err := p.client.GetRaw(ctx, priorityClassesPath+"/"+name)
	var se *kube.StatusError
	if errors.Is(err, kube.ErrNotFound) || errors.As(err, &se) && se.Code == http.StatusNotFound {
		return c, kube.ErrNotFound
	}
	if err != nil {
		return c, notAllowed(fmt.Errorf("read priority class %s: %w", name, err))
	}
	return c, json.Unmarshal(raw, &c)
}

// EnsureRules writes what's missing or differs: the priority classes, then
// each policy before its binding.
func (p *Provider) EnsureRules(ctx context.Context, strict bool) error {
	for _, c := range priorityClasses() {
		got, err := p.getClass(ctx, c.Metadata.Name)
		if err == nil && got.Value == c.Value && got.PreemptionPolicy == c.PreemptionPolicy && !got.GlobalDefault {
			continue
		}
		if err == nil {
			// A class's value can't be changed. Pods that have it keep it.
			err = p.client.Delete(ctx, priorityClassesPath+"/"+c.Metadata.Name)
		}
		if err != nil && !errors.Is(err, kube.ErrNotFound) {
			return notAllowed(fmt.Errorf("replace priority class %s: %w", c.Metadata.Name, err))
		}
		if err := p.client.ApplyRaw(ctx, priorityClassesPath+"/"+c.Metadata.Name, c, kube.FieldManager); err != nil {
			return notAllowed(fmt.Errorf("create priority class %s: %w", c.Metadata.Name, err))
		}
	}
	want := p.placeRules()
	if strict {
		want = append(want, p.strictRules()...)
	}
	if err := p.ensureRules(ctx, want); err != nil {
		return err
	}
	if strict {
		return nil
	}
	return p.removeRules(ctx, p.strictRules())
}

// ensureRules writes what's missing or differs, in order.
func (p *Provider) ensureRules(ctx context.Context, want []rule) error {
	for _, r := range want {
		got, err := p.client.Get(ctx, r.path())
		if errors.Is(err, kube.ErrNotFound) {
			if _, err := p.client.Create(ctx, r.collection, r.object); err != nil {
				return ruleError("create", r, err)
			}
			continue
		}
		if err != nil {
			return ruleError("read", r, err)
		}
		patch, err := kube.SpecPatch(got.Spec, r.object.Spec)
		if err != nil {
			return ruleError("read", r, err)
		}
		if patch == nil {
			continue
		}
		if _, err := p.client.Patch(ctx, r.path(), map[string]any{"spec": patch}); err != nil {
			return ruleError("change", r, err)
		}
	}
	return nil
}

// RemoveRules takes the policies away. The priority classes stay: a pod
// that has one couldn't be made again without it.
func (p *Provider) RemoveRules(ctx context.Context) error {
	return p.removeRules(ctx, append(p.strictRules(), p.placeRules()...))
}

// removeRules deletes each binding before its policy.
func (p *Provider) removeRules(ctx context.Context, rules []rule) error {
	for _, r := range slices.Backward(rules) {
		if err := p.client.Delete(ctx, r.path()); err != nil && !errors.Is(err, kube.ErrNotFound) {
			return ruleError("delete", r, err)
		}
	}
	return nil
}

func ruleError(did string, r rule, err error) error {
	return notAllowed(fmt.Errorf("%s %s %s: %w", did, r.object.Kind, r.object.Metadata.Name, err))
}

// notAllowed marks a 403, which is said differently from a cluster that
// doesn't answer.
func notAllowed(err error) error {
	var se *kube.StatusError
	if errors.As(err, &se) && se.Code == http.StatusForbidden {
		return fmt.Errorf("%w: %w", reconcile.ErrProtectionNotAllowed, err)
	}
	return err
}

type taint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
	// TimeAdded is Kubernetes' own, kept as it was.
	TimeAdded string `json:"timeAdded,omitempty"`
}

// setupOf reads how a machine is set up.
func setupOf(o kube.Object) (topology.MachineSetup, []taint, error) {
	var spec struct {
		Taints []taint `json:"taints"`
	}
	if err := decode(o.Spec, &spec); err != nil {
		return topology.MachineSetup{}, nil, fmt.Errorf("decode node %s: %w", o.Metadata.Name, err)
	}
	s := topology.MachineSetup{Name: o.Metadata.Name, Pool: o.Metadata.Labels[kube.LabelPool], Primary: o.Metadata.Labels[kube.LabelPrimary] != ""}
	for k, v := range o.Metadata.Labels {
		if v != "yes" {
			continue // not as written: SetMachine writes it again
		}
		if n, ok := strings.CutPrefix(k, kube.LabelServes); ok {
			s.Serves = append(s.Serves, n)
		} else if n, ok := strings.CutPrefix(k, kube.LabelKeeps); ok {
			s.Keeps = append(s.Keeps, n)
		}
	}
	slices.Sort(s.Serves)
	slices.Sort(s.Keeps)
	for _, t := range spec.Taints {
		switch {
		case t.Effect != noSchedule:
		case t.Key == kube.LabelPool && t.Value == s.Pool:
			s.Taint = topology.TaintPool
		case t.Key == kube.LabelPool:
			s.Taint = "another pool's" // SetMachine takes it away
		case t.Key == kube.TaintControlPlane:
			s.Taint = topology.TaintControlPlane
		}
	}
	return s, spec.Taints, nil
}

// refuses is the first taint that keeps an app off, "" without one. Left out
// are Serendip's own, the control plane's, which Place knows about, and the
// two that say what Ready and the cordon say already: they come and go a
// moment apart from it.
func refuses(taints []taint) string {
	for _, t := range taints {
		switch {
		case t.Effect != noSchedule && t.Effect != "NoExecute":
		case t.Key == kube.LabelPool, t.Key == kube.TaintControlPlane:
		case t.Key == "node.kubernetes.io/not-ready", t.Key == "node.kubernetes.io/unreachable", t.Key == "node.kubernetes.io/unschedulable":
		// Kubernetes lets a pod with a memory request stay on and start on
		// one that's short of memory, and every app has one.
		case t.Key == "node.kubernetes.io/memory-pressure":
		case t.Value != "":
			return t.Key + "=" + t.Value
		default:
			return t.Key
		}
	}
	return ""
}

// SetMachine patches the machine's labels and taints, only where they
// differ, and says whether it did. The patch names the version it read, so a taint somebody else adds
// meanwhile isn't lost.
func (p *Provider) SetMachine(ctx context.Context, m topology.MachineSetup) (bool, error) {
	node, err := p.client.Get(ctx, nodePath(m.Name))
	if errors.Is(err, kube.ErrNotFound) {
		return false, fmt.Errorf("%w: %s", reconcile.ErrNotInCluster, m.Name)
	}
	if err != nil {
		return false, fmt.Errorf("get node %s: %w", m.Name, err)
	}
	_, taints, err := setupOf(node)
	if err != nil {
		return false, err
	}
	want := map[string]string{}
	if m.Pool != "" {
		want[kube.LabelPool] = m.Pool
	}
	if m.Primary {
		want[kube.LabelPrimary] = "yes"
	}
	for _, n := range m.Serves {
		want[kube.LabelServes+n] = "yes"
	}
	for _, n := range m.Keeps {
		want[kube.LabelKeeps+n] = "yes"
	}
	labels := map[string]any{}
	for k, v := range want {
		if node.Metadata.Labels[k] != v {
			labels[k] = v
		}
	}
	for k := range node.Metadata.Labels {
		ours := k == kube.LabelPool || k == kube.LabelPrimary || strings.HasPrefix(k, kube.LabelServes) || strings.HasPrefix(k, kube.LabelKeeps)
		if _, keep := want[k]; ours && !keep {
			labels[k] = nil
		}
	}

	var kept []taint
	var hasControlPlane bool
	ownControlPlane := node.Metadata.Annotations[annotationTaint] != ""
	annotations := map[string]any{}
	for _, t := range taints {
		switch {
		case t.Key == kube.LabelPool:
			continue // written again below
		case t.Key == kube.TaintControlPlane && t.Effect == noSchedule:
			if m.Taint != topology.TaintControlPlane && ownControlPlane {
				continue
			}
			hasControlPlane = true
		}
		kept = append(kept, t)
	}
	switch {
	case m.Taint == topology.TaintPool:
		kept = append(kept, taint{Key: kube.LabelPool, Value: m.Pool, Effect: noSchedule})
	case m.Taint == topology.TaintControlPlane && !hasControlPlane:
		kept = append(kept, taint{Key: kube.TaintControlPlane, Effect: noSchedule})
		annotations[annotationTaint] = "control-plane"
	}
	if m.Taint != topology.TaintControlPlane && ownControlPlane {
		annotations[annotationTaint] = nil
	}

	same := slices.EqualFunc(taints, kept, func(a, b taint) bool { return a.Key == b.Key && a.Value == b.Value && a.Effect == b.Effect })
	if len(labels) == 0 && len(annotations) == 0 && same {
		return false, nil
	}
	meta := map[string]any{"resourceVersion": node.Metadata.ResourceVersion}
	if len(labels) > 0 {
		meta["labels"] = labels
	}
	if len(annotations) > 0 {
		meta["annotations"] = annotations
	}
	patch := map[string]any{"metadata": meta}
	if !same {
		patch["spec"] = map[string]any{"taints": kept}
	}
	if _, err := p.client.Patch(ctx, nodePath(m.Name), patch); err != nil {
		return false, fmt.Errorf("set up node %s: %w", m.Name, err)
	}
	return true, nil
}

type selectorTerm struct {
	MatchExpressions []struct {
		Key string `json:"key"`
	} `json:"matchExpressions"`
	MatchFields []json.RawMessage `json:"matchFields"`
}

// placedSpec is what of a pod says where it may run.
type placedSpec struct {
	podSpec
	NodeSelector      map[string]string `json:"nodeSelector"`
	PriorityClassName string            `json:"priorityClassName"`
	Spread            []struct {
		TopologyKey string `json:"topologyKey"`
	} `json:"topologySpreadConstraints"`
	Tolerations []struct {
		Key               string `json:"key"`
		Effect            string `json:"effect"`
		TolerationSeconds *int64 `json:"tolerationSeconds"`
	} `json:"tolerations"`
	Affinity struct {
		NodeAffinity struct {
			Required struct {
				Terms []selectorTerm `json:"nodeSelectorTerms"`
			} `json:"requiredDuringSchedulingIgnoredDuringExecution"`
			Preferred []struct {
				Preference selectorTerm `json:"preference"`
			} `json:"preferredDuringSchedulingIgnoredDuringExecution"`
		} `json:"nodeAffinity"`
	} `json:"affinity"`
}

// pool is the pool the pod's selector names, and whether it was sent to a
// machine, or to a choice of its own.
func (s placedSpec) pool() (name string, fixed bool) {
	for k := range s.NodeSelector {
		if n, ok := strings.CutPrefix(k, kube.LabelServes); ok {
			return n, false
		}
		if n, ok := strings.CutPrefix(k, kube.LabelKeeps); ok {
			return n, false
		}
		fixed = fixed || k == labelHostname
	}
	for _, t := range s.Affinity.NodeAffinity.Required.Terms {
		fixed = fixed || len(t.MatchFields) > 0
		for _, e := range t.MatchExpressions {
			fixed = fixed || e.Key == labelHostname || strings.HasPrefix(e.Key, kube.PoolLabelPrefix)
		}
	}
	return "", fixed
}

// away is how long the pod stays on a machine the cluster can't reach. The
// API server gives every pod the cluster's own time when it says none.
func (s placedSpec) away() time.Duration {
	for _, t := range s.Tolerations {
		if t.Key == "node.kubernetes.io/unreachable" && t.Effect == "NoExecute" && t.TolerationSeconds != nil {
			return time.Duration(*t.TolerationSeconds) * time.Second
		}
	}
	return resource.RecoveryAfter
}

// prefersPool reports whether the pod asks for a pool's machines first.
func (s placedSpec) prefersPool() bool {
	for _, p := range s.Affinity.NodeAffinity.Preferred {
		for _, e := range p.Preference.MatchExpressions {
			if e.Key == kube.LabelPool {
				return true
			}
		}
	}
	return false
}

func (s placedSpec) usesVolume() bool { return len(s.claims("")) > 0 }

// claims are the names of the claims the pod uses.
func (s placedSpec) claims(pod string) []string {
	var out []string
	for _, v := range s.Volumes {
		switch {
		case v.PersistentVolumeClaim != nil:
			out = append(out, v.PersistentVolumeClaim.ClaimName)
		case len(v.Ephemeral) > 0 && string(v.Ephemeral) != "null":
			out = append(out, pod+"-"+v.Name)
		}
	}
	return out
}

// work reads one pod as PlacedWork; ok is false for one no pool is for.
func (p *Provider) work(pod kube.Object) (w reconcile.PlacedWork, spec placedSpec, ok bool, err error) {
	m := pod.Metadata
	if slices.Contains(systemNamespaces, m.Namespace) || m.DeletionTimestamp != "" || m.Annotations[annotationMirror] != "" ||
		slices.ContainsFunc(m.OwnerReferences, func(o kube.OwnerReference) bool { return o.Kind == "DaemonSet" }) {
		return w, spec, false, nil
	}
	var st struct {
		Phase      string `json:"phase"`
		Conditions []struct {
			condition
			Reason  string `json:"reason"`
			Message string `json:"message"`
		} `json:"conditions"`
	}
	if err := errors.Join(decode(pod.Spec, &spec), decode(pod.Status, &st)); err != nil {
		return w, spec, false, fmt.Errorf("decode pod %s/%s: %w", m.Namespace, m.Name, err)
	}
	if st.Phase == "Succeeded" || st.Phase == "Failed" {
		return w, spec, false, nil
	}
	pool, fixed := spec.pool()
	w = reconcile.PlacedWork{Namespace: m.Namespace, Name: m.Name, Component: m.Labels[p.cfg.ComponentLabel], Environment: m.Labels[p.cfg.EnvironmentLabel], App: appOf(m), Pool: pool,
		Machine: spec.NodeName, Volume: spec.usesVolume(), Fixed: fixed, Prefers: spec.prefersPool(), Placed: pool != "" || fixed, Prioritized: spec.PriorityClassName != "", Away: spec.away(), Spreads: len(spec.Spread) > 0}
	if pool == "" {
		w.Pool = poolApps
		if p.isPlatform(m.Namespace) && !slices.Contains(p.cfg.AppsNamespaces, m.Namespace) {
			w.Pool = poolPlatform
		}
	}
	w.Created, _ = time.Parse(time.RFC3339, m.CreationTimestamp)
	for _, c := range st.Conditions {
		switch {
		case c.Type == "Ready":
			w.Ready = c.Status == "True"
		case c.Type == "PodScheduled" && c.Status == "False" && spec.NodeName == "":
			w.Waiting = c.Message
		}
	}
	return w, spec, true, nil
}

// ReadPlacement reads the machines, the volumes and the pods.
func (p *Provider) ReadPlacement(ctx context.Context) (reconcile.PlacementInCluster, error) {
	var out reconcile.PlacementInCluster
	nodes, err := p.client.List(ctx, "/api/v1/nodes")
	if err != nil {
		return out, fmt.Errorf("list nodes: %w", err)
	}
	out.Ready, out.Refuses = make(map[string]reconcile.MachineReady, len(nodes)), map[string]string{}
	byHost := map[string]string{} // hostname label or name → name
	for _, n := range nodes {
		s, taints, err := setupOf(n)
		if err != nil {
			return out, err
		}
		out.Machines = append(out.Machines, s)
		if mark := refuses(taints); mark != "" {
			out.Refuses[s.Name] = mark
		}
		if out.Ready[s.Name], err = readyOf(n); err != nil {
			return out, err
		}
		byHost[n.Metadata.Name] = n.Metadata.Name
		if h := n.Metadata.Labels[labelHostname]; h != "" {
			byHost[h] = n.Metadata.Name
		}
	}
	pods, err := p.client.List(ctx, "/api/v1/pods")
	if err != nil {
		return out, fmt.Errorf("list pods: %w", err)
	}
	claimPool := map[string]string{} // namespace/claim → the pool of the pod that uses it
	claims := map[string][]string{}  // the work → its claims
	for _, pod := range pods {
		w, spec, ok, err := p.work(pod)
		if err != nil {
			return out, err
		}
		if !ok {
			continue
		}
		out.Work = append(out.Work, w)
		for _, c := range spec.claims(w.Name) {
			claimPool[w.Namespace+"/"+c] = w.Pool
			claims[w.String()] = append(claims[w.String()], w.Namespace+"/"+c)
		}
	}
	slices.SortFunc(out.Work, func(a, b reconcile.PlacedWork) int { return strings.Compare(a.String(), b.String()) })
	var onDisk map[string]string
	out.Volumes, onDisk, out.Unpinned, err = p.volumePools(ctx, byHost, claimPool)
	for i, w := range out.Work {
		for _, c := range claims[w.String()] {
			if on := onDisk[c]; on != "" {
				out.Work[i].FilesOn = on
			}
		}
	}
	return out, err
}

// readyOf is a node's own word on whether it's ready.
func readyOf(o kube.Object) (reconcile.MachineReady, error) {
	var st struct {
		Conditions []struct {
			condition
			LastTransitionTime time.Time `json:"lastTransitionTime"`
		} `json:"conditions"`
	}
	if err := decode(o.Status, &st); err != nil {
		return reconcile.MachineReady{}, fmt.Errorf("decode node %s's status: %w", o.Metadata.Name, err)
	}
	for _, c := range st.Conditions {
		if c.Type == "Ready" {
			return reconcile.MachineReady{Ready: c.Status == "True", Changed: c.LastTransitionTime.UTC()}, nil
		}
	}
	return reconcile.MachineReady{}, nil
}

// volumePools are, by machine, the pools whose work has a volume on its
// disk. A volume no pod uses now belongs to its namespace's pool, so what's
// stopped can start again. onDisk is, by namespace/claim, the one machine its
// volume is on. unpinned: one isn't tied to a single machine.
func (p *Provider) volumePools(ctx context.Context, byHost, claimPool map[string]string) (_ map[string][]string, onDisk map[string]string, unpinned bool, _ error) {
	pvs, err := p.client.List(ctx, "/api/v1/persistentvolumes")
	if err != nil {
		return nil, nil, false, fmt.Errorf("list volumes: %w", err)
	}
	sets := map[string]map[string]bool{}
	onDisk = map[string]string{}
	for _, pv := range pvs {
		var spec volumeSpec
		var st volumeStatus
		if err := errors.Join(decode(pv.Spec, &spec), decode(pv.Status, &st)); err != nil {
			return nil, nil, false, fmt.Errorf("decode volume %s: %w", pv.Metadata.Name, err)
		}
		if st.Phase != "Bound" || spec.ClaimRef == nil {
			continue
		}
		ns := spec.ClaimRef.Namespace
		pool := claimPool[ns+"/"+spec.ClaimRef.Name]
		switch {
		case pool != "":
		case slices.Contains(systemNamespaces, ns):
			continue
		case p.isPlatform(ns) && !slices.Contains(p.cfg.AppsNamespaces, ns):
			pool = poolPlatform
		default:
			pool = poolApps
		}
		unpinned = unpinned || !pinnedToOne(spec)
		for host, name := range byHost {
			if pinnedTo(spec, map[string]bool{host: true}) {
				if sets[name] == nil {
					sets[name] = map[string]bool{}
				}
				sets[name][pool] = true
				if pinnedToOne(spec) {
					onDisk[ns+"/"+spec.ClaimRef.Name] = name
				}
			}
		}
	}
	out := make(map[string][]string, len(sets))
	for name, pools := range sets {
		out[name] = slices.Sorted(maps.Keys(pools))
	}
	return out, onDisk, unpinned, nil
}

// EvictOthers asks the machine's pods of other pools to leave, once each.
func (p *Provider) EvictOthers(ctx context.Context, machine string, pools []string) ([]reconcile.PodRef, error) {
	local, err := p.LocalVolumes(ctx, machine)
	if err != nil {
		return nil, err
	}
	localClaims := map[string]string{}
	for _, v := range local {
		localClaims[v.ClaimNamespace+"/"+v.Claim] = v.Volume
	}
	pods, err := p.client.List(ctx, "/api/v1/pods?fieldSelector="+url.QueryEscape("spec.nodeName="+machine))
	if err != nil {
		return nil, fmt.Errorf("list pods on %s: %w", machine, err)
	}
	var remaining, ask []reconcile.PodRef
	for _, pod := range pods {
		ref := reconcile.PodRef{Namespace: pod.Metadata.Namespace, Name: pod.Metadata.Name}
		if pod.Metadata.DeletionTimestamp != "" && !slices.Contains(systemNamespaces, ref.Namespace) {
			ref.Reason, ref.Message = reconcile.PodTerminating, "stopping"
			remaining = append(remaining, ref)
			continue
		}
		w, spec, ok, err := p.work(pod)
		if err != nil {
			return sortPods(remaining), err
		}
		switch {
		case !ok, w.Machine != machine, slices.Contains(pools, w.Pool), w.Fixed:
		case unacknowledged(pod.Metadata, spec.podSpec, localClaims, nil) != "":
		case controller(pod.Metadata).Kind == "":
			ref.Reason, ref.Message = reconcile.PodUnmanaged, "no controller would start it again elsewhere"
			remaining = append(remaining, ref)
		default:
			ask = append(ask, ref)
		}
	}
	for i, ref := range ask {
		out, msg, err := p.evict(ctx, ref)
		if err != nil {
			return sortPods(append(remaining, ask[i:]...)), err
		}
		switch out {
		case evictGone:
			continue
		case evictLeaving:
			ref.Reason, ref.Message = reconcile.PodTerminating, "asked to leave"
		case evictBudget:
			ref.Reason, ref.Message = reconcile.PodDisruptionBudget, msg
		default:
			ref.Reason, ref.Message = reconcile.PodEvictionRefused, msg
		}
		remaining = append(remaining, ref)
	}
	return sortPods(remaining), nil
}
