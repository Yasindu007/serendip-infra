package openchoreo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// The registry answers at localhost:5000 on its own machine only. On a
// cluster of several, a relay answers there on each of the others: the same
// image, passing what's asked for on to the registry and keeping what it
// fetched for a while (spec 041 T004). It listens on the machine itself, not
// on its network. One machine has none.
const (
	relayName = "serendip-registry-relay"
	// relayStorage bounds what it keeps; a relay over it starts empty again.
	relayStorage = "5Gi"
	// relayCommand waits for the registry before it starts: the relay ends at
	// once when it can't be reached, and the cluster would then try again only
	// after ever longer waits, up to five minutes.
	relayCommand = `until wget -q -T 3 -O /dev/null "$REGISTRY_PROXY_REMOTEURL/v2/"; do sleep 2; done; exec registry serve /etc/docker/registry/config.yml`
	// relayApplied is the annotation with what was applied.
	relayApplied = "serendip.dev/applied"
)

func daemonSetsPath(namespace string) string {
	return fmt.Sprintf("/apis/apps/v1/namespaces/%s/daemonsets", namespace)
}

// relayObject is the relay on every machine but registryNode.
func relayObject(registryNode string) kubernetes.Object {
	labels := map[string]string{"app.kubernetes.io/name": relayName, "app.kubernetes.io/managed-by": "serendip"}
	spec := mustJSON(map[string]any{
		"selector": map[string]any{"matchLabels": labels},
		"template": map[string]any{
			"metadata": map[string]any{"labels": labels},
			"spec": map[string]any{
				"hostNetwork":                  true,
				"dnsPolicy":                    "ClusterFirstWithHostNet",
				"automountServiceAccountToken": false,
				// Named pools' machines pull built images too.
				"tolerations": []any{map[string]any{"operator": "Exists", "effect": "NoSchedule"}},
				"affinity": map[string]any{"nodeAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{
					"nodeSelectorTerms": []any{map[string]any{"matchFields": []any{
						map[string]any{"key": "metadata.name", "operator": "NotIn", "values": []string{registryNode}},
					}}},
				}}},
				"containers": []any{map[string]any{
					"name":    "relay",
					"image":   registryImage,
					"command": []string{"sh", "-c", relayCommand},
					"ports":   []any{map[string]any{"name": "http", "containerPort": registryPort}},
					"env": []any{
						map[string]any{"name": "REGISTRY_HTTP_ADDR", "value": fmt.Sprintf("127.0.0.1:%d", registryPort)},
						map[string]any{"name": "REGISTRY_PROXY_REMOTEURL", "value": "http://" + pushRegistry},
					},
					"readinessProbe": map[string]any{
						"httpGet": map[string]any{"host": "127.0.0.1", "path": "/v2/", "port": registryPort},
					},
					"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true,
						"runAsNonRoot": true, "runAsUser": 65534, "capabilities": map[string]any{"drop": []string{"ALL"}},
						"seccompProfile": map[string]string{"type": "RuntimeDefault"}},
					"resources": map[string]any{
						"requests": map[string]string{"memory": "32Mi", "cpu": "10m"},
						"limits":   map[string]string{"memory": "256Mi"},
					},
					"volumeMounts": []any{map[string]any{"name": "data", "mountPath": "/var/lib/registry"}},
				}},
				"volumes": []any{map[string]any{"name": "data", "emptyDir": map[string]string{"sizeLimit": relayStorage}}},
			},
		},
	})
	sum := sha256.Sum256(spec)
	return kubernetes.Object{
		APIVersion: "apps/v1", Kind: "DaemonSet",
		Metadata: kubernetes.ObjectMeta{Name: relayName, Namespace: BuildsNamespace, Labels: labels,
			Annotations: map[string]string{relayApplied: hex.EncodeToString(sum[:8])}},
		Spec: spec,
	}
}

// ensureRelay keeps the relay on every machine but the registry's. On one
// machine it reads the machines and does nothing else.
func ensureRelay(ctx context.Context, client *kubernetes.Client) error {
	nodes, err := listItems(ctx, client, "/api/v1/nodes", "nodes")
	if err != nil {
		return err
	}
	if len(nodes) < 2 {
		return nil
	}
	pods, err := listItems(ctx, client, "/api/v1/namespaces/"+BuildsNamespace+"/pods?"+
		url.Values{"labelSelector": {"app.kubernetes.io/name=" + registryName}}.Encode(), "the registry's pods")
	if err != nil {
		return err
	}
	node := ""
	for _, p := range pods {
		var spec struct {
			NodeName string `json:"nodeName"`
		}
		if err := json.Unmarshal(p.Spec, &spec); err != nil {
			return fmt.Errorf("decode pod %s: %w", p.Metadata.Name, err)
		}
		if spec.NodeName != "" {
			node = spec.NodeName
		}
	}
	if node == "" {
		return nil // the registry has no machine yet; the next check looks again
	}
	return applyRelay(ctx, client, node)
}

// applyRelay has the relay on every machine but registryNode.
func applyRelay(ctx context.Context, client *kubernetes.Client, registryNode string) error {
	want := relayObject(registryNode)
	have, err := client.Get(ctx, daemonSetsPath(BuildsNamespace)+"/"+relayName)
	if err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
		return fmt.Errorf("get the registry's relay: %w", err)
	}
	if err == nil && have.Metadata.Annotations[relayApplied] == want.Metadata.Annotations[relayApplied] {
		return nil
	}
	_, err = apply(ctx, client, daemonSetsPath(BuildsNamespace), want)
	return err
}
