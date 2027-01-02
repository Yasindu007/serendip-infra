package api

import (
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/policy"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

// kubectlDelete deletes no resource of Serendip's. It restarts a pod that its
// controller makes again; the list and the cluster refuse any other delete.
const kubectlDelete = "DELETE " + clusterPath + "{path...}"

// It isn't checked as a delete, so no agent may reach it in the first place.
func TestKubectlDeleteIsAPersonsOnly(t *testing.T) {
	w := routeTable()[kubectlDelete].action.Name
	for _, name := range []string{w, policy.ActionClusterAccessWrite} {
		for _, p := range []policy.Principal{{Type: resource.PrincipalAgent, ID: "a"}, {Type: resource.PrincipalPerson, ID: "p", Via: "assistant"}, {Type: resource.PrincipalAPIKey, ID: "k"}} {
			if d, err := policy.NewEngine(nil, nil, nil).Decide(t.Context(), p, policy.Action{Name: name}, resource.RootScope); err != nil || d.Effect != policy.Deny {
				t.Errorf("%s by %+v: %+v, %v", name, p, d, err)
			}
		}
	}
}

// Every DELETE route must check an action named ".../delete": that is what
// the agent guardrail recognises as a delete needing an approval
// (specs/018-agent-manager-poc plan.md decision 9). A delete under another
// verb would let an agent skip it.
func TestEveryDeleteRouteChecksADeleteAction(t *testing.T) {
	n := 0
	for pattern, ru := range routeTable() {
		if !strings.HasPrefix(pattern, "DELETE ") {
			continue
		}
		n++
		if pattern == kubectlDelete {
			continue // TestKubectlDeleteIsAPersonsOnly
		}
		if ru.authOnly || ru.list || !strings.HasSuffix(ru.action.Name, "/delete") {
			t.Errorf("%s checks %+v, want an action ending in /delete", pattern, ru)
		}
	}
	if n == 0 {
		t.Fatal("no DELETE routes found")
	}
}
