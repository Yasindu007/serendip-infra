package api

import (
	"context"
	"net/http"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

// fastRecovery refuses an agent, or an AI assistant acting for a person, that
// turns a Component's `recovery: fast` on by itself (spec 041 plan decision
// 19), whichever way the Component is written. It asks for an Approval
// instead, which the app's Owner decides. Leaving it on or turning it off
// needs only the write.
func fastRecovery(ctx context.Context, c resource.Component, current *resource.Component) error {
	if c.Spec.Recovery != resource.RecoveryFast || current != nil && current.Spec.Recovery == resource.RecoveryFast {
		return nil
	}
	caller, ok := callerFrom(ctx)
	if ok && !caller.Guarded() {
		return nil
	}
	id := "<the app's ID, once it's made without it>"
	if current != nil {
		id = current.Metadata.ID
	}
	return deployRefuse(http.StatusForbidden, "approval required",
		"spec.recovery \"fast\" takes an Approval by a person who is Owner of the app, so nothing was changed. %s Ask with POST /v1/approvals and "+
			`{"action": {"verb": "fastRecovery", "target": {"kind": "Component", "id": %q}}, "reason": "..."}`, reconcile.FastRecoveryRisk, id)
}
