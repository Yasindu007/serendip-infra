package reconcile_test

import (
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

// The executor checks again who agreed, whatever the API did.
func TestFastRecovery(t *testing.T) {
	person := &resource.PrincipalRef{Type: resource.PrincipalPerson, ID: "pat"}
	via := &resource.PrincipalRef{Type: resource.PrincipalPerson, ID: "pat", Via: "assistant"}
	agent := &resource.PrincipalRef{Type: resource.PrincipalAgent, ID: "helper"}
	key := &resource.PrincipalRef{Type: resource.PrincipalAPIKey, ID: "ci"}
	for name, c := range map[string]struct {
		asked, agreed *resource.PrincipalRef // agreed nil is policy
		volume        bool
		want          resource.ApprovalPhase
	}{
		"an agent asks, a person agrees":            {agent, person, false, resource.ApprovalExecuted},
		"their assistant asks, the person agrees":   {via, person, false, resource.ApprovalExecuted},
		"an agent asks, policy agrees":              {agent, nil, false, resource.ApprovalFailed},
		"an assistant asks, policy agrees":          {via, nil, false, resource.ApprovalFailed},
		"nobody known asks, policy agrees":          {nil, nil, false, resource.ApprovalFailed},
		"an agent agrees with itself":               {agent, agent, false, resource.ApprovalFailed},
		"an assistant agrees with itself":           {via, via, false, resource.ApprovalFailed},
		"an API key agrees":                         {agent, key, false, resource.ApprovalFailed},
		"a person asks, policy agrees":              {person, nil, false, resource.ApprovalExecuted},
		"the app has got a volume since the asking": {agent, person, true, resource.ApprovalFailed},
	} {
		t.Run(name, func(t *testing.T) {
			f := newNodeVerbFixture(t, true)
			comps := f.components
			spec := resource.ComponentSpec{}
			if c.volume {
				spec.Volumes = []resource.ComponentVolume{{}}
			}
			comp, err := comps.Create(t.Context(), resource.Component{Metadata: resource.Metadata{Name: "web"}, Spec: spec})
			if err != nil {
				t.Fatal(err)
			}
			a := f.approval(resource.ApprovalAction{Verb: resource.ApprovalVerbFastRecovery, Target: resource.Scope{Kind: resource.KindComponent, ID: comp.Metadata.ID}}, resource.ApprovalApproved, 1, time.Time{})
			a.Status.RequestedBy.Principal = c.asked
			a.Status.Decision = &resource.ApprovalDecision{ByPolicy: c.agreed == nil}
			if c.agreed != nil {
				a.Status.Decision.By = &resource.ApprovalActor{Actor: "x", Principal: c.agreed}
			}
			if a, err = f.approvals.Update(t.Context(), a); err != nil {
				t.Fatal(err)
			}
			if err := f.reconcile(a); err != nil {
				t.Fatal(err)
			}
			got := f.getApproval(a)
			comp, _ = comps.Get(t.Context(), comp.Metadata.ID)
			if got.Status.Phase != c.want || (comp.Spec.Recovery == resource.RecoveryFast) != (c.want == resource.ApprovalExecuted) {
				t.Fatalf("%s, recovery %q: %+v", got.Status.Phase, comp.Spec.Recovery, got.Status.Conditions)
			}
			if c.want != resource.ApprovalExecuted {
				return
			}
			version := comp.Metadata.ResourceVersion
			for range 2 {
				if err := f.reconcile(a); err != nil {
					t.Fatal(err)
				}
			}
			if comp, _ = comps.Get(t.Context(), comp.Metadata.ID); !f.getApproval(a).Status.Settled || comp.Metadata.ResourceVersion != version {
				t.Errorf("not settled, or written again: %+v", f.getApproval(a).Status)
			}
		})
	}
}
