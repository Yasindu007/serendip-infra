package policy_test

import (
	"testing"

	"github.com/serendip-infra/serendip-infra/core/policy"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

// kubectl, and agreeing to fast recovery, are a person's own, and all but
// reading an Owner's. Asking for fast recovery waits for a person when an
// assistant asks.
func TestClusterAccessAndFastRecovery(t *testing.T) {
	w := newWorld(t)
	person := func(id string) policy.Principal { return policy.Principal{Type: resource.PrincipalPerson, ID: id} }
	owner, contributor, reader, key := person("o"), person("c"), person("r"), policy.Principal{Type: resource.PrincipalAPIKey, ID: "ci"}
	for p, role := range map[*policy.Principal]string{&owner: policy.OwnerRoleID, &contributor: policy.ContributorRoleID, &reader: policy.ReaderRoleID, &key: policy.OwnerRoleID} {
		w.grant(*p, role, resource.RootScope, nil)
	}
	w.grantAgent(agent.ID, "sub-alice", policy.ContributorRoleID, projA)
	assistant := owner
	assistant.Via = "am-dev/assistant"
	run := owner
	run.Run = &policy.Run{Investigation: "i"}
	const a, d, n = policy.Allow, policy.Deny, policy.NeedsApproval
	for _, c := range []struct {
		action string
		at     resource.Scope
		want   [7]policy.Effect // owner, contributor, reader, key, agent, assistant, run
	}{
		{policy.ActionClusterAccessRead, resource.RootScope, [7]policy.Effect{a, a, a, d, d, d, d}},
		{policy.ActionClusterAccessPlatformLogs, resource.RootScope, [7]policy.Effect{a, d, d, d, d, d, d}},
		{policy.ActionClusterAccessWrite, resource.RootScope, [7]policy.Effect{a, d, d, d, d, d, d}},
		{policy.ActionClusterAccessShell, resource.RootScope, [7]policy.Effect{a, d, d, d, d, d, d}},
		{"Serendip/ClusterAccess/WRITE", resource.RootScope, [7]policy.Effect{a, d, d, d, d, d, d}},
		{policy.ActionComponentApproveFastRecovery, web, [7]policy.Effect{a, d, d, d, d, d, d}},
		{policy.ActionComponentFastRecovery, web, [7]policy.Effect{a, a, d, a, n, n, d}},
	} {
		for i, p := range []policy.Principal{owner, contributor, reader, key, agent, assistant, run} {
			got, err := w.engine.Decide(w.ctx, p, policy.Action{Name: c.action}, c.at)
			if err != nil || got.Effect != c.want[i] {
				t.Errorf("%s by #%d: %+v %v, want %v", c.action, i, got, err, c.want[i])
			}
		}
	}
}
