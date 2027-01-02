package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// What the cluster itself refuses a person's kubectl (ADR 0040): roles made
// from accessList, and admission rules over the object as it would be
// stored. They hold whatever Serendip's own check lets through.

const (
	// PersonPrefix and accessGroupPrefix start the names Serendip speaks
	// under for a person.
	PersonPrefix      = "serendip:person:"
	accessGroupPrefix = "serendip:kubectl:"

	rbacGroup        = "rbac.authorization.k8s.io"
	rolesPath        = "/apis/" + rbacGroup + "/v1/clusterroles"
	roleBindingsPath = "/apis/" + rbacGroup + "/v1/clusterrolebindings"

	placesPolicy       = "serendip-kubectl-places"
	workloadsPolicy    = "serendip-kubectl-workloads"
	servicesPolicy     = "serendip-kubectl-services"
	tokenSecretsPolicy = "serendip-token-secrets"
	podRulesPolicy     = "serendip-pod-rules"

	labelEnforce        = "pod-security.kubernetes.io/enforce"
	labelEnforceVersion = labelEnforce + "-version"
	levelBaseline       = "baseline"
	levelRestricted     = "restricted"

	celPerson = `request.userInfo.?groups.orValue([]).exists(g, g.startsWith('` + accessGroupPrefix + `'))`
	// celAdmin is the cluster's administrator: root on a machine.
	celAdmin = `'system:masters' in request.userInfo.?groups.orValue([])`
	// celEnforced: the namespace has the pod rules.
	celLevels = `['` + levelBaseline + `', '` + levelRestricted + `']`
)

var allNeeds = []clusteraccess.Need{clusteraccess.Read, clusteraccess.Logs, clusteraccess.Change, clusteraccess.Shell, clusteraccess.Forward}

// accessGroup is the one group a request is passed on with: the cluster
// then allows that kind of request and no other.
func accessGroup(n clusteraccess.Need) string {
	if n == clusteraccess.PlatformLogs {
		n = clusteraccess.Logs
	}
	return accessGroupPrefix + string(n)
}

type (
	roleRule struct {
		APIGroups []string `json:"apiGroups"`
		Resources []string `json:"resources"`
		Verbs     []string `json:"verbs"`
	}
	clusterRole struct {
		APIVersion string          `json:"apiVersion"`
		Kind       string          `json:"kind"`
		Metadata   kube.ObjectMeta `json:"metadata"`
		Rules      []roleRule      `json:"rules"`
	}
	roleRef struct {
		APIGroup string `json:"apiGroup"`
		Kind     string `json:"kind"`
		Name     string `json:"name"`
	}
	clusterRoleBinding struct {
		APIVersion string          `json:"apiVersion"`
		Kind       string          `json:"kind"`
		Metadata   kube.ObjectMeta `json:"metadata"`
		RoleRef    roleRef         `json:"roleRef"`
		Subjects   []roleRef       `json:"subjects"`
	}
)

// accessRoles are accessList as the cluster's own roles.
func accessRoles() ([]clusterRole, []clusterRoleBinding) {
	var roles []clusterRole
	var bindings []clusterRoleBinding
	for _, need := range allNeeds {
		name := "serendip-kubectl-" + strings.ToLower(string(need))
		role := clusterRole{APIVersion: rbacGroup + "/v1", Kind: "ClusterRole", Metadata: kube.ObjectMeta{Name: name}}
		for _, a := range accessList {
			if a.need == need {
				role.Rules = append(role.Rules, roleRule{[]string{a.group}, a.resources, a.verbs})
			}
		}
		roles = append(roles, role)
		bindings = append(bindings, clusterRoleBinding{APIVersion: rbacGroup + "/v1", Kind: "ClusterRoleBinding", Metadata: kube.ObjectMeta{Name: name},
			RoleRef: roleRef{rbacGroup, "ClusterRole", name}, Subjects: []roleRef{{rbacGroup, "Group", accessGroup(need)}}})
	}
	return roles, bindings
}

// check is one thing a policy demands, with its words for the person.
func check(expression, message string) any {
	return map[string]any{"expression": expression, "reason": "Forbidden", "message": message}
}

