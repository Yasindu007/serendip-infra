package openchoreo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// Replacing an app's copy without an interruption (spec 041 plan decision
// 5): a new copy counts once its port answers, and an old one goes on for a
// moment after it's told to stop, until the gateway sends it nothing more.
//
// Its copies are spread over machines, counting only those of the same
// version, and as a preference: a full or missing machine holds no copy up
// (plan decision 6).
//
// All of it is in the pod's template, so adding it restarts an app. It's
// given at its first deploy, or with a change that restarts it anyway, and
// never by itself.

// servingProperty is the component type's environment-config property with
// them, reserved like secretEnvProperty. Its path isn't in the binding: it's
// the default in the release's own copy of the type, so a health path moves
// through the pipeline and rolls back with its release.
const servingProperty = "serendipServing"

const (
	// stopAfter is how long a copy goes on after it's told to stop: T001
	// lost no request with it.
	stopAfter = 5
	// Every probePeriod seconds; probeFailures in a row take a copy out of
	// the gateway, so one slow moment doesn't.
	probePeriod   = 2
	probeTimeout  = 2
	probeFailures = 5
)

var (
	servingConfig = "environmentConfigs." + servingProperty
	servingProbe  = fmt.Sprintf(`"periodSeconds": %d, "timeoutSeconds": %d, "failureThreshold": %d`, probePeriod, probeTimeout, probeFailures)

	containerReadiness = `${` + servingConfig + `.port > 0 ? (` + servingConfig + `.path != "" ? ` +
		`dyn({"httpGet": {"path": ` + servingConfig + `.path, "port": ` + servingConfig + `.port}, ` + servingProbe + `}) : ` +
		`dyn({"tcpSocket": {"port": ` + servingConfig + `.port}, ` + servingProbe + `})) : oc_omit()}`
	// With files the old copy stops before the new one starts, so waiting
	// would only make that longer.
	podSpread = `${` + servingConfig + `.spread && !(` + volOn + `) ? dyn([{"maxSkew": 1, "topologyKey": "kubernetes.io/hostname", "whenUnsatisfiable": "ScheduleAnyway", ` +
		`"labelSelector": {"matchLabels": metadata.podSelectors}, "matchLabelKeys": ["pod-template-hash"]}]) : oc_omit()}`

	containerLifecycle = `${` + servingConfig + `.stopAfter > 0 && !(` + volOn + `) ? dyn({"preStop": {"sleep": {"seconds": ` + servingConfig + `.stopAfter}}}) : oc_omit()}`
)

// awayOn: the app starts again sooner than the cluster's five minutes when
// its machine is gone (resource.RecoveryFast). Its files wouldn't move, so
// one that has any keeps those.
const awayOn = `(environmentConfigs.` + servingProperty + `.awayAfter > 0 && !(` + volOn + `))`

const (
	awayMark = `", "operator": "Exists", "effect": "NoExecute", "tolerationSeconds": environmentConfigs.` + servingProperty + `.awayAfter}`

	awayTolerations = `dyn([{"key": "node.kubernetes.io/not-ready` + awayMark + `, {"key": "node.kubernetes.io/unreachable` + awayMark + `])`
)

func servingPropertySchema() map[string]any {
	return map[string]any{
		"type":    "object",
		"default": map[string]any{},
		"properties": map[string]any{
			"port":      map[string]any{"type": "integer", "default": 0},
			"stopAfter": map[string]any{"type": "integer", "default": 0},
			"path":      map[string]any{"type": "string", "default": ""},
			"spread":    map[string]any{"type": "boolean", "default": false},
			"awayAfter": map[string]any{"type": "integer", "default": 0},
		},
	}
}

// servingDefaults is where a release's own copy of the type keeps what the
// Component says: a health path, and how soon it starts again.
var servingDefaults = []string{"environmentConfigs", "openAPIV3Schema", "properties", servingProperty, "properties"}

