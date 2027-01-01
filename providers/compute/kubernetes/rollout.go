package kubernetes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	kube "github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// Replacing an app's copies one by one (spec 041 plan decision 4), as
// `kubectl rollout restart` does: a new mark in the pods' template, and the
// Deployment does the rest. With the mark there was before, the template is
// the old one again, and Kubernetes goes back to the copies it has.

// annotationRestartedAt is kubectl's own, so a restart by hand and one of
// Serendip's replace each other.
const annotationRestartedAt = "kubectl.kubernetes.io/restartedAt"

const (
	holdOneStep = "it can't be replaced one copy at a time: it goes to its pool when it next starts"
	holdNoCheck = "nothing says when a new copy of it answers: it goes to its pool when it next starts. Open a port, or give it a health path, and it can go back by itself"
	holdOld     = "it was deployed before apps could move without an interruption: it goes back at its next deploy"
)

func appPath(namespace, app string) string {
	return "/apis/apps/v1/namespaces/" + url.PathEscape(namespace) + "/deployments/" + url.PathEscape(app)
}

// Rollout reads the Deployment.
func (p *Provider) Rollout(ctx context.Context, namespace, app string) (reconcile.AppRollout, error) {
	o, err := p.client.Get(ctx, appPath(namespace, app))
	if errors.Is(err, kube.ErrNotFound) {
		return reconcile.AppRollout{}, fmt.Errorf("%w: %s/%s", reconcile.ErrNotInCluster, namespace, app)
	}
	if err != nil {
		return reconcile.AppRollout{}, fmt.Errorf("get deployment %s/%s: %w", namespace, app, err)
	}
	var spec struct {
		Replicas *int32 `json:"replicas"`
		Paused   bool   `json:"paused"`
		Strategy struct {
			Type          string `json:"type"`
			RollingUpdate struct {
				MaxUnavailable any `json:"maxUnavailable"`
			} `json:"rollingUpdate"`
		} `json:"strategy"`
		Template struct {
			Metadata kube.ObjectMeta `json:"metadata"`
			Spec     struct {
				Containers []struct {
					ReadinessProbe map[string]any `json:"readinessProbe"`
					Lifecycle      *struct {
						PreStop map[string]any `json:"preStop"`
					} `json:"lifecycle"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"template"`
	}
	var st struct {
		ObservedGeneration int64 `json:"observedGeneration"`
		Replicas           int32 `json:"replicas"`
		UpdatedReplicas    int32 `json:"updatedReplicas"`
		AvailableReplicas  int32 `json:"availableReplicas"`
	}
	if err := errors.Join(decode(o.Spec, &spec), decode(o.Status, &st)); err != nil {
		return reconcile.AppRollout{}, fmt.Errorf("decode deployment %s/%s: %w", namespace, app, err)
	}
	want := int32(1)
	if spec.Replicas != nil {
		want = *spec.Replicas
	}
	version, err := templateVersion(o)
	if err != nil {
		return reconcile.AppRollout{}, fmt.Errorf("decode deployment %s/%s: %w", namespace, app, err)
	}
	out := reconcile.AppRollout{Marker: spec.Template.Metadata.Annotations[annotationRestartedAt], Version: version, Updated: st.UpdatedReplicas,
		Done: st.ObservedGeneration >= o.Metadata.Generation && st.UpdatedReplicas >= want && st.Replicas == st.UpdatedReplicas && st.AvailableReplicas >= st.UpdatedReplicas}
	switch {
	case spec.Paused || want == 0 || spec.Strategy.Type != "RollingUpdate" || !noneFewer(spec.Strategy.RollingUpdate.MaxUnavailable, want):
		out.Hold, out.OneStep = holdOneStep, true
	default:
		// The app's own container has both; one beside it needs neither.
		out.Hold = holdOld
		for _, c := range spec.Template.Spec.Containers {
			switch {
			case c.Lifecycle == nil || len(c.Lifecycle.PreStop) == 0:
			case len(c.ReadinessProbe) == 0:
				out.Hold = holdNoCheck
			default:
				out.Hold = ""
				return out, nil
			}
		}
	}
	return out, nil
}

// templateVersion stands for the pods' template without the mark: not for
// how many copies there are, nor how they're replaced.
func templateVersion(o kube.Object) (string, error) {
	var spec struct {
		Template map[string]any `json:"template"`
	}
	if err := decode(o.Spec, &spec); err != nil {
		return "", err
	}
	if m, ok := spec.Template["metadata"].(map[string]any); ok {
		if a, ok := m["annotations"].(map[string]any); ok {
			delete(a, annotationRestartedAt)
			if len(a) == 0 {
				delete(m, "annotations")
			}
		}
	}
	raw, err := json.Marshal(spec.Template)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))[:16], nil
}

// noneFewer reports whether no copy stops before its new one is there.
// Kubernetes rounds a percentage down.
func noneFewer(maxUnavailable any, copies int32) bool {
	switch v := maxUnavailable.(type) {
	case float64:
		return v == 0
	case string:
		n, err := strconv.Atoi(strings.TrimSuffix(v, "%"))
		return err == nil && strings.HasSuffix(v, "%") && int64(n)*int64(copies) < 100
	}
	return false
}

// Restart writes the mark, and only that.
func (p *Provider) Restart(ctx context.Context, namespace, app, marker string) (string, error) {
	var mark any // null takes it away
	if marker != "" {
		mark = marker
	}
	o, err := p.client.Patch(ctx, appPath(namespace, app), map[string]any{"spec": map[string]any{"template": map[string]any{
		"metadata": map[string]any{"annotations": map[string]any{annotationRestartedAt: mark}}}}})
	if errors.Is(err, kube.ErrNotFound) {
		return "", fmt.Errorf("%w: %s/%s", reconcile.ErrNotInCluster, namespace, app)
	}
	if err != nil {
		return "", fmt.Errorf("restart %s/%s: %w", namespace, app, err)
	}
	return templateVersion(o)
}

// appOf is the Deployment a pod is a copy of: its ReplicaSet's name, less
// the hash Kubernetes adds.
func appOf(m kube.ObjectMeta) string {
	c, hash := controller(m), m.Labels["pod-template-hash"]
	if c.Kind != "ReplicaSet" || hash == "" {
		return ""
	}
	app, ok := strings.CutSuffix(c.Name, "-"+hash)
	if !ok {
		return ""
	}
	return app
}