func validating(name string, resources, conditions, variables, checks []any) []rule {
	spec := map[string]any{
		"failurePolicy": "Fail",
		"matchConstraints": map[string]any{"matchPolicy": "Equivalent", "namespaceSelector": map[string]any{}, "objectSelector": map[string]any{},
			"resourceRules": resources},
		"matchConditions": conditions, "validations": checks,
	}
	if variables != nil {
		spec["variables"] = variables
	}
	return []rule{
		{validatingPath, kube.Object{APIVersion: placementPolicyGroup, Kind: "ValidatingAdmissionPolicy", Metadata: kube.ObjectMeta{Name: name}, Spec: rawJSON(spec)}},
		{validatingBindPath, kube.Object{APIVersion: placementPolicyGroup, Kind: "ValidatingAdmissionPolicyBinding", Metadata: kube.ObjectMeta{Name: name},
			Spec: rawJSON(map[string]any{"policyName": name, "validationActions": []string{"Deny", "Audit"}})}},
	}
}

func matches(group string, operations []string, resources ...string) any {
	return map[string]any{"apiGroups": []string{group}, "apiVersions": []string{"*"}, "operations": operations, "resources": resources, "scope": "*"}
}

// celOwnLabel says whether a label key is the platform's.
func (p *Provider) celOwnLabel(key string) string {
	domains := []string{kube.PoolLabelPrefix}
	for _, l := range p.cfg.ManagedLabels {
		if d, _, ok := strings.Cut(l, "/"); ok {
			domains = append(domains, d+"/")
		}
	}
	slices.Sort(domains)
	return celList(slices.Compact(domains)) + `.exists(d, ` + key + `.startsWith(d))`
}

