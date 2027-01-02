package reconcile

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/audit"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
)

// TxStore is a kind's store that can also write inside a transaction
// store.Atomic opened.
type TxStore[S, St any] interface {
	store.Store[S, St]
	store.TxUpdater[S, St]
}

// LocalVolumesFunc answers the bound volumes whose data lives only on the
// Node's own disk (spec 031 plan decision 12): removing the Node loses
// them. A remove acknowledges them by VolumeRef.Volume. It reads the cluster through the Compute
// provider.
type LocalVolumesFunc func(ctx context.Context, nodeID string) ([]VolumeRef, error)

// NodeVerbs is what the join, drain, remove and apply executors need
// (spec 031 plan decision 5). Each executor writes only desired state (a
// Node's spec or phase, a plan's phase) in the same transaction as the
// approval's move to Executed; the Node and topology reconcilers act on
// it (constitution 3).
type NodeVerbs struct {
	Atomic    store.Atomic
	Approvals store.TxUpdater[resource.ApprovalSpec, resource.ApprovalStatus]
	Nodes     TxStore[resource.NodeSpec, resource.NodeStatus]
	Plans     TxStore[resource.TopologyPlanSpec, resource.TopologyPlanStatus]
	// Pools are checked again when a join or movePool executes. Nil
	// refuses any that names a pool.
	Pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus]
	// LocalVolumes is checked again when a remove executes. Nil refuses
	// every remove: without it nobody can say what would be lost.
	LocalVolumes LocalVolumesFunc
	// HeldVolumes also has the replicated volumes with other copies. It's
	// checked again when a movePool executes. Nil refuses named pools.
	HeldVolumes LocalVolumesFunc
	// Volumes and Points are a restore's (spec 032).
	Volumes TxStore[resource.VolumeSpec, resource.VolumeStatus]
	Points  store.Store[resource.RecoveryPointSpec, resource.RecoveryPointStatus]
	// Components are a fastRecovery's (spec 041).
	Components TxStore[resource.ComponentSpec, resource.ComponentStatus]
}

// WithNodeVerbs lets r execute the node verbs. Without it only deletes
// execute, and every other verb fails, as before spec 031.
func (r *ApprovalReconciler) WithNodeVerbs(v NodeVerbs) *ApprovalReconciler {
	r.nodes = &v
	return r
}

// Reasons for the node verbs' conditions.
const (
	// ReasonNotExecuted: the target isn't in a state the verb applies to
	// (any more), or this server can't run the verb.
	ReasonNotExecuted = "NotExecuted"
	// ReasonRefused: a join or remove the rules refuse (an incompatible
	// machine, a control-plane join outside a plan; the primary, or a
	// local volume nobody acknowledged).
	ReasonRefused = "Refused"
	// ReasonDesiredStateWritten: the executor wrote what the approval
	// asked for; a reconciler carries it out.
	ReasonDesiredStateWritten = "DesiredStateWritten"
	// ReasonWaiting: the target hasn't reached the verb's end yet.
	ReasonWaiting = "Waiting"
	// ReasonReached: the target reached the verb's end.
	ReasonReached = "Reached"
	// ReasonNotReached: the target ended somewhere else (failed,
	// superseded, gone); nothing more will happen.
	ReasonNotReached = "NotReached"
)

// nodeVerbRecheck is how often an executed node verb is looked at while
// its target gets there: the target's own updates don't bring the
// approval back.
const nodeVerbRecheck = 30 * time.Second

// ErrRemoveRefused is returned by CheckRemove; the API answers it with
// 409 when the request is made.
var ErrRemoveRefused = errors.New("remove refused")

