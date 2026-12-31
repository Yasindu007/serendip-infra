// Command platform puts the gateway and the application platform on T001's throwaway cluster with Serendip's own
// installers, and runs the trial's app through Serendip's provider.
//
//	go run ./specs/041-node-pools-and-cluster-access/testdata/trials/platform <kubeconfig> install|type|app <copies>
//
// type adds what decisions 5 and 6 need to the component type: a readiness check, a wait before stopping, spreading.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/providers/application/openchoreo"
	"github.com/serendip-infra/serendip-infra/providers/gateway/kgateway"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

const nodePort = 31480
const typePath = "/apis/openchoreo.dev/v1alpha1/clustercomponenttypes"

func must[T any](v T, err error) T {
	if err != nil {
		log.Fatal(err)
	}
	return v
}

func main() {
	if len(os.Args) < 3 || !strings.HasSuffix(os.Args[1], "k.yaml") {
		log.Fatal("platform <the throwaway cluster's k.yaml> install|type|app")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	client := must(kubernetes.NewClient(must(kubernetes.LoadConfig(os.Args[1]))))
	// Only ever the throwaway cluster.
	if _, err := client.Get(ctx, "/api/v1/nodes/k3d-t041-server-0"); err != nil {
		log.Fatalf("not the throwaway cluster: %v", err)
	}
	ep := reconcile.GatewayEndpoint{Name: kgateway.GatewayName, Namespace: kgateway.Namespace, Host: "localhost", Port: nodePort}
	at := time.Now()
	step := func(what string, err error) {
		if err != nil {
			log.Fatalf("%s: %v", what, err)
		}
		log.Printf("%s, %s", what, time.Since(at).Round(time.Second))
	}
	switch os.Args[2] {
	case "install":
		step("gateway", must(kgateway.NewDeployer(client, os.Args[1])).Ensure(ctx))
		step("application platform", must(openchoreo.NewDeployer(client, os.Args[1])).Ensure(ctx))
		gw := kgateway.NewProvider(client, "localhost", nodePort, openchoreo.GatewayProxyLabels())
		for {
			_, ok, _, msg, err := gw.EnsureGateway(ctx)
			if err == nil && ok {
				break
			}
			if ctx.Err() != nil {
				log.Fatal(msg, err)
			}
			time.Sleep(3 * time.Second)
		}
		step("shared gateway", nil)
		step("data plane", openchoreo.NewDataPlane(client).Ensure(ctx, ep))
		step("defaults", openchoreo.EnsurePlatformDefaults(ctx, client))
	case "type":
		obj := must(client.Get(ctx, typePath+"/serendip-service"))
		var spec map[string]any
		must(0, json.Unmarshal(obj.Spec, &spec))
		for _, r := range spec["resources"].([]any) {
			r := r.(map[string]any)
			if r["id"] != "deployment" {
				continue
			}
			pod := r["template"].(map[string]any)["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
			c := pod["containers"].([]any)[0].(map[string]any)
			c["readinessProbe"] = map[string]any{"periodSeconds": 2,
				"tcpSocket": map[string]any{"port": "${workload.endpoints.transformList(name, ep, ep.port)[0]}"}}
			c["lifecycle"] = map[string]any{"preStop": map[string]any{"sleep": map[string]any{"seconds": 5}}}
			pod["topologySpreadConstraints"] = []any{map[string]any{"maxSkew": 1, "topologyKey": "kubernetes.io/hostname",
				"whenUnsatisfiable": "ScheduleAnyway", "matchLabelKeys": []string{"pod-template-hash"},
				"labelSelector": map[string]any{"matchLabels": "${metadata.podSelectors}"}}}
		}
		_, err := client.Apply(ctx, typePath+"/serendip-service", kubernetes.Object{APIVersion: obj.APIVersion, Kind: obj.Kind,
			Metadata: kubernetes.ObjectMeta{Name: "serendip-service"}, Spec: must(json.Marshal(spec))}, kubernetes.FieldManager)
		step("the component type", err)
	case "app":
		p := openchoreo.NewProvider(client, ep)
		meta := func(id, name string, owner resource.Kind, ownerID string) resource.Metadata {
			m := resource.Metadata{ID: id, Name: name}
			if ownerID != "" {
				m.OwnerRefs = []resource.OwnerRef{{Kind: owner, ID: ownerID}}
			}
			return m
		}
		app := resource.Application{Metadata: meta("11111111-0000-4000-8000-000000000001", "trial", resource.KindProject, "11111111-0000-4000-8000-000000000009")}
		comp := resource.Component{Metadata: meta("22222222-0000-4000-8000-000000000001", "steady", resource.KindApplication, app.Metadata.ID)}
		comp.Spec = resource.ComponentSpec{Image: "trial/steady:1", Env: map[string]string{"START": "4s"},
			Ports: []resource.ComponentPort{{Name: "http", Port: 8080, Expose: true}}}
		env := resource.Environment{Metadata: meta("33333333-0000-4000-8000-000000000001", "production", resource.KindProject, "11111111-0000-4000-8000-000000000009")}
		d := resource.Deployment{Metadata: meta("44444444-0000-4000-8000-000000000001", "steady", resource.KindEnvironment, env.Metadata.ID)}
		d.Spec.Component = comp.Metadata.ID
		d.Spec.Overrides.Config = map[string]any{"replicas": must(strconv.Atoi(os.Args[3]))}
		step("environment", p.EnsureEnvironment(ctx, env))
		for ctx.Err() == nil {
			ok, reason, msg, err := p.EnsureApplication(ctx, app)
			if err == nil {
				var c reconcile.ComponentObservation
				if c, err = p.EnsureComponent(ctx, app, comp); err == nil && c.Ready {
					var o reconcile.DeploymentObservation
					o, err = p.Deploy(ctx, app, comp, env, d, reconcile.DeployExtras{})
					ok, reason, msg = o.Ready, string(o.Reason), o.Message+" "+fmt.Sprintf("%+v", o)
				} else {
					ok, reason, msg = false, string(c.Reason), c.Message
				}
			}
			log.Printf("ready %v, %s: %.300s, err %v", ok, reason, msg, err)
			if ok && err == nil {
				return
			}
			time.Sleep(4 * time.Second)
		}
	}
}