// accessPolicies are the admission rules for a person's requests, and the
// one about token Secrets, which is for everybody.
func (p *Provider) accessPolicies() []rule {
	protected := celList(p.protectedNamespaces())
	people := []any{named("a-person", celPerson)}
	// The labels of the object and of the pods it makes: an app's own must
	// not be borrowed, nor taken off.
	ownLabels := func(at string) string {
		return at + `.?metadata.?labels.orValue({})`
	}
	sameOwn := func(now, was string) string {
		return ownLabels(now) + `.all(k, !(` + p.celOwnLabel("k") + `) || ` + ownLabels(was) + `[?k] == ` + ownLabels(now) + `[?k]) && ` +
			ownLabels(was) + `.all(k, !(` + p.celOwnLabel("k") + `) || k in ` + ownLabels(now) + `)`
	}
	variables := []any{
		named("was", `oldObject == null ? dyn({}) : dyn(oldObject)`),
		named("now", `object == null ? dyn({}) : dyn(object)`),
		named("changes", `request.operation == 'CREATE' || request.operation == 'UPDATE'`),
		named("platforms", ownLabels("variables.was")+`.exists(k, `+p.celOwnLabel("k")+`)`),
		// An object of no namespace has the namespace "". A Namespace's
		// own request names itself.
		named("isNamespace", `request.resource.group == '' && request.resource.resource == 'namespaces'`),
		named("place", `variables.isNamespace ? '' : request.?namespace.orValue('')`),
	}
	everything := []any{matches("*", []string{"CREATE", "UPDATE", "DELETE", "CONNECT"}, "*/*")}
	out := validating(placesPolicy, everything, people, variables, []any{
		check(`variables.place != '' || (variables.isNamespace && request.operation == 'CREATE') || request.resource.group in ['authorization.k8s.io', 'authentication.k8s.io']`,
			"What belongs to the whole cluster is changed in Serendip, not with kubectl."),
		check(`!(variables.place in `+protected+`)`,
			"This namespace is the platform's own: kubectl may look there, and nothing more."),
		check(`variables.place == '' || namespaceObject.metadata.?labels[?'`+labelEnforce+`'].orValue('') in `+celLevels,
			"This namespace doesn't have the pod rules yet, as something in it wouldn't pass. Settings, Protection names it."),
		check(`request.operation != 'DELETE' || (request.resource.resource == 'pods' && request.?subResource.orValue('') == '' && `+
			`variables.was.?metadata.?ownerReferences.orValue([]).exists(o, o.?controller.orValue(false) && o.kind in ['ReplicaSet', 'StatefulSet', 'DaemonSet']))`,
			"kubectl deletes only a pod that its controller makes again. Deleting anything else needs an Approval: delete it in Serendip."),
		// The API server itself asks for no time for a pod that isn't running.
		check(`request.operation != 'DELETE' || request.?options.?gracePeriodSeconds.orValue(30) != 0 || `+
			`variables.was.?spec.?nodeName.orValue('') == '' || variables.was.?status.?phase.orValue('') in ['Succeeded', 'Failed']`,
			"A pod gets time to stop: two copies on one volume could harm it. Delete it without --force."),
		// A false owner has the cluster's clean-up delete the object.
		check(`!variables.changes || variables.isNamespace || variables.now.?metadata.?ownerReferences.orValue([]) == variables.was.?metadata.?ownerReferences.orValue([])`,
			"An object's owner can't be changed: the cluster would delete it with that owner."),
		check(`request.operation != 'UPDATE' || variables.now.?metadata.?finalizers.orValue([]) == variables.was.?metadata.?finalizers.orValue([])`,
			"An object's finalizers can't be changed."),
		check(`!variables.changes || variables.isNamespace || (`+sameOwn("variables.now", "variables.was")+`)`,
			"The platform's own labels can't be set, changed or removed."),
		check(`!variables.changes || variables.isNamespace || request.?subResource.orValue('') != '' || (`+
			sameOwn("variables.now.?spec.?template", "variables.was.?spec.?template")+` && `+
			sameOwn("variables.now.?spec.?jobTemplate", "variables.was.?spec.?jobTemplate")+` && `+
			sameOwn("variables.now.?spec.?jobTemplate.?spec.?template", "variables.was.?spec.?jobTemplate.?spec.?template")+`)`,
			"The platform's own labels can't be set, changed or removed."),
		check(`request.operation != 'UPDATE' || !variables.platforms || request.resource.resource in ['deployments', 'statefulsets', 'pods']`,
			"Serendip made this for an app and puts it back. Change the app in Serendip."),
		check(`!variables.changes || request.resource.resource != 'networkpolicies' || !namespaceObject.metadata.?labels.orValue({}).exists(k, `+p.celOwnLabel("k")+`)`,
			"Who may reach an app is set in Serendip: a policy here could open what it closes."),
		check(`!variables.isNamespace || !(object.metadata.name in `+protected+` || `+celList(p.cfg.ReservedNames)+`.exists(r, object.metadata.name.startsWith(r)))`,
			"This name is kept for the platform."),
		check(`!variables.isNamespace || object.metadata.?labels.orValue({}).all(k, !k.contains('/') || k == 'kubernetes.io/metadata.name' || k.startsWith('pod-security.kubernetes.io/') || k.startsWith('app.kubernetes.io/'))`,
			"A namespace's labels decide what may reach it, so kubectl sets only plain ones."),
	})
	writes := []string{"CREATE", "UPDATE"}
	out = append(out, validating(workloadsPolicy, []any{
		matches("", writes, "pods", "persistentvolumeclaims"),
		matches("apps", writes, "deployments", "statefulsets", "deployments/scale", "statefulsets/scale"),
		matches("batch", writes, "jobs", "cronjobs"),
		matches("autoscaling", writes, "horizontalpodautoscalers"),
	}, people, workloadVariables(), workloadChecks())...)
	same := func(field, empty string) string {
		return `object.spec.?` + field + `.orValue(` + empty + `) == (oldObject == null ? ` + empty + ` : dyn(oldObject).spec.?` + field + `.orValue(` + empty + `))`
	}
	out = append(out, validating(servicesPolicy, []any{matches("", writes, "services")}, people, nil, []any{
		check(`object.spec.?type.orValue('ClusterIP') == 'ClusterIP' || `+same("type", "''"),
			"A Service made with kubectl is inside the cluster only (ClusterIP). An app's addresses are set in Serendip."),
		check(`size(object.spec.?externalIPs.orValue([])) == 0 || `+same("externalIPs", "[]"),
			"A Service can't take outside addresses (externalIPs)."),
	})...)
	return append(out, validating(tokenSecretsPolicy, []any{matches("", writes, "secrets")}, []any{
		named("a-token", `object.?type.orValue('') == 'kubernetes.io/service-account-token'`),
		named("not-the-platforms", `!(request.?namespace.orValue('') in `+protected+`)`),
	}, nil, []any{check(`request.userInfo.username == '`+kube.ClusterUser+`' || `+celAdmin,
		"A Secret that is an account's token never ends, so it can't be made here. Use an API key or a workload identity of Serendip's.")})...)
}

