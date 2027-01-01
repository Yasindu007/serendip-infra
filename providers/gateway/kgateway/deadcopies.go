package kgateway

import (
	"context"

	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// Going around a copy whose machine died (spec 041 plan decision 12). The
// cluster takes most of a minute to say that a machine is gone, and until
// then the gateway goes on sending its share there.
//
// Never twice: a request is tried again only when no connection was made, so
// no app can have seen it. Every other condition (a reset, a gateway error, a
// timeout) can come after the app did what it was asked, whatever the method.
const (
	policiesPath        = "/apis/gateway.kgateway.dev/v1alpha1/namespaces/" + Namespace + "/trafficpolicies"
	backendPoliciesPath = "/apis/gateway.kgateway.dev/v1alpha1/namespaces/" + Namespace + "/backendconfigpolicies"

	retryOnlyOn = "connect-failure"
	// connectTimeout: machines are on one network. Envoy's own is 5 s, as
	// long as many callers wait.
	connectTimeout = "1s"
	// retries after the first try. Each picks a copy afresh, so it may be
	// the dead one again: of two copies, 9 tries miss the good one once in
	// 512. Measured with a machine cut off for 55 s: 59 of 1,300 requests
	// failed with 3, 13 with 6, and with 8 only the 8 that were sent already.
	retries = 8
	// maxRetries is how many requests to one app may be trying again at
	// once. Envoy's own 3 turned most of them away (measured on kind).
	maxRetries = 1024
)

// A copy that fails again and again isn't left out: kgateway can only count
// that together with an app's own answers from 500, and an app with a fault
// of its own lost half its copies to it (spec 041 T006).

func desiredRetries() map[string]any {
	return map[string]any{
		"targetRefs": []any{map[string]any{"group": "gateway.networking.k8s.io", "kind": "Gateway", "name": GatewayName}},
		"retry":      map[string]any{"attempts": retries, "retryOn": []any{retryOnlyOn}},
	}
}

// desiredBackends is for the Service of every app, by its label.
func desiredBackends() map[string]any {
	return map[string]any{
		"targetSelectors": []any{map[string]any{"group": "", "kind": "Service", "matchLabels": map[string]any{kubernetes.LabelApp: kubernetes.LabelYes}}},
		"connectTimeout":  connectTimeout,
		"circuitBreakers": map[string]any{"maxRetries": maxRetries},
	}
}

func (p *Provider) goAroundDeadCopies(ctx context.Context) error {
	if err := applyObject(ctx, p.client, policiesPath, "TrafficPolicy", "gateway.kgateway.dev/v1alpha1", desiredRetries()); err != nil {
		return err
	}
	return applyObject(ctx, p.client, backendPoliciesPath, "BackendConfigPolicy", "gateway.kgateway.dev/v1alpha1", desiredBackends())
}