// CheckRemove applies the rules a remove must pass (spec 031 decision 9,
// criterion 20): the primary is never removed, and every volume whose
// only copy is on the Node must be acknowledged by name. The API checks it
// when the request is made, and the executor again when it runs.
func CheckRemove(ctx context.Context, n resource.Node, acknowledged []string, volumes LocalVolumesFunc) error {
	if n.Status.Primary {
		return fmt.Errorf("%w: %s runs Serendip's control plane (the primary); it can't be removed", ErrRemoveRefused, n.Metadata.Name)
	}
	if volumes == nil {
		return fmt.Errorf("%w: the cluster's volumes can't be read, so what removing %s would lose is unknown", ErrRemoveRefused, n.Metadata.Name)
	}
	bound, err := volumes(ctx, n.Metadata.ID)
	if err != nil {
		return fmt.Errorf("reading %s's local volumes: %w", n.Metadata.Name, err)
	}
	var local, replicated []string
	for _, v := range bound {
		switch {
		case slices.Contains(acknowledged, v.Volume):
		case v.Replicated:
			replicated = append(replicated, v.Volume)
		default:
			local = append(local, v.Volume)
		}
	}
	slices.Sort(local)
	slices.Sort(replicated)
	var why []string
	if len(local) > 0 {
		why = append(why, fmt.Sprintf("holds local volumes whose data would be lost (%s)", strings.Join(local, ", ")))
	}
	if len(replicated) > 0 {
		why = append(why, fmt.Sprintf("has the only usable copy of replicated volumes, whose data would be lost (%s): wait until another machine has a copy, or drain it, which makes one", strings.Join(replicated, ", ")))
	}
	if len(why) > 0 {
		return fmt.Errorf("%w: %s %s; name each in acknowledgeVolumes to remove it anyway", ErrRemoveRefused, n.Metadata.Name, strings.Join(why, ", and "))
	}
	return nil
}

// ErrPoolRefused is a pool a Node can't be put in.
var ErrPoolRefused = errors.New("pool refused")

// PoolForNode is the pool a join or movePool puts a worker in: id's, or the
// apps pool when a join names none. ErrPoolRefused when it can't hold one.
func PoolForNode(ctx context.Context, pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus], id string) (resource.NodePool, error) {
	if id == "" {
		id = resource.PoolApps
	}
	if pools == nil {
		if id == resource.PoolApps {
			return resource.NodePool{Metadata: resource.Metadata{ID: id, Name: resource.BuiltInPoolName(id)}}, nil
		}
		return resource.NodePool{}, fmt.Errorf("%w: this server can't read the pools", ErrPoolRefused)
	}
	p, err := pools.Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return p, fmt.Errorf("%w: there's no pool %s", ErrPoolRefused, id)
	}
	if err != nil {
		return p, err
	}
	if p.Spec.Role == resource.PoolRoleControlPlane {
		return p, fmt.Errorf("%w: a machine is in the %s pool by running the control plane, which a topology plan gives it", ErrPoolRefused, p.Metadata.Name)
	}
	return p, nil
}

// CheckMovePool applies the rules a move to another pool must pass, when
// it's asked for and when it executes. One machine alone runs the control
// plane, so it has no pool to choose.
func CheckMovePool(n resource.Node, to resource.NodePool) error {
	name := n.Metadata.Name
	switch {
	case n.Status.Phase != resource.NodeJoined:
		return fmt.Errorf("%w: %s is %s; only a joined Node changes pool", ErrPoolRefused, name, phaseText(n.Status.Phase))
	case n.Status.PlanID != "":
		return fmt.Errorf("%w: a topology plan is changing %s now", ErrPoolRefused, name)
	case n.Spec.Role != resource.NodeRoleWorker:
		return fmt.Errorf("%w: %s runs the control plane, so it stays in that pool", ErrPoolRefused, name)
	case n.Spec.Drain || n.Spec.Remove:
		return fmt.Errorf("%w: %s is being drained or removed", ErrPoolRefused, name)
	case n.Spec.PoolID() == to.Metadata.ID:
		return fmt.Errorf("%w: %s is in the %s pool already", ErrPoolRefused, name, to.Metadata.Name)
	}
	return nil
}