func workloadVariables() []any {
	spec := func(o string) string {
		return `(has(` + o + `.spec.jobTemplate) ? ` + o + `.spec.jobTemplate.spec.template.spec : (has(` + o + `.spec.template) ? ` + o + `.spec.template.spec : ` + o + `.spec))`
	}
	containers := func(s string) string {
		return s + `.?containers.orValue([]) + ` + s + `.?initContainers.orValue([])`
	}
	return []any{
		named("now", `dyn(object)`),
		named("was", `oldObject == null ? dyn({'spec': {}}) : dyn(oldObject)`),
		named("spec", spec("variables.now")),
		named("old", spec("variables.was")),
		named("containers", containers("variables.spec")),
		named("oldContainers", containers("variables.old")),
	}
}

// workloadChecks are about what a workload may ask for. One that the
// platform made keeps what it has: every check lets the old value stand.
func workloadChecks() []any {
	kept := func(field, empty, allowed string) string {
		return `variables.spec.?` + field + `.orValue(` + empty + `) in ` + allowed + ` || variables.spec.?` + field + ` == variables.old.?` + field
	}
	machine := func(k string) string {
		return `(` + k + ` in ['kubernetes.io/hostname', 'k3s.io/hostname'] || ` + k + `.startsWith('node-role.kubernetes.io/') || ` + k + `.startsWith('` + kube.PoolLabelPrefix + `'))`
	}
	// The cluster itself gives a pod its pool and its priority as it's made,
	// before these checks.
	givenPools := celList([]string{kube.LabelServes + poolApps, kube.LabelKeeps + poolApps})
	return []any{
		check(`!(request.resource.resource in ['deployments', 'statefulsets']) || request.operation == 'CREATE' || `+
			`object.spec.?replicas.orValue(0) > 0 || variables.was.spec.?replicas.orValue(0) == 0`,
			"Scaling to zero stops the app, which needs an Approval. Stop it in Serendip."),
		check(`request.resource.resource != 'horizontalpodautoscalers' || object.spec.?minReplicas.orValue(1) > 0`,
			"An autoscaler can't go to zero copies: that stops the app."),
		check(kept("nodeName", "''", "['']"),
			"Serendip places work by node pools, so a pod can't pick its machine."),
		check(`variables.spec.?nodeSelector.orValue({}).all(k, !`+machine("k")+` || k in `+givenPools+`) || variables.spec.?nodeSelector == variables.old.?nodeSelector`,
			"Serendip places work by node pools, so a pod can't pick its machine."),
		check(`variables.spec.?affinity.?nodeAffinity.?requiredDuringSchedulingIgnoredDuringExecution.?nodeSelectorTerms.orValue([]).all(t, `+
			`size(t.?matchFields.orValue([])) == 0 && t.?matchExpressions.orValue([]).all(e, !`+machine("e.key")+`)) || `+
			`variables.spec.?affinity.?nodeAffinity == variables.old.?affinity.?nodeAffinity`,
			"Serendip places work by node pools, so a pod can't pick its machine."),
		check(`variables.spec.?tolerations.orValue([]).all(t, variables.old.?tolerations.orValue([]).exists(o, o == t) || `+
			`(t.?key.orValue('') != '' && !`+machine("t.key")+`))`,
			"A pod can't tolerate what keeps work off a machine (the control plane's, or a pool's)."),
		check(kept("priorityClassName", "''", `['', '`+priorityApps+`']`),
			"A pod's priority comes from Serendip."),
		check(kept("serviceAccountName", "''", "['', 'default']"),
			"A workload's identity comes from Serendip, so a service account can't be chosen here."),
		check(kept("serviceAccount", "''", "['', 'default']"),
			"A workload's identity comes from Serendip, so a service account can't be chosen here."),
		check(`variables.containers.all(c, c.?env.orValue([]).all(e, !e.?valueFrom.?secretKeyRef.hasValue() || `+
			`variables.oldContainers.exists(o, o.?env.orValue([]).exists(x, x.?valueFrom.?secretKeyRef == e.?valueFrom.?secretKeyRef)))`+
			` && c.?envFrom.orValue([]).all(f, !f.?secretRef.hasValue() || `+
			`variables.oldContainers.exists(o, o.?envFrom.orValue([]).exists(x, x.?secretRef == f.?secretRef))))`,
			"A workload is given a Secret in Serendip, where it's checked and recorded, not with kubectl."),
		check(`variables.spec.?imagePullSecrets.orValue([]).all(s, variables.old.?imagePullSecrets.orValue([]).exists(o, o == s))`,
			"A workload is given a Secret in Serendip, where it's checked and recorded, not with kubectl."),
		check(`variables.spec.?volumes.orValue([]).all(v, variables.old.?volumes.orValue([]).exists(o, o == v) || `+
			`has(v.emptyDir) || has(v.configMap) || has(v.downwardAPI) || has(v.persistentVolumeClaim) || `+
			`(has(v.ephemeral) && !v.ephemeral.?volumeClaimTemplate.?spec.?volumeName.hasValue()) || `+
			`(has(v.projected) && v.projected.?sources.orValue([]).all(s, has(s.configMap) || has(s.downwardAPI) || `+
			// Every pod has its own account's token from Kubernetes. One for
			// another service is an identity.
			`(has(s.serviceAccountToken) && s.serviceAccountToken.?audience.orValue('') == ''))))`,
			"A new volume may be a claim, a ConfigMap or an empty folder. Secrets and identities are given in Serendip."),
		check(`request.resource.resource != 'persistentvolumeclaims' || object.spec.?volumeName.orValue('') == '' || object.spec.?volumeName == variables.was.spec.?volumeName`,
			"A claim can't name a volume that's there already."),
		check(`object.spec.?volumeClaimTemplates.orValue([]).all(t, !t.?spec.?volumeName.hasValue()) || object.spec.?volumeClaimTemplates == variables.was.spec.?volumeClaimTemplates`,
			"A claim can't name a volume that's there already."),
	}
}

