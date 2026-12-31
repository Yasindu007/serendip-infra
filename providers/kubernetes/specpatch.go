package kubernetes

import (
	"encoding/json"
	"reflect"
)

// SpecPatch is the JSON merge patch that makes got equal want, or nil when
// it is already. A server-side apply wouldn't do: it leaves what somebody
// else added, such as a selector that lets most objects through.
func SpecPatch(got, want json.RawMessage) (map[string]any, error) {
	var g, w map[string]any
	if len(got) > 0 {
		if err := json.Unmarshal(got, &g); err != nil {
			return nil, err
		}
	}
	if err := json.Unmarshal(want, &w); err != nil {
		return nil, err
	}
	patch := mergePatch(g, w)
	if len(patch) == 0 {
		return nil, nil
	}
	return patch, nil
}

func mergePatch(got, want map[string]any) map[string]any {
	patch := map[string]any{}
	for k := range got {
		if _, keep := want[k]; !keep {
			patch[k] = nil
		}
	}
	for k, w := range want {
		g, there := got[k]
		if there && reflect.DeepEqual(g, w) {
			continue
		}
		gm, gok := g.(map[string]any)
		wm, wok := w.(map[string]any)
		if gok && wok {
			patch[k] = mergePatch(gm, wm)
			continue
		}
		patch[k] = w
	}
	return patch
}