// CheckMoveVolumes refuses a move into or out of a named pool to a machine
// that holds files: a named pool's work starts on its own machines and no
// other work does, so what has its files there could never start again (spec
// 041 plan decision 13). volumes answers every copy the machine holds, not
// only the last ones (NodeVerbs.HeldVolumes).
func CheckMoveVolumes(ctx context.Context, n resource.Node, to resource.NodePool, volumes LocalVolumesFunc) error {
	into, outOf := !resource.BuiltInPool(to.Metadata.ID), !resource.BuiltInPool(n.Spec.PoolID())
	if !into && !outOf {
		return nil
	}
	if volumes == nil {
		return fmt.Errorf("%w: the cluster's volumes can't be read, so what %s holds is unknown", ErrPoolRefused, n.Metadata.Name)
	}
	bound, err := volumes(ctx, n.Metadata.ID)
	if err != nil {
		return fmt.Errorf("reading the volumes %s holds: %w", n.Metadata.Name, err)
	}
	var held []string
	for _, v := range bound {
		if v.Replicated && !into {
			continue // its files are on other machines too, or can be copied there
		}
		if v.Replicated {
			return fmt.Errorf("%w: %s holds copies of replicated volumes, and replicated storage isn't supported in a named node pool yet", ErrPoolRefused, n.Metadata.Name)
		}
		held = append(held, v.ClaimNamespace+"/"+v.Claim)
	}
	if len(held) == 0 {
		return nil
	}
	slices.Sort(held)
	if outOf {
		return fmt.Errorf("%w: %s holds files (%s) of apps that may start only on the machines of the pool it's in: they couldn't start again",
			ErrPoolRefused, n.Metadata.Name, strings.Join(held, ", "))
	}
	return fmt.Errorf("%w: %s holds files (%s), and only the %s pool's work may start on its machines: what uses them couldn't start again",
		ErrPoolRefused, n.Metadata.Name, strings.Join(held, ", "), to.Metadata.Name)
}

// notApplicable is a target that can't take the verb: the approval
// fails, and nothing is written.
type notApplicable struct{ reason, msg string }

func (e notApplicable) Error() string { return e.msg }

func notNow(reason, format string, args ...any) error {
	return notApplicable{reason: reason, msg: fmt.Sprintf(format, args...)}
}

// txWrite is one executor's write, made inside the approval's
// transaction. Nil when the target already is as asked.
type txWrite func(ctx context.Context, tx store.Tx) error

// executeNodeVerb runs a verb other than delete: it reads the target,
// decides what to write, then writes it and moves the approval to
// Executed in one transaction. A conflict on either write is returned,
// and the engine's retry reads both again.
func (r *ApprovalReconciler) executeNodeVerb(ctx context.Context, a resource.Approval) error {
	act := a.Spec.Action
	if r.nodes == nil {
		return r.fail(ctx, a, ReasonNotExecuted, fmt.Sprintf("%q can't be executed by this server", act.Verb))
	}
	var (
		write   txWrite
		message string
		err     error
	)
	switch act.Verb {
	case resource.ApprovalVerbJoin, resource.ApprovalVerbDrain, resource.ApprovalVerbRemove, resource.ApprovalVerbMovePool:
		write, message, err = r.nodeWrite(ctx, a)
	case resource.ApprovalVerbApply:
		write, message, err = r.planWrite(ctx, a)
	case resource.ApprovalVerbRestore:
		write, message, err = r.restoreWrite(ctx, a)
	case resource.ApprovalVerbFastRecovery:
		write, message, err = r.fastRecoveryWrite(ctx, a)
	default:
		err = notNow(ReasonNotExecuted, "%q can't be executed", act.Verb)
	}
	if na, ok := errors.AsType[notApplicable](err); ok {
		return r.fail(ctx, a, na.reason, "not executed: "+na.msg)
	}
	if err != nil {
		return err
	}

	now := r.now().UTC()
	a.Status.Phase = resource.ApprovalExecuted
	a.Status.ExpiresAt = time.Time{}
	a.Status.ExecutedAt = now
	a.Status.Conditions = upsertCondition(a.Status.Conditions, resource.Condition{
		Type: resource.ApprovalConditionExecuted, Status: resource.ConditionTrue, Reason: ReasonDesiredStateWritten,
		Message: message, LastTransitionTime: now,
	})
	return r.nodes.Atomic.Atomically(ctx, func(tx store.Tx) error {
		if write != nil {
			// The target's write carries the approval as its decision,
			// like a delete's; the approval's own write is the
			// reconciler's.
			if err := write(audit.WithPolicyDecision(ctx, executionDecision(a)), tx); err != nil {
				return err
			}
		}
		_, err := r.nodes.Approvals.UpdateIn(ctx, tx, a)
		return err
	})
}