// podRulePolicy has the API server give each new namespace the pod rules
// from its first moment, and give them back to one that had them. Only the
// cluster's administrator may name another level.
func (p *Provider) podRulePolicy() []rule {
	level := func(o string) string {
		return o + `.metadata.?labels[?'` + labelEnforce + `'].orValue('')`
	}
	version := `object.metadata.?labels[?'` + labelEnforceVersion + `'].orValue('latest') != 'latest'`
	patch := `(has(object.metadata.labels) ? [] : [JSONPatch{op: "add", path: "/metadata/labels", value: {}}]) + ` +
		`[JSONPatch{op: "add", path: "/metadata/labels/" + jsonpatch.escapeKey("` + labelEnforce + `"), value: ` +
		`(oldObject != null && ` + level("oldObject") + ` == '` + levelRestricted + `') || ` + level("object") + ` == '` + levelRestricted + `' ? '` + levelRestricted + `' : '` + levelBaseline + `'}] + ` +
		`(` + version + ` ? [JSONPatch{op: "add", path: "/metadata/labels/" + jsonpatch.escapeKey("` + labelEnforceVersion + `"), value: "latest"}] : [])`
	weaker := `request.operation == 'CREATE' ? !(` + level("object") + ` in ` + celLevels + `) || ` + version + ` : ` +
		`(` + level("oldObject") + ` in ` + celLevels + ` && (!(` + level("object") + ` in ` + celLevels + `) || ` + version + ` || ` +
		`(` + level("oldObject") + ` == '` + levelRestricted + `' && ` + level("object") + ` != '` + levelRestricted + `')))`
	return []rule{
		{mutatingPath, kube.Object{APIVersion: placementPolicyGroup, Kind: "MutatingAdmissionPolicy", Metadata: kube.ObjectMeta{Name: podRulesPolicy},
			Spec: rawJSON(map[string]any{
				"failurePolicy": "Fail", "reinvocationPolicy": "Never",
				"matchConstraints": map[string]any{"matchPolicy": "Equivalent", "namespaceSelector": map[string]any{}, "objectSelector": map[string]any{},
					"resourceRules": []any{matches("", []string{"CREATE", "UPDATE"}, "namespaces")}},
				"matchConditions": []any{
					named("not-the-platforms", `!(object.metadata.name in `+celList(p.protectedNamespaces())+`)`),
					named("weaker", weaker),
					named("not-by-the-administrator", `!(`+celAdmin+`) || (request.operation == 'CREATE' && `+level("object")+` == '')`),
				},
				"mutations": []any{map[string]any{"patchType": "JSONPatch", "jsonPatch": map[string]any{"expression": patch}}},
			})}},
		{mutatingBindingPath, kube.Object{APIVersion: placementPolicyGroup, Kind: "MutatingAdmissionPolicyBinding", Metadata: kube.ObjectMeta{Name: podRulesPolicy},
			Spec: rawJSON(map[string]any{"policyName": podRulesPolicy})}},
	}
}

