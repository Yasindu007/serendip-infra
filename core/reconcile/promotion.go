package reconcile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// Promoting joined workers to the control plane (spec 041 plan decision
// 8), and going on after a plan to three members stopped.
//
// What a stopped plan left is read from the Nodes, not from the plan: a
// later plan may have stopped too, before it reached them.
//
//   - a machine an earlier step emptied is Joined, cordoned and has
//     EmptiedBy; the next plan takes it as it is;
//   - a machine whose promotion stopped past its drain is Failed, its Joined
//     condition saying PromotionStopped. It may still have its worker
//     installation, none, or be a member. The next plan finishes it first,
//     from what the cluster shows then.

// addStopped adds what stopped plans to three members left.
func (pi *planInventory) addStopped(all []resource.Node) {
	for _, n := range all {
		if n.Status.Phase == resource.NodeJoined && n.Status.EmptiedBy != "" {
			for i := range pi.inv.Nodes {
				if pi.inv.Nodes[i].ID == n.Metadata.Name {
					pi.inv.Nodes[i].Cordoned = false
				}
			}
		}
		if unfinishedPromotion(n) {
			pi.inv.Unfinished = append(pi.inv.Unfinished, topology.NodeView{ID: n.Metadata.Name, Role: resource.NodeRoleWorker, Pool: n.Spec.PoolID(),
				Healthy:     conditionIs(n.Status.Conditions, resource.NodeConditionAgentConnected, resource.ConditionTrue),
				MemoryBytes: n.Status.MemoryBytes, DiskType: n.Status.DiskType, Address: nodePrefix(n)})
		}
	}
}

// unfinishedPromotion reports whether n was left halfway to the control
// plane. A removal of it that was refused or stopped doesn't settle that.
func unfinishedPromotion(n resource.Node) bool {
	c := findCondition(n.Status.Conditions, resource.NodeConditionJoined)
	return n.Status.Phase == resource.NodeFailed && n.Spec.Role == resource.NodeRoleWorker && !n.Spec.Remove && n.Status.PlanID == "" &&
		c != nil && c.Reason == ReasonPromotionStopped
}

// lastStoppedHA is the last plan to three members that ran, if it failed.
func lastStoppedHA(plans []resource.TopologyPlan) (resource.TopologyPlan, bool) {
	var last resource.TopologyPlan
	started := func(p resource.TopologyPlan) time.Time {
		if len(p.Status.Steps) == 0 {
			return time.Time{}
		}
		return p.Status.Steps[0].StartedAt
	}
	for _, p := range plans {
		if p.Spec.Goal == resource.PlanGoalHA && started(p).After(started(last)) {
			last = p
		}
	}
	return last, last.Status.Phase == resource.PlanFailed
}

// settled is all without the machines whose promotion stopped halfway: the
// plan to finish them may be made, as they're what it settles.
func (pi planInventory) settled(all []resource.Node) []resource.Node {
	return slices.DeleteFunc(slices.Clone(all), func(n resource.Node) bool {
		return slices.ContainsFunc(pi.inv.Unfinished, func(u topology.NodeView) bool { return u.ID == n.Metadata.Name })
	})
}

// readVolumes notes the volumes each machine but the primary has the only
// copy of, where one may be installed again in another role: a worker
// promoted, or a member demoted to make the count odd.
func (r *TopologyReconciler) readVolumes(ctx context.Context, pi *planInventory) error {
	members := 0
	for _, v := range pi.inv.Nodes {
		if v.Role == resource.NodeRoleControlPlane {
			members++
		}
	}
	promotable := members == 1 && len(pi.inv.Nodes)+len(pi.inv.Pending)+len(pi.inv.Unfinished) >= 3
	if r.c.LocalVolumes == nil || (!promotable && (members == 0 || members%2 == 1)) {
		return nil
	}
	for _, views := range [][]topology.NodeView{pi.inv.Nodes, pi.inv.Unfinished} {
		for i, v := range views {
			if v.Primary {
				continue
			}
			held, err := r.onlyCopies(ctx, pi.byName[v.ID])
			if err != nil {
				return err
			}
			views[i].Volumes = held
		}
	}
	return nil
}

