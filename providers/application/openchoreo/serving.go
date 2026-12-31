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
// Both are in the pod's template, so adding them restarts an app. They're
// given at its first deploy, or with a change that restarts it anyway, and
// never by themselves.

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
	containerLifecycle = `${` + servingConfig + `.stopAfter > 0 && !(` + volOn + `) ? dyn({"preStop": {"sleep": {"seconds": ` + servingConfig + `.stopAfter}}}) : oc_omit()}`
)

func servingPropertySchema() map[string]any {
	return map[string]any{
		"type":    "object",
		"default": map[string]any{},
		"properties": map[string]any{
			"port":      map[string]any{"type": "integer", "default": 0},
			"stopAfter": map[string]any{"type": "integer", "default": 0},
			"path":      map[string]any{"type": "string", "default": ""},
		},
	}
}

// withHealthPath is a component type's spec with path as what its apps are
// asked. Without a path it's typeSpec, byte for byte, so no release changes.
func withHealthPath(typeSpec json.RawMessage, path string) (json.RawMessage, error) {
	if path == "" {
		return typeSpec, nil
	}
	var spec map[string]any
	if err := json.Unmarshal(typeSpec, &spec); err != nil {
		return nil, err
	}
	at := spec
	for _, k := range []string{"environmentConfigs", "openAPIV3Schema", "properties", servingProperty, "properties", "path"} {
		next, ok := at[k].(map[string]any)
		if !ok {
			return typeSpec, nil // a type from before this: it asks nothing yet
		}
		at = next
	}
	at["default"] = path
	return json.Marshal(spec)
}

// healthPath is the path in a release's own copy of the type.
func healthPath(release kubernetes.Object) string {
	var s struct {
		ComponentType struct {
			Spec struct {
				EnvironmentConfigs struct {
					OpenAPIV3Schema struct {
						Properties struct {
							Serving struct {
								Properties struct {
									Path struct {
										Default string `json:"default"`
									} `json:"path"`
								} `json:"properties"`
							} `json:"serendipServing"`
						} `json:"properties"`
					} `json:"openAPIV3Schema"`
				} `json:"environmentConfigs"`
			} `json:"spec"`
		} `json:"componentType"`
	}
	if json.Unmarshal(release.Spec, &s) != nil {
		return ""
	}
	return s.ComponentType.Spec.EnvironmentConfigs.OpenAPIV3Schema.Properties.Serving.Properties.Path.Default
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

// addServing puts the serving property in spec, d's binding to release,
// when d has it already, has never run, or is restarted by this change.
func (p *Provider) addServing(ctx context.Context, d resource.Deployment, name string, spec *bindingSpec, release kubernetes.Object) error {
	if !releaseHasProperty(release, servingProperty) {
		p.noteServing(d.Metadata.ID, false)
		return nil
	}
	p.mu.Lock()
	on := p.serving[d.Metadata.ID]
	p.mu.Unlock()
	if !on {
		var err error
		if on, err = p.mayServe(ctx, name, *spec, release); err != nil {
			return err
		}
	}
	if !on {
		return nil
	}
	if spec.ComponentTypeEnvironmentConfigs == nil {
		spec.ComponentTypeEnvironmentConfigs = map[string]any{}
	}
	serving := map[string]any{"stopAfter": stopAfter}
	if port := servingPort(release); port > 0 {
		serving["port"] = port
	}
	spec.ComponentTypeEnvironmentConfigs[servingProperty] = serving
	return nil
}

// noteServing keeps whether the binding has the property, so an app that
// has it costs no read.
func (p *Provider) noteServing(id string, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !on {
		delete(p.serving, id)
		return
	}
	if p.serving == nil {
		p.serving = map[string]bool{}
	}
	p.serving[id] = true
}

// mayServe reads the binding there is now, and says whether want may have
// the property.
func (p *Provider) mayServe(ctx context.Context, name string, want bindingSpec, release kubernetes.Object) (bool, error) {
	obj, err := p.client.Get(ctx, namespacedPath("releasebindings")+"/"+name)
	if errors.Is(err, kubernetes.ErrNotFound) {
		return true, nil // its first deploy
	}
	if err != nil {
		return false, fmt.Errorf("get the binding %s: %w", name, err)
	}
	var have bindingSpec
	if len(obj.Spec) == 0 {
		return true, nil // nothing runs by it
	}
	if err := json.Unmarshal(obj.Spec, &have); err != nil {
		return false, fmt.Errorf("decode the binding %s: %w", name, err)
	}
	if _, ok := have.ComponentTypeEnvironmentConfigs[servingProperty]; ok {
		return true, nil
	}
	if restarts(have, want) {
		return true, nil
	}
	if have.ReleaseName == want.ReleaseName {
		return false, nil
	}
	// Another release. A new version of Serendip makes one too, with nothing
	// in it that restarts the app: that must stay so.
	old, err := p.client.Get(ctx, namespacedPath("componentreleases")+"/"+have.ReleaseName)
	if errors.Is(err, kubernetes.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get release %s: %w", have.ReleaseName, err)
	}
	return !sameWorkload(old, release) || healthPath(old) != healthPath(release), nil
}

// restarts reports whether going from have to want changes the pods, as far
// as the bindings say. How many copies there are doesn't.
func restarts(have, want bindingSpec) bool {
	plain := func(b bindingSpec) any {
		config := maps.Clone(b.ComponentTypeEnvironmentConfigs)
		delete(config, "replicas")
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
