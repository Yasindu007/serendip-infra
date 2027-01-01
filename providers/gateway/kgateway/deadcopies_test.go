package kgateway

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// The only thing tried again is a connection that was never made: anything
// else could reach an app twice (criterion 27).
func TestEnsureGateway_RetriesOnlyUnmadeConnections(t *testing.T) {
	api := newFakeAPI()
	api.onGet = markProgrammed
	if _, _, _, _, err := testProvider(t, api).EnsureGateway(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := string(api.objects[policiesPath+"/"+GatewayName].Spec)
	want := `{"retry":{"attempts":8,"retryOn":["connect-failure"]},"targetRefs":[{"group":"gateway.networking.k8s.io","kind":"Gateway","name":"` + GatewayName + `"}]}`
	if got != want {
		t.Errorf("retries %s, want %s", got, want)
	}
	var b struct {
		TargetSelectors []struct {
			Kind        string
			MatchLabels map[string]string
		}
		ConnectTimeout   string
		OutlierDetection any
	}
	if err := json.Unmarshal(api.objects[backendPoliciesPath+"/"+GatewayName].Spec, &b); err != nil {
		t.Fatal(err)
	}
	if len(b.TargetSelectors) != 1 || b.TargetSelectors[0].Kind != "Service" || b.TargetSelectors[0].MatchLabels["serendip.dev/app"] != "yes" ||
		b.ConnectTimeout != "1s" || b.OutlierDetection != nil {
		t.Errorf("for apps' Services: %+v", b)
	}
	if args := strings.Join(controllerArgs(), " "); !strings.Contains(args, "KGW_GLOBAL_POLICY_NAMESPACE="+Namespace) {
		t.Errorf("the controller wouldn't take a policy for every namespace: %s", args)
	}
}