// stillWanted is the promotion plan waiting for a person, or approved,
// that only a machine's health holds up now: it's kept, so a machine
// that's away for a while doesn't cost the plan its approval, nor bring
// back one that was rejected.
func (pi planInventory) stillWanted(plans []resource.TopologyPlan) (resource.TopologyPlanSpec, bool) {
	for _, p := range plans {
		if (p.Status.Phase == resource.PlanProposed || p.Status.Phase == resource.PlanApproved) &&
			planKey(p.Spec) == string(resource.PlanGoalHA) && p.Spec.InventoryVersion == pi.inv.Version {
			return p.Spec, true
		}
	}
	return resource.TopologyPlanSpec{}, false
}

// onlyCopies are the claims of the volumes whose only copy is on n, sorted.
func (r *TopologyReconciler) onlyCopies(ctx context.Context, n resource.Node) ([]string, error) {
	bound, err := r.c.LocalVolumes(ctx, n.Metadata.ID)
	if err != nil {
		return nil, fmt.Errorf("reading the volumes %s holds: %w", n.Metadata.Name, err)
	}
	return claimsOf(bound), nil
}

func claimsOf(vs []VolumeRef) []string {
	var out []string
	for _, v := range vs {
		out = append(out, v.ClaimNamespace+"/"+v.Claim)
	}
	slices.Sort(out)
	return out
}

// holdsFiles stops a step that would install n again while it has a
// volume's only copy. A volume with copies elsewhere too is waited for:
// the storage package makes the others again after a machine was away,
// such as the one promoted before this.
func (r *TopologyReconciler) holdsFiles(ctx context.Context, n resource.Node, since time.Time) (stepOutcome, bool, error) {
	if r.c.LocalVolumes == nil {
		return stepFailed("the cluster's volumes can't be read, so what installing %s again would delete is unknown", n.Metadata.Name), true, nil
	}
	bound, err := r.c.LocalVolumes(ctx, n.Metadata.ID)
	if err != nil {
		return stepOutcome{}, false, fmt.Errorf("reading the volumes %s holds: %w", n.Metadata.Name, err)
	}
	if len(bound) == 0 {
		return stepOutcome{}, false, nil
	}
	local := slices.ContainsFunc(bound, func(v VolumeRef) bool { return !v.Replicated })
	why := fmt.Sprintf("%s has the only copy of files (%s), which installing it again would delete: nothing was removed from it", n.Metadata.Name, nameList(claimsOf(bound)))
	if !local {
		return r.waitFor(since, "%s. Another machine's copy is waited for", why), true, nil
	}
	return stepFailed("%s", why), true, nil
}

// sayBlocked keeps the primary's ControlPlanePlan condition: False with
// why while a plan the cluster needs can't be made, gone otherwise.
func (r *TopologyReconciler) sayBlocked(ctx context.Context, all []resource.Node, why string) error {
	p, ok := joinedPrimary(all)
	if !ok {
		return nil
	}
	have := findCondition(p.Status.Conditions, resource.NodeConditionControlPlanePlan)
	if (why == "" && have == nil) || (have != nil && why != "" && have.Message == why) {
		return nil
	}
	return ignoreConflict(r.changeNode(ctx, p.Metadata.ID, func(n *resource.Node) bool {
		conds := slices.Clone(n.Status.Conditions)
		if why == "" {
			n.Status.Conditions = removeCondition(conds, resource.NodeConditionControlPlanePlan)
		} else {
			n.Status.Conditions = setCondition(conds, resource.NodeConditionControlPlanePlan, resource.ConditionFalse, "NotPossible", why, r.now().UTC())
		}
		return true
	}))
}

// names are the names of the Nodes that spec's steps of one kind act on.
func (pi planInventory) names(spec resource.TopologyPlanSpec, a resource.PlanAction) []string {
	byID := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(pi.byName)) {
		byID[pi.byName[name].Metadata.ID] = name
	}
	var out []string
	for _, s := range spec.Steps {
		if s.Action == a {
			out = append(out, byID[s.NodeID])
		}
	}
	return out
}