// withServing is a component type's spec with what comp says as its
// defaults. Without any it's typeSpec, byte for byte, so no release changes.
func withServing(typeSpec json.RawMessage, comp resource.ComponentSpec) (json.RawMessage, error) {
	set := map[string]any{}
	if comp.HealthPath != "" {
		set["path"] = comp.HealthPath
	}
	if comp.Recovery == resource.RecoveryFast {
		set["awayAfter"] = int(resource.RecoveryFastAfter.Seconds())
	}
	if len(set) == 0 {
		return typeSpec, nil
	}
	var spec map[string]any
	if err := json.Unmarshal(typeSpec, &spec); err != nil {
		return nil, err
	}
	props := object(spec, servingDefaults...)
	for name, v := range set {
		// A type from before the property asks nothing yet.
		if p, ok := props[name].(map[string]any); ok {
			p["default"] = v
		}
	}
	return json.Marshal(spec)
}

// object is the object at path inside o, nil when there's none.
func object(o map[string]any, path ...string) map[string]any {
	for _, k := range path {
		o, _ = o[k].(map[string]any)
	}
	return o
}

// servingOf is the serving property's own properties in a release's copy of
// the type.
func servingOf(release kubernetes.Object) map[string]any {
	var s struct {
		ComponentType struct {
			Spec map[string]any `json:"spec"`
		} `json:"componentType"`
	}
	if json.Unmarshal(release.Spec, &s) != nil {
		return nil
	}
	return object(s.ComponentType.Spec, servingDefaults...)
}

// healthPath is the path in a release's own copy of the type.
func healthPath(release kubernetes.Object) string {
	path, _ := object(servingOf(release), "path")["default"].(string)
	return path
}

// awayAfter is its wait on a machine that's gone, 0 for the cluster's.
func awayAfter(release kubernetes.Object) float64 {
	s, _ := object(servingOf(release), "awayAfter")["default"].(float64)
	return s
}

// servingPort is the port that must answer before a copy counts: the first
// open one; with a health path, any; else 0. The platform makes every app
// name a port, so one that only works in the background has one where
// nothing listens, and would never be ready.
func servingPort(release kubernetes.Object) int32 {
	if open := openPorts(release); len(open) > 0 {
		return open[0]
	}
	if healthPath(release) == "" {
		return 0
	}
	var s releaseSpec
	if json.Unmarshal(release.Spec, &s) != nil {
		return 0
	}
	for _, name := range slices.Sorted(maps.Keys(s.Workload.Endpoints)) {
		return s.Workload.Endpoints[name].Port
	}
	return 0
}

// addServing puts the serving property in spec, d's binding to release: all
// of it when d has never run or is restarted by this change, else what the
// binding has already, so a new version of Serendip that adds to it restarts
// nothing.
func (p *Provider) addServing(ctx context.Context, d resource.Deployment, name string, spec *bindingSpec, release kubernetes.Object) error {
	if !releaseHasProperty(release, servingProperty) {
		p.noteServing(d.Metadata.ID, false)
		return nil
	}
	serving := map[string]any{"stopAfter": stopAfter}
	if port := servingPort(release); port > 0 {
		serving["port"] = port
	}
	if servingOf(release)["spread"] != nil {
		serving["spread"] = true
	}
	p.mu.Lock()
	all := p.serving[d.Metadata.ID]
	p.mu.Unlock()
	if !all {
		// The same binding and the same answer as last time cost no read.
		key := fmt.Sprintf("%s\n%s", mustJSON(*spec), mustJSON(serving))
		p.mu.Lock()
		was, known := p.keptServing[d.Metadata.ID]
		p.mu.Unlock()
		have, keep := was.have, true
		if !known || was.key != key {
			var err error
			if have, keep, err = p.keepsServing(ctx, name, *spec, release); err != nil {
				return err
			}
		}
		if keep && !reflect.DeepEqual(asJSON(have), asJSON(serving)) {
			p.noteServing(d.Metadata.ID, false)
			uid := ""
			if was.key == key {
				uid = was.uid
			}
			p.keepServing(d.Metadata.ID, kept{key, have, uid})
			if have == nil {
				return nil
			}
			serving = have
		} else {
			p.noteServing(d.Metadata.ID, true)
		}
	}
	if spec.ComponentTypeEnvironmentConfigs == nil {
		spec.ComponentTypeEnvironmentConfigs = map[string]any{}
	}
	spec.ComponentTypeEnvironmentConfigs[servingProperty] = serving
	return nil
}

