// Package kgateway implements the Gateway capability on kgateway (ADR
// 0011): one shared external Gateway, exposed on a fixed NodePort, that
// other providers attach routes to.
package kgateway

import (
	"context"
	"fmt"

	"github.com/serendip-infra/serendip-infra/providers/internal/gatewayapi"
	"github.com/serendip-infra/serendip-infra/providers/internal/helm"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// Version must stay within a range that supports gatewayapi.Version (ADR
// 0011: kgateway 2.4.x supports Gateway API 1.4-1.6). Bump both together.
const (
	Version   = "v2.4.6"
	Namespace = "kgateway-system"

	crdsChart = "oci://cr.kgateway.dev/kgateway-dev/charts/kgateway-crds"
	chart     = "oci://cr.kgateway.dev/kgateway-dev/charts/kgateway"
)

// Deployer installs the Gateway API definitions kgateway needs, then
// kgateway's own CRDs chart and controller chart.
type Deployer struct {
	run        helm.Runner
	client     *kubernetes.Client
	ensureCRDs func(ctx context.Context, client *kubernetes.Client) error
}

// NewDeployer fails fast if `helm` isn't on $PATH.
func NewDeployer(client *kubernetes.Client, kubeconfigPath string) (*Deployer, error) {
	if err := helm.CheckAvailable(); err != nil {
		return nil, fmt.Errorf("kgateway: %w", err)
	}
	return &Deployer{run: helm.WithKubeconfig(helm.Run, kubeconfigPath), client: client, ensureCRDs: gatewayapi.EnsureCRDs}, nil
}

// Ensure is idempotent: helm upgrade --install is a no-op for an
// already-installed release at the same version. Experimental Gateway API
// features are switched off because only standard-channel CRDs are
// installed (ADR 0011).
func (d *Deployer) Ensure(ctx context.Context) error {
	if err := d.ensureCRDs(ctx, d.client); err != nil {
		return fmt.Errorf("kgateway: %w", err)
	}
	if err := helm.Install(ctx, d.run, "kgateway-crds", Namespace, "5m",
		"upgrade", "--install", "kgateway-crds", crdsChart,
		"--version", Version,
		"--namespace", Namespace, "--create-namespace",
		"--wait", "--timeout", "5m",
	); err != nil {
		return fmt.Errorf("kgateway: install crds: %w", err)
	}
	if err := helm.Install(ctx, d.run, "kgateway", Namespace, "5m", controllerArgs()...); err != nil {
		return fmt.Errorf("kgateway: install controller: %w", err)
	}
	return nil
}

// controllerArgs install the controller beside the gateway, on the primary:
// with the controller on a machine that dies, nobody tells the gateway which
// copies are gone (spec 041 plan decision 12). Its requests are what it uses
// on edge-1 (49 MiB, 2 m; 2026-12-31).
func controllerArgs() []string {
	args := []string{
		"upgrade", "--install", "kgateway", chart,
		"--version", Version,
		"--namespace", Namespace, "--create-namespace",
		"--set", "controller.extraEnv.KGW_ENABLE_EXPERIMENTAL_GATEWAY_API_FEATURES=false",
		// The gateway's own namespace may hold one policy for every app's
		// Service, whichever namespace it's in (deadcopies.go).
		"--set", "controller.extraEnv.KGW_GLOBAL_POLICY_NAMESPACE=" + Namespace,
		"--wait", "--timeout", "5m",
	}
	args = append(args, helm.SetJSON("affinity", kubernetes.OnPrimary())...)
	args = append(args, helm.SetJSON("tolerations", kubernetes.ToleratesControlPlane())...)
	return append(args, helm.SetJSON("resources", helm.Requests("10m", "64Mi"))...)
}