// promotionConsequence is what the approval of a plan to three members
// says: what it leaves, and where the last one stopped.
func (pi planInventory) promotionConsequence(spec resource.TopologyPlanSpec, plans []resource.TopologyPlan) string {
	out := topology.PromotionConsequence(pi.inv, pi.names(spec, resource.PlanPromote))
	if last, ok := lastStoppedHA(plans); ok {
		i := last.Status.Current
		out += fmt.Sprintf(" The last such plan stopped on %s at step %d (%s): %s. Settle that before applying this one.",
			last.Status.Steps[i-1].FinishedAt.UTC().Format("2006-01-02 15:04 UTC"), i, last.Spec.Steps[i-1].Action, last.Status.Steps[i-1].Message)
	}
	return out
}

// membersSteady says why the control plane can't take another member now,
// or "": every member but id's must be Ready and hold the datastore, the
// cluster must show no others, and the primary must see a leader and every
// peer. Adding a member raises the majority the datastore needs, so it's
// only done while none is missing.
func (r *TopologyReconciler) membersSteady(ctx context.Context, id string) (string, error) {
	primary, all, err := r.primary(ctx)
	if err != nil {
		return "", err
	}
	machines, err := r.c.Cluster.Nodes(ctx)
	if err != nil {
		return "", clusterErr(err)
	}
	want, self := 0, 0
	for _, n := range all {
		m, found := findMachine(n, machines)
		if n.Metadata.ID == id {
			if found && m.DatastoreMember {
				self = 1
			}
			continue
		}
		if n.Spec.Role != resource.NodeRoleControlPlane || (n.Status.Phase != resource.NodeJoined && n.Status.Phase != resource.NodeDraining) {
			continue
		}
		want++
		if !found || !m.Ready || !m.DatastoreMember {
			return fmt.Sprintf("member %s isn't Ready with its copy of the datastore (in the cluster %t, Ready %t, a member %t)", n.Metadata.Name, found, m.Ready, m.DatastoreMember), nil
		}
	}
	if got := countMembers(machines) - self; got != want {
		return fmt.Sprintf("the cluster shows %s where %d are known", topology.MemberCount(got), want), nil
	}
	if ms := primary.Status.Membership; ms != nil && !ms.HasLeader {
		return "the datastore has no leader", nil
	} else if want > 1 && (ms == nil || ms.ActivePeers < want-1) {
		peers := 0
		if ms != nil {
			peers = ms.ActivePeers
		}
		return fmt.Sprintf("the primary reaches %d of its %d peers", peers, want-1), nil
	}
	return "", nil
}

// drainStep empties a worker ahead of its own promotion, and leaves it
// cordoned for it.
func (r *TopologyReconciler) drainStep(ctx context.Context, planID string, s resource.PlanStep, res resource.StepResult) (stepOutcome, error) {
	w, ok, err := r.stepNode(ctx, s)
	if err != nil || !ok {
		return stepFailed("the Node to empty is gone"), err
	}
	if why := notAWorker(w); why != "" {
		return stepFailed("%s", why), nil
	}
	if out, drained, err := r.planDrain(ctx, planID, w, res); !drained {
		return out, err
	}
	return stepDone("no pod that could leave is left on %s; it stays cordoned until it's a member", w.Metadata.Name), nil
}

// notAWorker says why w can't be promoted as a joined worker, or "".
func notAWorker(w resource.Node) string {
	if w.Status.Phase != resource.NodeJoined || w.Spec.Role != resource.NodeRoleWorker || w.Spec.Remove || w.Spec.Drain {
		return fmt.Sprintf("%s is %s as %s, not a joined worker", w.Metadata.Name, phaseText(w.Status.Phase), roleText(w.Spec.Role))
	}
	if !w.Spec.IsSchedulable() && w.Status.EmptiedBy == "" {
		return fmt.Sprintf("%s was cordoned after the plan was made, so it isn't taken: make it schedulable again if it should be", w.Metadata.Name)
	}
	return ""
}

