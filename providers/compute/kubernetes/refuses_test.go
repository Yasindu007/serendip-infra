package kubernetes

import "testing"

func TestRefuses(t *testing.T) {
	for name, tt := range map[string]struct {
		taints []taint
		want   string
	}{
		"none":                 {nil, ""},
		"Serendip's pool":      {[]taint{{Key: "serendip.dev/pool", Value: "apps", Effect: "NoSchedule"}}, ""},
		"the control plane's":  {[]taint{{Key: "node-role.kubernetes.io/control-plane", Effect: "NoSchedule"}}, ""},
		"off, and cordoned":    {[]taint{{Key: "node.kubernetes.io/unreachable", Effect: "NoExecute"}, {Key: "node.kubernetes.io/unschedulable", Effect: "NoSchedule"}}, ""},
		"only a preference":    {[]taint{{Key: "a", Effect: "PreferNoSchedule"}}, ""},
		"somebody's":           {[]taint{{Key: "serendip.dev/pool", Value: "apps", Effect: "NoSchedule"}, {Key: "gpu", Value: "yes", Effect: "NoSchedule"}}, "gpu=yes"},
		"its disk is full":     {[]taint{{Key: "node.kubernetes.io/disk-pressure", Effect: "NoSchedule"}}, "node.kubernetes.io/disk-pressure"},
		"somebody's, for good": {[]taint{{Key: "x", Effect: "NoExecute"}}, "x"},
	} {
		if got := refuses(tt.taints); got != tt.want {
			t.Errorf("%s: %q, want %q", name, got, tt.want)
		}
	}
}