// nodeWrite is a join, drain or remove: the Node's spec (and, for a
// join, its phase). A Node's version moves with every heartbeat, so the
// reviewed version isn't compared: the phase and spec are.
func (r *ApprovalReconciler) nodeWrite(ctx context.Context, a resource.Approval) (txWrite, string, error) {
	act := a.Spec.Action
	n, err := r.nodes.Nodes.Get(ctx, act.Target.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", notNow(ReasonStaleTarget, "the Node is gone")
	}
	if err != nil {
		return nil, "", err
	}
	name, phase := n.Metadata.Name, n.Status.Phase
	if act.Verb != resource.ApprovalVerbJoin {
		// A plan that empties or reinstalls machines counts on all of them:
		// with one gone it could stop where the cluster has two members
		// (spec 041 T008).
		plan, err := r.planNaming(ctx, n.Metadata.ID, resource.PlanDrain, resource.PlanPromote, resource.PlanDemote)
		if err != nil {
			return nil, "", err
		}
		if plan != "" {
			return nil, "", notNow(ReasonStaleTarget, "plan %s, approved, changes the role of %s: ask again once it's done", plan, name)
		}
	}
	switch act.Verb {
	case resource.ApprovalVerbJoin:
		if phase != resource.NodeRequested {
			return nil, "", notNow(ReasonStaleTarget, "%s is %s, not waiting to join", name, phaseText(phase))
		}
		if err := CheckJoin(n, act.Role); err != nil {
			return nil, "", notNow(ReasonRefused, "%s", err.Error())
		}
		if plan, err := r.planNaming(ctx, n.Metadata.ID, resource.PlanJoinControlPlane); err != nil {
			return nil, "", err
		} else if plan != "" {
			// The plan joins it; a join of its own would race the plan's
			// step (T028 live).
			return nil, "", notNow(ReasonStaleTarget, "plan %s, approved, joins %s as a control-plane member", plan, name)
		}
		n.Spec.Role, n.Spec.Address, n.Spec.Pool = act.Role, act.Address, ""
		as := roleText(act.Role)
		if act.Role == resource.NodeRoleWorker {
			pool, err := PoolForNode(ctx, r.nodes.Pools, act.Pool)
			if errors.Is(err, ErrPoolRefused) {
				return nil, "", notNow(ReasonRefused, "%s", err.Error())
			}
			if err != nil {
				return nil, "", err
			}
			n.Spec.Pool = pool.Metadata.ID
			as += " in the " + pool.Metadata.Name + " pool"
		}
		n.Status.Phase = resource.NodeJoining
		return r.updateNode(n), fmt.Sprintf("%s joins as %s on %s next", name, as, act.Address), nil

	case resource.ApprovalVerbMovePool:
		pool, err := PoolForNode(ctx, r.nodes.Pools, act.Pool)
		if err == nil {
			err = CheckMovePool(n, pool)
		}
		if err == nil {
			err = CheckMoveVolumes(ctx, n, pool, r.nodes.HeldVolumes)
		}
		if errors.Is(err, ErrPoolRefused) {
			return nil, "", notNow(ReasonRefused, "%s", err.Error())
		}
		if err != nil {
			return nil, "", err
		}
		n.Spec.Pool = pool.Metadata.ID
		return r.updateNode(n), fmt.Sprintf("%s goes to the %s pool next", name, pool.Metadata.Name), nil

	case resource.ApprovalVerbDrain:
		if phase == resource.NodeDraining {
			// Its end would be judged against this drain's start, not
			// the one running: ask again once it ends.
			return nil, "", notNow(ReasonStaleTarget, "%s is being drained already", name)
		}
		if phase != resource.NodeJoined {
			return nil, "", notNow(ReasonStaleTarget, "%s is %s; only a joined Node is drained", name, phaseText(phase))
		}
		msg := fmt.Sprintf("%s is drained next", name)
		if n.Spec.Drain {
			return nil, msg, nil
		}
		n.Spec.Drain = true
		return r.updateNode(n), msg, nil

	default: // remove
		switch phase {
		case resource.NodeJoined, resource.NodeDraining, resource.NodeRemoving, resource.NodeFailed:
		default:
			return nil, "", notNow(ReasonStaleTarget, "%s is %s; only a joined or failed Node is removed", name, phaseText(phase))
		}
		if err := CheckRemove(ctx, n, act.AcknowledgeVolumes, r.nodes.LocalVolumes); err != nil {
			if errors.Is(err, ErrRemoveRefused) {
				return nil, "", notNow(ReasonRefused, "%s", err.Error())
			}
			return nil, "", err // reading the volumes failed: retried
		}
		msg := fmt.Sprintf("%s leaves the cluster next", name)
		if n.Spec.Remove {
			return nil, msg, nil
		}
		n.Spec.Remove = true
		return r.updateNode(n), msg, nil
	}
}

