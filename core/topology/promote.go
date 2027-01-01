package topology

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

// controlPlaneTarget is how many control-plane members the planner aims
// for, whatever the number of machines (deployment-profiles.md): five and
// seven machines have three members too.
const controlPlaneTarget = 3

// PlanPromote plans a cluster of one or two control-plane members to
// three from workers that already joined, with no new machine (spec 041
// plan decision 8, RP-198): a backup, the datastore replicated, then one
// machine at a time.
//
// Every machine after the first is emptied before any becomes a member.
// Emptying is what may stall, and it must not stall while the cluster has
// two members, when losing either one stops it.
//
// A machine whose promotion stopped halfway (inv.Unfinished) is finished
// first: the plan goes on from where the last one stopped.
func PlanPromote(inv Inventory) (resource.TopologyPlanSpec, error) {
	none := resource.TopologyPlanSpec{}
	members := controlPlane(inv.Nodes)
	need := controlPlaneTarget - len(members)
	if len(members) == 0 || need <= 0 || len(inv.Nodes)-len(members)+len(inv.Unfinished) < need {
		return none, ErrNothingToPlan
	}
	primary, err := joinedPrimary(inv)
	if err != nil {
		return none, err
	}
	if err := allHealthy(inv.Nodes); err != nil {
		return none, err
	}
	for _, u := range inv.Unfinished {
		if !u.Healthy {
			return none, &Refusal{Reason: u.ID + " was being promoted when the last plan stopped, and its agent isn't connected: bring it back, or remove it", unhealthy: true}
		}
		if why := canLead(u, primary.Address); why != "" {
			return none, refuse("%s was being promoted when the last plan stopped: %s; remove it", u.ID, why)
		}
	}
	if len(inv.Unfinished) > need {
		return none, refuse("%d machines were left halfway to the control plane, and %d are needed: remove one", len(inv.Unfinished), need)
	}
	chosen, excluded := chooseWorkers(inv, primary, need-len(inv.Unfinished))
	if len(chosen)+len(inv.Unfinished) < need {
		return none, refuse("three control-plane members need %d more, and %s can become one: %s",
			need, countOf(len(chosen)+len(inv.Unfinished), "machine"), strings.Join(excluded, "; "))
	}

	// The unfinished machine is in neither list of the inventory.
	end := inv
	end.Nodes, end.Pending = append(slices.Clone(inv.Nodes), inv.Unfinished...), nil
	roles := map[string]resource.NodeRole{}
	order := append(slices.Clone(inv.Unfinished), chosen...)
	for _, n := range order {
		roles[n.ID] = resource.NodeRoleControlPlane
	}
	if err := CheckEndState(end, roles); err != nil {
		return none, err
	}

	var s steps
	s.datastore(inv, primary)
	for _, n := range order[1:] {
		// One left halfway isn't a joined worker to empty.
		if slices.ContainsFunc(chosen, func(c NodeView) bool { return c.ID == n.ID }) {
			s.drain(n)
		}
	}
	for i, n := range order {
		have := len(members) + i + 1
		why := fmt.Sprintf("member %d of %d: a joined worker suited to it (%s, %s of memory)", have, controlPlaneTarget, orUnknown(n.DiskType), gb(n.MemoryBytes))
		if slices.ContainsFunc(inv.Unfinished, func(u NodeView) bool { return u.ID == n.ID }) {
			why = fmt.Sprintf("member %d of %d: its promotion stopped halfway in an earlier plan, and goes on here", have, controlPlaneTarget)
			if len(n.Volumes) > 0 {
				why = clip(why+", unless it has to be installed again: "+holdsFiles(n), resource.MaxPlanTextLen)
			}
		}
		if i == 0 && len(excluded) > 0 {
			why = clip(why+". Not chosen: "+strings.Join(excluded, "; "), resource.MaxPlanTextLen)
		}
		risk := "its pods move to other machines. Until it's back as a member the cluster has two, and its API stops if either is lost (minutes)"
		if have == 2 {
			risk = "its pods move to other machines. Once it's a member the cluster has two, and its API stops if either is lost, until the next machine is one too (minutes)"
		}
		s.add(resource.PlanPromote, n.ID, why, risk,
			fmt.Sprintf("every member Ready before it starts; then the machine Ready as a member, and the cluster shows %s", MemberCount(have)))
	}
	s.add(resource.PlanFinalCheck, "",
		"the end state",
		"none: it only reads",
		"three members, every machine Ready, every Component's Deployment as before")
	return resource.TopologyPlanSpec{Goal: resource.PlanGoalHA, Steps: s, InventoryVersion: inv.Version}, nil
}

// datastore adds the steps every plan to three members starts with: a
// backup, and the conversion unless the datastore is replicated already.
func (s *steps) datastore(inv Inventory, primary NodeView) {
	if inv.Datastore == resource.DatastoreReplicated {
		s.add(resource.PlanBackupDatastore, primary.ID,
			"a way back if the cluster loses its majority while it has two members",
			"none to workloads: the cluster keeps running while the copy is taken",
			"the backup's file is present and its size matches")
		return
	}
	s.add(resource.PlanSnapshotObjects, "",
		"to prove the conversion keeps every object",
		"none: it only reads",
		"the objects Serendip manages are counted, with their IDs")
	s.add(resource.PlanBackupDatastore, primary.ID,
		"a way back if the conversion fails",
		"the cluster's API is down for the seconds the copy takes; workloads keep running",
		"the backup's files are present and their sizes match")
	s.add(resource.PlanConvertDatastore, primary.ID,
		"a replicated datastore is what lets three members share the cluster's state",
		"the cluster's API restarts; if the conversion fails, the backup restores it (operations.md)",
		"the datastore is replicated with one member, and the machine is Ready")
	s.add(resource.PlanCompareObjects, "",
		"the conversion must keep every object",
		"none: it only reads; a missing object stops the plan here, with the backup's path",
		"every object counted before the conversion is present")
	s.add(resource.PlanRefreshWatchers, "",
		"the new datastore numbers its changes below the old one, so whatever ran through the conversion watches from a number not reached yet and misses every change (a new Service isn't found)",
		"every workload restarts once, the cluster's system first, through its own rollout; a single-instance one is briefly down; each other machine's cluster service restarts (workloads keep running)",
		"each other machine Ready again, every workload back at its replicas with no pod from before the conversion, and a Service made now resolves (checked where this server can ask the cluster's DNS)")
}

