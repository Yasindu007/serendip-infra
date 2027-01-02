package reconcile

import (
	"context"
	"errors"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
)

// An assistant's `recovery: fast` (spec 041 plan decision 19): the app runs
// twice while its machine is only cut off, so a person who is its Owner says
// that this is safe.

// FastRecoveryRisk is what the Owner is asked to agree to.
const FastRecoveryRisk = "A new copy starts 60 seconds after its machine is gone, instead of 5 minutes. A machine that's only cut off goes on running the old copy, " +
	"so the app then runs twice, for as long as that lasts: timed jobs, queued work and writes to other systems can be done twice. Agree only if that's safe for this app."

// CheckFastRecovery refuses an app that can't have it, or has it.
func CheckFastRecovery(c resource.Component) error {
	if c.Spec.Recovery == resource.RecoveryFast {
		return errors.New(c.Metadata.Name + " has fast recovery already")
	}
	c.Spec.Recovery = resource.RecoveryFast
	return resource.ValidateComponentRecovery(c.Spec)
}

func (r *ApprovalReconciler) fastRecoveryWrite(ctx context.Context, a resource.Approval) (txWrite, string, error) {
	if r.nodes.Components == nil {
		return nil, "", notNow(ReasonNotExecuted, "this server can't change apps")
	}
	comp, err := r.nodes.Components.Get(ctx, a.Spec.Action.Target.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", notNow(ReasonStaleTarget, "the app is gone")
	}
	if err != nil {
		return nil, "", err
	}
	const done = "the app recovers fast from now on"
	if comp.Spec.Recovery == resource.RecoveryFast {
		return nil, done, nil
	}
	if err := CheckFastRecovery(comp); err != nil {
		return nil, "", notNow(ReasonRefused, "%s", err.Error())
	}
	comp.Spec.Recovery = resource.RecoveryFast
	return func(ctx context.Context, tx store.Tx) error {
		_, err := r.nodes.Components.UpdateIn(ctx, tx, comp)
		return err
	}, done, nil
}

func (r *ApprovalReconciler) fastRecoveryOutcome(ctx context.Context, a resource.Approval) (resource.ConditionStatus, string, string, error) {
	comp, err := r.nodes.Components.Get(ctx, a.Spec.Action.Target.ID)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return resource.ConditionFalse, ReasonNotReached, "the app is gone", nil
	case err != nil:
		return "", "", "", err
	case comp.Spec.Recovery != resource.RecoveryFast:
		return resource.ConditionFalse, ReasonNotReached, "fast recovery was turned off since", nil
	}
	return resource.ConditionTrue, ReasonReached, "the app has fast recovery", nil
}