// planNaming names an approved or running plan with a step that does one of
// actions to the Node, or "".
func (r *ApprovalReconciler) planNaming(ctx context.Context, nodeID string, actions ...resource.PlanAction) (string, error) {
	if r.nodes.Plans == nil {
		return "", nil
	}
	plans, err := r.nodes.Plans.List(ctx, store.ListOptions{})
	if err != nil {
		return "", err
	}
	for _, p := range plans {
		if p.Status.Phase != resource.PlanApproved && p.Status.Phase != resource.PlanRunning {
			continue
		}
		if slices.ContainsFunc(p.Spec.Steps, func(s resource.PlanStep) bool {
			return slices.Contains(actions, s.Action) && s.NodeID == nodeID
		}) {
			return p.Metadata.Name, nil
		}
	}
	return "", nil
}

func (r *ApprovalReconciler) updateNode(n resource.Node) txWrite {
	return func(ctx context.Context, tx store.Tx) error {
		_, err := r.nodes.Nodes.UpdateIn(ctx, tx, n)
		return err
	}
}

// planWrite is an apply: the plan moves to Approved, and the runner takes
// it from there. A plan is written only by the planner and its runner,
// so its version is compared with the one reviewed.
func (r *ApprovalReconciler) planWrite(ctx context.Context, a resource.Approval) (txWrite, string, error) {
	p, err := r.nodes.Plans.Get(ctx, a.Spec.Action.Target.ID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, "", notNow(ReasonStaleTarget, "the plan is gone")
	}
	if err != nil {
		return nil, "", err
	}
	if p.Status.Phase != resource.PlanProposed {
		return nil, "", notNow(ReasonStaleTarget, "the plan is %s, not proposed", p.Status.Phase)
	}
	if a.Status.TargetVersion == 0 || p.Metadata.ResourceVersion != a.Status.TargetVersion {
		return nil, "", notNow(ReasonStaleTarget, "the plan changed since it was reviewed")
	}
	if err := resource.PlanTransition(p.Status.Phase, resource.PlanApproved); err != nil {
		return nil, "", notNow(ReasonStaleTarget, "%s", err.Error())
	}
	p.Status.Phase = resource.PlanApproved
	return func(ctx context.Context, tx store.Tx) error {
		_, err := r.nodes.Plans.UpdateIn(ctx, tx, p)
		return err
	}, fmt.Sprintf("the plan's %d steps run next, one at a time", len(p.Spec.Steps)), nil
}