func (s *steps) drain(n NodeView) {
	s.add(resource.PlanDrain, n.ID,
		"its pods leave now, so nothing can hold up its promotion once the cluster has two members",
		"its pods move to other machines; an app with one copy is away until it has started again. It takes no new work until the plan is done",
		"no pod that could leave is left on it, and no volume has its only copy there")
}

// chooseWorkers picks n workers for the control plane, and says why the
// others can't be: from the built-in pool with the most machines left each
// time, so no pool is emptied while another has more, and on a tie from
// the platform's, whose services can run beside the control plane. In a
// pool, the strongest first.
func chooseWorkers(inv Inventory, primary NodeView, n int) (chosen []NodeView, excluded []string) {
	byPool := map[string][]NodeView{}
	left := map[string]int{} // machines in each pool, whether they can be chosen or not
	for _, w := range inv.Nodes {
		if w.Role == resource.NodeRoleControlPlane {
			continue
		}
		left[w.Pool]++
		if why := cantPromote(w, primary); why != "" {
			excluded = append(excluded, why)
			continue
		}
		byPool[w.Pool] = append(byPool[w.Pool], w)
	}
	slices.Sort(excluded)
	for range n {
		pick := ""
		found := false
		for pool, ws := range byPool {
			if len(ws) == 0 {
				continue
			}
			if !found || cmp.Or(cmp.Compare(left[pool], left[pick]), poolRank(pool)-poolRank(pick), cmp.Compare(pick, pool)) > 0 {
				pick, found = pool, true
			}
		}
		if !found {
			break
		}
		slices.SortFunc(byPool[pick], byStrength)
		chosen = append(chosen, byPool[pick][0])
		byPool[pick] = byPool[pick][1:]
		left[pick]--
	}
	return chosen, excluded
}

func poolRank(pool string) int {
	if pool == resource.PoolPlatform {
		return 1
	}
	return 0
}

// cantPromote says why a joined worker isn't taken for the control plane,
// or "".
func cantPromote(w, primary NodeView) string {
	switch {
	case w.Cordoned:
		// A cordoned machine is usually being drained or retired.
		return w.ID + " is cordoned"
	case w.Pool != "" && !resource.BuiltInPool(w.Pool):
		return w.ID + " is kept for a named pool's work"
	case len(w.Volumes) > 0:
		return holdsFiles(w)
	}
	return canLead(w, primary.Address)
}

// holdsFiles says why a machine with a volume's only copy isn't installed
// again in another role.
func holdsFiles(n NodeView) string {
	const show = 5
	names := strings.Join(n.Volumes[:min(len(n.Volumes), show)], ", ")
	if more := len(n.Volumes) - show; more > 0 {
		names += fmt.Sprintf(" and %d more", more)
	}
	return fmt.Sprintf("%s has the only copy of files (%s), which its new installation would delete", n.ID, names)
}

// PromotionConsequence says what a plan to three members leaves, for its
// approval: which machines are left for work, and that only the cluster's
// control plane gains (constitution 6). promoted are the machines' names.
func PromotionConsequence(inv Inventory, promoted []string) string {
	before, after, workers := map[string]int{}, map[string]int{}, 0
	for _, n := range inv.Nodes {
		if n.Role == resource.NodeRoleControlPlane {
			continue
		}
		before[n.Pool]++
		if !slices.Contains(promoted, n.ID) {
			after[n.Pool]++
			workers++
		}
	}
	out := []string{"Only the Kubernetes control plane survives losing a machine afterwards, one of its three. " +
		"Serendip, sign-in, secrets and the gateway keep one copy each, a volume on a machine's own disk keeps its one copy there, and apps are as they were."}
	apps, platform := after[resource.PoolApps], after[resource.PoolPlatform]
	if workers == 0 {
		out = append(out, "No machine is left for work alone: the three members run everything.")
	} else {
		if before[resource.PoolApps] > apps && apps == 0 {
			out = append(out, "No machine is left in the Apps pool: apps run on a Platform machine if the pool may borrow, and wait if not.")
		}
		if before[resource.PoolApps] > apps && apps == 1 {
			out = append(out, "One machine is left in the Apps pool: every copy of an app is on it, so an app stops if that machine is lost.")
		}
		if before[resource.PoolPlatform] > platform && platform == 0 {
			out = append(out, "No machine is left in the Platform pool: the platform's services run beside the control plane.")
		}
	}
	return strings.Join(append(out, "While the cluster has two members, losing either stops its API; what runs on the other machines keeps running, and nothing moves until it's back."), " ")
}

func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// clip shortens s to at most n bytes, on a rune's edge.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n-3], "") + "..."
}
