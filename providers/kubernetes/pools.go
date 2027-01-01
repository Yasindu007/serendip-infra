package kubernetes

// Node pools' names in the cluster (spec 041, ADR 0038): the Compute provider
// writes them on machines, and a provider whose own template says where it
// runs reads them. All labels have the value "yes" but LabelPool, whose value
// is the machine's pool; its key is a named pool's taint too.
const (
	// PoolLabelPrefix starts every one of them.
	PoolLabelPrefix = "serendip.dev/"
	LabelPool       = PoolLabelPrefix + "pool"
	LabelPrimary    = PoolLabelPrefix + "primary"
	// LabelServes and LabelKeeps are followed by a pool's name: the machine
	// takes its work, or its work with a volume.
	LabelServes = PoolLabelPrefix + "serves-"
	LabelKeeps  = PoolLabelPrefix + "keeps-"

	// LabelApp, with LabelYes, is on the Service of every app: what the
	// gateway's rules for apps go by (plan decision 12).
	LabelApp = PoolLabelPrefix + "app"
	LabelYes = "yes"

	// TaintControlPlane is Kubernetes' own key: what every cluster runs
	// beside its control plane tolerates it already.
	TaintControlPlane = "node-role.kubernetes.io/control-plane"
)

type (
	object = map[string]any
	list   = []any
)

// ToleratesControlPlane lets a pod run beside the control plane.
func ToleratesControlPlane() []any {
	return list{object{"key": TaintControlPlane, "operator": "Exists", "effect": "NoSchedule"}}
}

// OnPrimary keeps a pod on the machine Serendip runs on, where the platform's
// names point: the gateway and its controller (plan decision 12). While
// machines have no pools it says nothing, so it can always be in a template.
func OnPrimary() map[string]any {
	return required(object{"key": LabelPrimary, "operator": "Exists"})
}

// OnPlatformOrPrimary keeps a pod off apps' machines, and lets either the
// platform's machine or the primary be off. It prefers the platform's.
func OnPlatformOrPrimary() map[string]any {
	platform := object{"key": LabelPool, "operator": "In", "values": list{"platform"}}
	out := required(platform, object{"key": LabelPrimary, "operator": "Exists"})
	out["nodeAffinity"].(object)["preferredDuringSchedulingIgnoredDuringExecution"] = list{
		object{"weight": 100, "preference": object{"matchExpressions": list{platform}}}}
	return out
}

// required matches a machine that meets any of the expressions, or has no
// pool.
func required(any ...object) object {
	terms := list{object{"matchExpressions": list{object{"key": LabelPool, "operator": "DoesNotExist"}}}}
	for _, e := range any {
		terms = append(terms, object{"matchExpressions": list{e}})
	}
	return object{"nodeAffinity": object{"requiredDuringSchedulingIgnoredDuringExecution": object{"nodeSelectorTerms": terms}}}
}