// verifyNodeVerb sets Verified from where the target is: True when it
// reached the verb's end, False and settled when it ended elsewhere,
// False and checked again later while it's on its way. Nothing is
// written when nothing changed.
func (r *ApprovalReconciler) verifyNodeVerb(ctx context.Context, a resource.Approval) error {
	status, reason, message, err := r.nodeVerbOutcome(ctx, a)
	if err != nil {
		return err
	}
	settled := reason != ReasonWaiting
	prev := findCondition(a.Status.Conditions, resource.ApprovalConditionVerified)
	if prev == nil || prev.Status != status || prev.Reason != reason || prev.Message != message || a.Status.Settled != settled {
		a.Status.Conditions = upsertCondition(a.Status.Conditions, resource.Condition{
			Type: resource.ApprovalConditionVerified, Status: status, Reason: reason, Message: message, LastTransitionTime: r.now().UTC(),
		})
		a.Status.Settled = settled
		if _, err := r.approvals.Update(ctx, a); err != nil {
			return err
		}
	}
	if !settled {
		return RequeueAfter{Delay: nodeVerbRecheck}
	}
	return nil
}

func (r *ApprovalReconciler) nodeVerbOutcome(ctx context.Context, a resource.Approval) (resource.ConditionStatus, string, string, error) {
	act := a.Spec.Action
	if r.nodes == nil {
		return resource.ConditionFalse, ReasonWaiting, "this server can't check the target", nil
	}
	reached := func(msg string) (resource.ConditionStatus, string, string, error) {
		return resource.ConditionTrue, ReasonReached, msg, nil
	}
	ended := func(msg string) (resource.ConditionStatus, string, string, error) {
		return resource.ConditionFalse, ReasonNotReached, msg, nil
	}
	waiting := func(msg string) (resource.ConditionStatus, string, string, error) {
		return resource.ConditionFalse, ReasonWaiting, msg, nil
	}

	if act.Verb == resource.ApprovalVerbRestore {
		return r.restoreOutcome(ctx, a)
	}
	if act.Verb == resource.ApprovalVerbFastRecovery {
		return r.fastRecoveryOutcome(ctx, a)
	}
	if act.Verb == resource.ApprovalVerbApply {
		p, err := r.nodes.Plans.Get(ctx, act.Target.ID)
		if errors.Is(err, store.ErrNotFound) {
			return ended("the plan is gone")
		}
		if err != nil {
			return "", "", "", err
		}
		switch p.Status.Phase {
		case resource.PlanSucceeded:
			return reached("every step of the plan succeeded")
		case resource.PlanFailed:
			return ended(fmt.Sprintf("the plan stopped at step %d", p.Status.Current))
		case resource.PlanSuperseded:
			return ended("the plan was superseded before it ran")
		}
		return waiting(fmt.Sprintf("the plan is %s", strings.ToLower(string(p.Status.Phase))))
	}

	n, err := r.nodes.Nodes.Get(ctx, act.Target.ID)
	if errors.Is(err, store.ErrNotFound) {
		return ended("the Node is gone")
	}
	if err != nil {
		return "", "", "", err
	}
	name, phase := n.Metadata.Name, n.Status.Phase
	failed := func() (resource.ConditionStatus, string, string, error) {
		return ended(fmt.Sprintf("%s failed; its conditions say where", name))
	}
	switch act.Verb {
	case resource.ApprovalVerbJoin:
		switch phase {
		case resource.NodeFailed:
			return failed()
		case resource.NodeJoined, resource.NodeDraining, resource.NodeRemoving:
			return reached(fmt.Sprintf("%s joined", name))
		case resource.NodeRemoved, resource.NodeRejected:
			return ended(fmt.Sprintf("%s is %s", name, phaseText(phase)))
		}
	case resource.ApprovalVerbMovePool:
		switch {
		case phase == resource.NodeRemoved || phase == resource.NodeFailed || n.Spec.PoolID() != act.Pool:
			return ended(fmt.Sprintf("%s didn't get to the pool: it's %s, or was put in another one since", name, phaseText(phase)))
		case n.Status.Pool == act.Pool:
			return reached(fmt.Sprintf("%s is in the pool", name))
		}
		return waiting(fmt.Sprintf("the cluster doesn't have %s in the pool yet", name))
	case resource.ApprovalVerbDrain:
		// Only a Drained set since this drain was asked for counts: one
		// left from an earlier drain says nothing about this one.
		if c := findCondition(n.Status.Conditions, resource.NodeConditionDrained); c != nil && !c.LastTransitionTime.Before(a.Status.ExecutedAt) {
			switch {
			case c.Status == resource.ConditionTrue:
				return reached(fmt.Sprintf("%s is drained", name))
			case c.Reason == ReasonPodsRemain || c.Reason == ReasonCopiesRemain:
				return ended(fmt.Sprintf("%s wasn't drained: %s", name, c.Message))
			}
		}
		switch phase {
		case resource.NodeRemoved:
			return reached(fmt.Sprintf("%s was removed, so nothing runs there", name))
		case resource.NodeFailed:
			return failed()
		}
	case resource.ApprovalVerbRemove:
		// A remove may target a Failed Node (a join that stopped), so
		// Failed alone isn't the end: the Node reconciler takes it on to
		// Removed, or records why it couldn't.
		if phase == resource.NodeRemoved {
			return reached(fmt.Sprintf("%s left the cluster", name))
		}
		// A removal refused when it started, or stopped on the way.
		if c := findCondition(n.Status.Conditions, resource.NodeConditionRemoved); c != nil && c.Status == resource.ConditionFalse &&
			(c.Reason == ReasonRemoveRefused || c.Reason == ReasonRemoveFailed) && !c.LastTransitionTime.Before(a.Status.ExecutedAt) {
			return ended(fmt.Sprintf("%s wasn't removed: %s", name, c.Message))
		}
	}
	return waiting(fmt.Sprintf("%s is %s", name, phaseText(phase)))
}