var _ reconcile.AccessRules = (*Provider)(nil)

// AccessRules says what the cluster holds of the rules for kubectl.
func (p *Provider) AccessRules(ctx context.Context) (reconcile.PlacementRules, error) {
	state := reconcile.RulesInPlace
	for _, r := range append(p.accessPolicies(), p.podRulePolicy()...) {
		got, err := p.client.Get(ctx, r.path())
		if errors.Is(err, kube.ErrNotFound) || err == nil && got.Metadata.DeletionTimestamp != "" {
			if served, err := p.placementServed(ctx); err != nil {
				return "", err
			} else if !served {
				return reconcile.RulesNotAvailable, nil
			}
			return reconcile.RulesMissing, nil
		}
		if err != nil {
			return "", ruleError("read", r, err)
		}
		if patch, err := kube.SpecPatch(got.Spec, r.object.Spec); err != nil {
			return "", ruleError("read", r, err)
		} else if patch != nil {
			state = reconcile.RulesChanged
		}
	}
	roles, bindings := accessRoles()
	for i, role := range roles {
		var gotRole clusterRole
		var gotBinding clusterRoleBinding
		for _, o := range []struct {
			path string
			into any
		}{{rolesPath + "/" + role.Metadata.Name, &gotRole}, {roleBindingsPath + "/" + role.Metadata.Name, &gotBinding}} {
			raw, err := p.client.GetRaw(ctx, o.path)
			if gone(err) {
				return reconcile.RulesMissing, nil
			}
			if err != nil {
				return "", notAllowed(fmt.Errorf("read %s: %w", o.path, err))
			}
			if err := json.Unmarshal(raw, o.into); err != nil {
				return "", fmt.Errorf("decode %s: %w", o.path, err)
			}
		}
		if !reflect.DeepEqual(gotRole.Rules, role.Rules) || gotBinding.RoleRef != bindings[i].RoleRef || !reflect.DeepEqual(gotBinding.Subjects, bindings[i].Subjects) {
			state = reconcile.RulesChanged
		}
	}
	return state, nil
}

func gone(err error) bool {
	var se *kube.StatusError
	return errors.Is(err, kube.ErrNotFound) || errors.As(err, &se) && se.Code == http.StatusNotFound
}

// EnsureAccessRules writes what's missing or differs: what refuses before
// what allows.
func (p *Provider) EnsureAccessRules(ctx context.Context) error {
	defer p.unsettled()
	if err := p.ensureRules(ctx, append(p.accessPolicies(), p.podRulePolicy()...)); err != nil {
		return err
	}
	roles, bindings := accessRoles()
	for i, role := range roles {
		if err := p.replace(ctx, rolesPath, role.Metadata.Name, role); err != nil {
			return err
		}
		if err := p.replace(ctx, roleBindingsPath, role.Metadata.Name, bindings[i]); err != nil {
			return err
		}
	}
	return nil
}

// replace writes a whole object. Nobody else's fields stay: a rule that
// somebody added to a role would be a right.
func (p *Provider) replace(ctx context.Context, collection, name string, object any) error {
	path := collection + "/" + name
	err := p.client.PutRaw(ctx, path, object) // makes it, too
	var se *kube.StatusError
	if errors.As(err, &se) && se.Code == http.StatusUnprocessableEntity {
		// What a binding points at can't be changed.
		if err = p.client.Delete(ctx, path); err == nil {
			err = p.client.PutRaw(ctx, path, object)
		}
	}
	if err != nil {
		return notAllowed(fmt.Errorf("write %s: %w", name, err))
	}
	return nil
}