// kept is what a binding keeps of the property, for the spec and the property
// in key.
type kept struct {
	key  string
	have map[string]any
	// uid is the binding's.
	uid string
}

// sameBinding gives all of the property to an app whose binding was deleted
// and made again: it started anew, so nothing is spared by keeping less.
func (p *Provider) sameBinding(id, uid string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k, ok := p.keptServing[id]
	if !ok {
		return
	}
	if k.uid != "" && k.uid != uid {
		delete(p.keptServing, id)
		if p.serving == nil {
			p.serving = map[string]bool{}
		}
		p.serving[id] = true
		return
	}
	k.uid = uid
	p.keptServing[id] = k
}

func (p *Provider) keepServing(id string, k kept) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.keptServing == nil {
		p.keptServing = map[string]kept{}
	}
	p.keptServing[id] = k
}

// noteServing keeps whether the binding has all of the property, so an app
// that has it costs no read.
func (p *Provider) noteServing(id string, all bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.keptServing, id)
	if !all {
		delete(p.serving, id)
		return
	}
	if p.serving == nil {
		p.serving = map[string]bool{}
	}
	p.serving[id] = true
}

// keepsServing reads the binding there is now. keep says that nothing in
// want restarts the app, so it must stay with what it has of the property:
// have, nil for none.
func (p *Provider) keepsServing(ctx context.Context, name string, want bindingSpec, release kubernetes.Object) (have map[string]any, keep bool, _ error) {
	obj, err := p.client.Get(ctx, namespacedPath("releasebindings")+"/"+name)
	if errors.Is(err, kubernetes.ErrNotFound) {
		return nil, false, nil // its first deploy
	}
	if err != nil {
		return nil, false, fmt.Errorf("get the binding %s: %w", name, err)
	}
	if len(obj.Spec) == 0 {
		return nil, false, nil // nothing runs by it
	}
	var was bindingSpec
	if err := json.Unmarshal(obj.Spec, &was); err != nil {
		return nil, false, fmt.Errorf("decode the binding %s: %w", name, err)
	}
	have, _ = was.ComponentTypeEnvironmentConfigs[servingProperty].(map[string]any)
	if restarts(was, want) {
		return nil, false, nil
	}
	if was.ReleaseName == want.ReleaseName {
		return have, true, nil
	}
	// Another release. A new version of Serendip makes one too, with nothing
	// in it that restarts the app: that must stay so.
	old, err := p.client.Get(ctx, namespacedPath("componentreleases")+"/"+was.ReleaseName)
	if errors.Is(err, kubernetes.ErrNotFound) {
		return have, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("get release %s: %w", was.ReleaseName, err)
	}
	return have, sameWorkload(old, release) && healthPath(old) == healthPath(release) && awayAfter(old) == awayAfter(release), nil
}

// restarts reports whether going from have to want changes the pods, as far
// as the bindings say. How many copies there are doesn't, and the serving
// property is what's being decided.
func restarts(have, want bindingSpec) bool {
	plain := func(b bindingSpec) any {
		config := maps.Clone(b.ComponentTypeEnvironmentConfigs)
		delete(config, "replicas")
		delete(config, servingProperty)
		if len(config) == 0 {
			config = nil
		}
		return asJSON(map[string]any{"config": config, "traits": b.TraitEnvironmentConfigs, "overrides": b.WorkloadOverrides})
	}
	return !reflect.DeepEqual(plain(have), plain(want))
}

func sameWorkload(a, b kubernetes.Object) bool {
	workload := func(o kubernetes.Object) any {
		var s struct {
			Workload any `json:"workload"`
		}
		if json.Unmarshal(o.Spec, &s) != nil {
			return nil
		}
		return s.Workload
	}
	return reflect.DeepEqual(workload(a), workload(b))
}

// asJSON is v as it reads back from the API, for comparing.
func asJSON(v any) any {
	var out any
	_ = json.Unmarshal(mustJSON(v), &out)
	return out
}