// expireJoin rejects the Node an expired join was for, in the same
// transaction as the approval's expiry: the machine was never touched
// (spec 031 plan decision 5). Its credential is revoked by the Node
// reconciler, and refused at once for a Rejected Node.
func (r *ApprovalReconciler) expireJoin(ctx context.Context, a resource.Approval) error {
	n, err := r.nodes.Nodes.Get(ctx, a.Spec.Action.Target.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && n.Status.Phase != resource.NodeRequested) {
		_, uerr := r.approvals.Update(ctx, a)
		return uerr
	}
	if err != nil {
		return err
	}
	n.Status.Phase = resource.NodeRejected
	nctx := audit.WithPolicyDecision(ctx, fmt.Sprintf("rejected: join approval %s expired undecided", a.Metadata.ID))
	return r.nodes.Atomic.Atomically(ctx, func(tx store.Tx) error {
		if _, err := r.nodes.Nodes.UpdateIn(nctx, tx, n); err != nil {
			return err
		}
		_, err := r.nodes.Approvals.UpdateIn(ctx, tx, a)
		return err
	})
}

func phaseText(p resource.NodePhase) string {
	if p == "" {
		return "not enrolled"
	}
	return strings.ToLower(string(p))
}

func roleText(role resource.NodeRole) string {
	if role == resource.NodeRoleControlPlane {
		return "a control-plane member"
	}
	return "a worker"
}