// promote makes a worker a control-plane member (spec 031 plan decision
// 11): cordoned and drained, its cluster install removed (leave), its
// cluster record deleted, then joined as a member. There is no in-place
// change (T001).
//
// It also finishes a promotion that stopped halfway, whose Node is Failed:
// a machine the cluster shows as a Ready member is only checked; one that's
// a member and not Ready leaves the datastore first, while the others have
// their majority; then it leaves and joins as above.
func (r *TopologyReconciler) promote(ctx context.Context, p *resource.TopologyPlan, s resource.PlanStep, res resource.StepResult) (stepOutcome, error) {
	w, ok, err := r.stepNode(ctx, s)
	if err != nil || !ok {
		return stepFailed("the Node to promote is gone"), err
	}
	if w.Status.PlanID == "" && w.Status.Phase == resource.NodeJoined && w.Spec.Role == resource.NodeRoleControlPlane {
		// An earlier pass made it a member, and its plan write was lost.
		why, err := r.membersSteady(ctx, "")
		if err != nil {
			return stepOutcome{}, err
		}
		if why != "" {
			return r.waitFor(res.StartedAt, "%s is a member, and %s", w.Metadata.Name, why), nil
		}
		return stepDone("%s is a control-plane member", w.Metadata.Name), nil
	}
	mine, err := r.planOps(ctx, w.Metadata.ID, *p, s.N)
	if err != nil {
		return stepOutcome{}, err
	}
	leave, hasLeave := lastOf(mine, resource.OpLeave)
	if !hasLeave {
		if w.Status.PlanID != p.Metadata.ID {
			if out, taken, err := r.takeForPromotion(ctx, p, s, w, res); !taken {
				return out, err
			}
			if w, _, err = r.stepNode(ctx, s); err != nil {
				return stepOutcome{}, err
			}
		}
		return r.leaveAsWas(ctx, p, s, w, res)
	}
	switch leave.Status.Phase {
	case resource.OpFailed:
		return stepFailed("leave on %s failed: %s", w.Metadata.Name, leave.Status.Error), nil
	case resource.OpPending:
		return r.untaken(leave, w), nil
	case resource.OpClaimed:
		return going("leave on %s: %s", w.Metadata.Name, lastProgress(leave, "removing its install")), nil
	}
	primary, _, err := r.primary(ctx)
	if errors.Is(err, errNoPrimary) {
		return stepFailed("no joined primary to rejoin %s through", w.Metadata.Name), nil
	}
	if err != nil {
		return stepOutcome{}, err
	}
	asked, err := r.planOps(ctx, primary.Metadata.ID, *p, s.N)
	if err != nil {
		return stepOutcome{}, err
	}
	if !slices.ContainsFunc(asked, func(op resource.NodeOperation) bool { return op.Spec.Type == resource.OpReadServerToken }) {
		if w.Status.ClusterName != "" {
			// Its old record goes before it rejoins, so the cluster doesn't
			// refuse the name (T001). Deleting one that's gone is no error.
			if err := r.c.Cluster.DeleteNode(ctx, w.Status.ClusterName); err != nil {
				return stepOutcome{}, fmt.Errorf("deleting %s's cluster record: %w", w.Metadata.Name, err)
			}
		}
		if why, err := r.membersSteady(ctx, w.Metadata.ID); err != nil {
			return stepOutcome{}, err
		} else if why != "" {
			return r.waitFor(leave.Status.FinishedAt, "%s isn't joined again yet: %s", w.Metadata.Name, why), nil
		}
	}
	return r.joinMember(ctx, p, s, res)
}

// takeForPromotion makes the Node the plan's, once every member is steady
// and, for a joined worker, it's empty. taken is true once it is.
func (r *TopologyReconciler) takeForPromotion(ctx context.Context, p *resource.TopologyPlan, s resource.PlanStep, w resource.Node,
	res resource.StepResult) (stepOutcome, bool, error) {
	halfway := unfinishedPromotion(w)
	runs := !halfway // whether it runs the cluster's work as a worker
	if halfway {
		machines, err := r.c.Cluster.Nodes(ctx)
		if err != nil {
			return stepOutcome{}, false, clusterErr(err)
		}
		m, found := findMachine(w, machines)
		runs = found && m.Ready && !m.ControlPlane
	}
	if !halfway {
		if why := notAWorker(w); why != "" {
			return stepFailed("%s", why), false, nil
		}
		if why, err := r.membersSteady(ctx, w.Metadata.ID); err != nil {
			return stepOutcome{}, false, err
		} else if why != "" {
			return r.waitFor(res.StartedAt, "%s isn't taken out yet: %s", w.Metadata.Name, why), false, nil
		}
	}
	if runs {
		if out, drained, err := r.planDrain(ctx, p.Metadata.ID, w, res); !drained {
			return out, false, err
		}
	}
	now := r.now().UTC()
	asked := ""
	err := r.changeNode(ctx, w.Metadata.ID, func(n *resource.Node) bool {
		// A person may have asked for something else during the eviction.
		asked = ""
		if !halfway {
			asked = notAWorker(*n)
		} else if !unfinishedPromotion(*n) {
			asked = n.Metadata.Name + " changed since this step began: a removal was asked for"
		}
		if asked != "" {
			return false
		}
		n.Status.Phase, n.Status.PlanID = resource.NodeJoining, p.Metadata.ID
		n.Status.Conditions = restartCondition(n.Status.Conditions, resource.NodeConditionJoined, resource.ConditionFalse, ReasonJoinInProgress,
			fmt.Sprintf("being promoted to the control plane: step %d of plan %s", s.N, p.Metadata.Name), now)
		return true
	})
	if err == nil && asked != "" {
		return stepFailed("%s", asked), false, nil
	}
	return stepOutcome{}, err == nil, err
}

