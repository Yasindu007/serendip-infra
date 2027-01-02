package kubernetes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
)

// The pod rules of the namespaces that were there before them (ADR 0040):
// each is checked first, and only enforced when what's in it passes.

// PodRules reads every namespace outside the platform's.
func (p *Provider) PodRules(ctx context.Context) ([]reconcile.PlacePodRules, error) {
	all, err := p.client.List(ctx, "/api/v1/namespaces")
	if err != nil {
		return nil, fmt.Errorf("list namespaces: %w", err)
	}
	var out []reconcile.PlacePodRules
	for _, ns := range all {
		name := ns.Metadata.Name
		if p.platformPlace(name) || ns.Metadata.DeletionTimestamp != "" {
			continue
		}
		v := reconcile.PlacePodRules{Name: name}
		switch ns.Metadata.Labels[labelEnforce] {
		case levelRestricted:
			v.Enforced, v.Restricted = true, true
		case levelBaseline:
			v.Enforced = true
		default:
			if v.Problems, err = p.wouldFail(ctx, name, levelBaseline); err != nil {
				return nil, err
			}
			if len(v.Problems) == 0 {
				// What isn't running now isn't in the API server's answer.
				if v.Problems, err = p.restingProblems(ctx, name); err != nil {
					return nil, err
				}
			}
		}
		if !v.Restricted && len(v.Problems) == 0 {
			tight, err := p.wouldFail(ctx, name, levelRestricted)
			if err != nil {
				return nil, err
			}
			v.Restricted = len(tight) == 0
		}
		out = append(out, v)
	}
	slices.SortFunc(out, func(a, b reconcile.PlacePodRules) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func enforce(level string) map[string]any {
	return map[string]any{"metadata": map[string]any{"labels": map[string]string{labelEnforce: level}}}
}

// wouldFail asks the API server which running pods wouldn't pass level. It
// changes nothing.
func (p *Provider) wouldFail(ctx context.Context, name, level string) ([]string, error) {
	warnings, err := p.client.PatchDryRun(ctx, "/api/v1/namespaces/"+url.PathEscape(name), enforce(level))
	if err != nil && !gone(err) {
		return nil, fmt.Errorf("check namespace %s against the pod rules: %w", name, err)
	}
	// Its first warning only announces the others.
	return slices.DeleteFunc(warnings, func(w string) bool { return strings.HasPrefix(w, "existing pods in namespace") && len(warnings) > 1 }), nil
}

// EnforcePodRules puts the baseline level on a namespace.
func (p *Provider) EnforcePodRules(ctx context.Context, name string) error {
	if p.platformPlace(name) {
		return fmt.Errorf("compute: %s is the platform's own", name)
	}
	if _, err := p.client.Patch(ctx, "/api/v1/namespaces/"+url.PathEscape(name), enforce(levelBaseline)); err != nil && !gone(err) {
		return notAllowed(fmt.Errorf("put the pod rules on namespace %s: %w", name, err))
	}
	return nil
}

type securedPod struct {
	HostNetwork bool `json:"hostNetwork"`
	HostPID     bool `json:"hostPID"`
	HostIPC     bool `json:"hostIPC"`
	Volumes     []struct {
		HostPath *struct{} `json:"hostPath"`
	} `json:"volumes"`
	SecurityContext *podSecurity       `json:"securityContext"`
	Containers      []securedContainer `json:"containers"`
	InitContainers  []securedContainer `json:"initContainers"`
}

type podSecurity struct {
	Privileged   bool   `json:"privileged"`
	ProcMount    string `json:"procMount"`
	Capabilities struct {
		Add []string `json:"add"`
	} `json:"capabilities"`
	SeccompProfile struct {
		Type string `json:"type"`
	} `json:"seccompProfile"`
	AppArmorProfile struct {
		Type string `json:"type"`
	} `json:"appArmorProfile"`
	SELinuxOptions struct {
		Type string `json:"type"`
		User string `json:"user"`
		Role string `json:"role"`
	} `json:"seLinuxOptions"`
	Sysctls []struct {
		Name string `json:"name"`
	} `json:"sysctls"`
	WindowsOptions struct {
		HostProcess bool `json:"hostProcess"`
	} `json:"windowsOptions"`
}

type securedContainer struct {
	Ports []struct {
		HostPort int `json:"hostPort"`
	} `json:"ports"`
	SecurityContext *podSecurity `json:"securityContext"`
}

var (
	baselineCapabilities = []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD", "NET_BIND_SERVICE",
		"SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}
	seLinuxTypes = []string{"", "container_t", "container_init_t", "container_kvm_t", "container_engine_t"}
)

// failsBaseline is Kubernetes' baseline level, for templates whose pods
// aren't running. When in doubt it fails, and the namespace is left alone:
// a sysctl always does, though Kubernetes lets some through.
func (s securedPod) failsBaseline() bool {
	if s.HostNetwork || s.HostPID || s.HostIPC {
		return true
	}
	for _, v := range s.Volumes {
		if v.HostPath != nil {
			return true
		}
	}
	bad := func(c *podSecurity) bool {
		if c == nil {
			return false
		}
		return c.Privileged || len(c.Sysctls) > 0 || c.ProcMount != "" && c.ProcMount != "Default" || c.WindowsOptions.HostProcess ||
			c.SeccompProfile.Type == "Unconfined" || c.AppArmorProfile.Type == "Unconfined" ||
			c.SELinuxOptions.User != "" || c.SELinuxOptions.Role != "" || !slices.Contains(seLinuxTypes, c.SELinuxOptions.Type) ||
			slices.ContainsFunc(c.Capabilities.Add, func(k string) bool { return !slices.Contains(baselineCapabilities, k) })
	}
	if bad(s.SecurityContext) {
		return true
	}
	for _, c := range slices.Concat(s.Containers, s.InitContainers) {
		if bad(c.SecurityContext) {
			return true
		}
		for _, port := range c.Ports {
			if port.HostPort != 0 {
				return true
			}
		}
	}
	return false
}

// restingProblems looks at the templates of a namespace's workloads.
func (p *Provider) restingProblems(ctx context.Context, name string) ([]string, error) {
	type template struct {
		Spec securedPod `json:"spec"`
	}
	var out []string
	for _, k := range []struct{ kind, path string }{
		{"Deployment", "/apis/apps/v1/namespaces/%s/deployments"}, {"StatefulSet", "/apis/apps/v1/namespaces/%s/statefulsets"},
		{"DaemonSet", "/apis/apps/v1/namespaces/%s/daemonsets"}, {"CronJob", "/apis/batch/v1/namespaces/%s/cronjobs"},
	} {
		objects, err := p.client.List(ctx, fmt.Sprintf(k.path, url.PathEscape(name)))
		if err != nil {
			return nil, fmt.Errorf("list %ss of %s: %w", k.kind, name, err)
		}
		for _, o := range objects {
			var spec struct {
				Template    template `json:"template"`
				JobTemplate struct {
					Spec struct {
						Template template `json:"template"`
					} `json:"spec"`
				} `json:"jobTemplate"`
			}
			if err := json.Unmarshal(o.Spec, &spec); err != nil {
				return nil, fmt.Errorf("decode %s %s: %w", k.kind, o.Metadata.Name, err)
			}
			if spec.Template.Spec.failsBaseline() || spec.JobTemplate.Spec.Template.Spec.failsBaseline() {
				out = append(out, k.kind+" "+o.Metadata.Name)
			}
		}
	}
	return out, nil
}

// Environment implements clusteraccess.Gate: the platform's own label says
// whose apps are in a namespace.
func (p *Provider) Environment(ctx context.Context, place string) (string, error) {
	ns, err := p.client.Get(ctx, "/api/v1/namespaces/"+url.PathEscape(place))
	if gone(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read namespace %s: %w", place, err)
	}
	return ns.Metadata.Labels[p.cfg.EnvironmentLabel], nil
}
