package openchoreo

import "github.com/serendip-infra/serendip-infra/providers/kubernetes"

// An app that asks for a named pool (spec 041 plan decision 13): where it
// runs and what it tolerates are in its own template, so they hold when the
// cluster's placement rules fail or are gone.

// poolProperty is the component type's environment-config property with the
// pool's name, reserved like secretEnvProperty.
const poolProperty = "serendipPool"

const (
	releaseNeedsNewPoolMessage = "this release predates node pools: deploy a newer release"
	typeNeedsUpdatePoolMessage = "the platform's component type predates node pools: waiting for it to be updated"
)

// The pool's pod fields, as CEL. With no pool each renders nothing, so no
// Deployment without one rolls.
const (
	poolConfig = "environmentConfigs." + poolProperty
	poolOn     = poolConfig + ` != ""`

	podNodeSelector = `${` + poolOn + ` ? dyn({(` + volOn + ` ? "` + kubernetes.LabelKeeps + `" : "` + kubernetes.LabelServes + `") + ` + poolConfig + `: "yes"}) : oc_omit()}`
	// The pool's, and the app's own wait on a machine that's gone
	// (serving.go).
	podTolerations = `${(` + poolOn + ` || ` + awayOn + `) ? ` +
		`(` + poolOn + ` ? dyn([{"key": "` + kubernetes.LabelPool + `", "operator": "Equal", "value": ` + poolConfig + `, "effect": "NoSchedule"}]) : dyn([])) + ` +
		`(` + awayOn + ` ? ` + awayTolerations + ` : dyn([])) : oc_omit()}`
	podAffinity = `${` + poolOn + ` ? dyn({"nodeAffinity": {"preferredDuringSchedulingIgnoredDuringExecution": [{"weight": 100, "preference": {"matchExpressions": [{"key": "` +
		kubernetes.LabelPool + `", "operator": "In", "values": [` + poolConfig + `]}]}}]}}) : oc_omit()}`
)