// leaveAsWas asks the machine to remove the installation it has, once the
// cluster doesn't count it as a member; a machine that is a Ready member
// already is only checked.
func (r *TopologyReconciler) leaveAsWas(ctx context.Context, p *resource.TopologyPlan, s resource.PlanStep, w resource.Node, res resource.StepResult) (stepOutcome, error) {
	primary, all, err := r.primary(ctx)
	if err != nil {
		return stepOutcome{}, err
	}
	machines, err := r.c.Cluster.Nodes(ctx)
	if err != nil {
		return stepOutcome{}, clusterErr(err)
	}
	m, found := findMachine(w, machines)
	if found && m.ControlPlane {
		if m.Ready && m.DatastoreMember {
			return r.verifyMember(ctx, p, w, primary, all, resource.NodeOperation{Status: resource.NodeOperationStatus{Phase: resource.OpSucceeded, FinishedAt: res.StartedAt}})
		}
		// It may only be slow to start: dropping a member that comes back
		// would cost the work it has done.
		since := r.started
		if c := findCondition(w.Status.Conditions, resource.NodeConditionJoined); c != nil && c.LastTransitionTime.After(since) {
			since = c.LastTransitionTime
		}
		if r.now().Sub(since) < JoinFailedGrace {
			return going("%s is a member and isn't Ready; it has %s to come back before it's taken out and joined again", w.Metadata.Name, JoinFailedGrace), nil
		}
		if out, holds, err := r.holdsFiles(ctx, w, res.StartedAt); err != nil || holds {
			return out, err
		}
		if err := r.c.Cluster.DeleteNode(ctx, m.Name); err != nil {
			return stepOutcome{}, fmt.Errorf("deleting %s's cluster record: %w", w.Metadata.Name, err)
		}
		return r.waitFor(res.StartedAt, "%s was a member and isn't Ready: its record is deleted, and its copy of the datastore leaves with it", w.Metadata.Name), nil
	}
	if most, got := membersBut(all, w.Metadata.ID), countMembers(machines); got > most {
		return r.waitFor(res.StartedAt, "the cluster shows %s, want at most %d without %s", topology.MemberCount(got), most, w.Metadata.Name), nil
	}
	if out, holds, err := r.holdsFiles(ctx, w, res.StartedAt); err != nil || holds {
		return out, err
	}
	ops, err := r.c.OpsFor(ctx, w.Metadata.ID)
	if err != nil {
		return stepOutcome{}, err
	}
	role := installedRole(ops)
	if err := r.createOp(ctx, w, resource.OpLeave, map[string]string{"role": string(role)}, *p, s.N); err != nil {
		return stepOutcome{}, err
	}
	return going("%s runs nothing of the cluster's work; its install is removed next", w.Metadata.Name), nil
}

// installedRole is the role of the installation a worker's machine holds,
// from all its operations, oldest first: a member's when its agent took a
// member's join after the last time it left. A machine with none leaves as
// either.
func installedRole(ops []resource.NodeOperation) resource.NodeRole {
	role := resource.NodeRoleWorker
	for _, op := range ops {
		switch {
		case op.Spec.Type == resource.OpJoinServer && !op.Status.ClaimedAt.IsZero():
			role = resource.NodeRoleControlPlane
		case op.Spec.Type == resource.OpLeave && op.Status.Phase == resource.OpSucceeded:
			role = resource.NodeRoleWorker
		}
	}
	return role
}
