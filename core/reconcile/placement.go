package reconcile

import (
	"context"
	"errors"
	"fmt"
	"log"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/graph"
	"github.com/serendip-infra/serendip-infra/core/provider"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// PlacementRef is the one placement of the cluster's work, for the engine:
// every pool is looked at in one pass.
var PlacementRef = graph.ResourceRef{Kind: resource.KindNodePool, ID: resource.PoolApps}

// PoolConditionPlaced is on the apps pool: whether the cluster holds the
// rules that place work.
const PoolConditionPlaced = "Placed"

// Reasons for PoolConditionPlaced.
const (
	ReasonRulesInPlace      = "InPlace"
	ReasonRulesNotNeeded    = "NotNeeded"
	ReasonRulesNotAvailable = "NotAvailable"
	ReasonRulesNotAllowed   = "NotAllowed"
	ReasonRulesFailed       = "ApplyFailed"
)

const (
	// poolSettling is how long new work may look for a machine before it's
	// said to wait.
	poolSettling = time.Minute
	// moveRecheck is how soon a machine that's changing pool is looked at
	// again.
	moveRecheck = 10 * time.Second
)

// PlacementReconciler keeps the cluster at the pools (spec 041 plan decisions
// 1 to 3, 13 and 14): the rules, the machines' set-up, which machine lends,
// and what runs outside its pool. It reads the cluster on every pass, so what
// somebody changed is put back at the next one, and Activity has both.
//
// On one machine it reads its own records and nothing else.
type PlacementReconciler struct {
	pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus]
	nodes store.Store[resource.NodeSpec, resource.NodeStatus]
	// placer is nil without a cluster.
	placer Placer
	now    func() time.Time
	// findApp names the Deployment an app is (FindApps).
	findApp AppFinder
	// seen: this process has had the rules in place, so a change to them
	// isn't its own version's.
	seen bool
}

// NewPlacementReconciler returns the placement's reconciler.
func NewPlacementReconciler(pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus],
	nodes store.Store[resource.NodeSpec, resource.NodeStatus], placer Placer) *PlacementReconciler {
	return &PlacementReconciler{pools: pools, nodes: nodes, placer: placer, now: time.Now}
}

// WithClock replaces the clock, for tests.
func (r *PlacementReconciler) WithClock(now func() time.Time) *PlacementReconciler {
	r.now = now
	return r
}

var _ Reconciler = (*PlacementReconciler)(nil)

// placementPass is one pass's view.
type placementPass struct {
	pools []resource.NodePool
	nodes []resource.Node // in the cluster, by name there
	place topology.Placement
	work  []PlacedWork
	rules PlacementRules
	// strict is what the rules were asked for, and notSet the machines that
	// couldn't be set up.
	strict   bool
	notSet   map[string]bool
	placed   stepResult
	now      time.Time
	nodeByID map[string]resource.Node
	// refuses is, by machine, what keeps new work off it, as read.
	refuses map[string]string
	// machine is each machine's own record of this, as the pass left it.
	machine map[string]*resource.NodePlacement
	// going and stayed are, by pool ID, what goBack leaves for the status;
	// hold is why an app can't go back, by its name.
	going  map[string]*resource.PoolReturn
	stayed map[string][]resource.PoolReturn
	hold   map[string]string
}

// Reconcile looks at every pool, whichever of them ref names.
func (r *PlacementReconciler) Reconcile(ctx context.Context, _ graph.ResourceRef) error {
	pass := &placementPass{now: r.now().UTC(), nodeByID: map[string]resource.Node{}}
	var err error
	if pass.pools, err = r.pools.List(ctx, store.ListOptions{}); err != nil {
		return err
	}
	all, err := r.nodes.List(ctx, store.ListOptions{})
	if err != nil {
		return err
	}
	for _, n := range all {
		switch n.Status.Phase {
		case resource.NodeJoined, resource.NodeDraining, resource.NodeRemoving:
			if n.Status.ClusterName != "" {
				pass.nodes = append(pass.nodes, n)
				pass.nodeByID[n.Status.ClusterName] = n
			}
		}
	}
	apps := pass.pool(resource.PoolApps)
	if apps == nil {
		return nil // a store from before pools
	}
	pass.place = topology.Place(pass.poolViews(), pass.machineViews(PlacementInCluster{}))
	wrote := apps.Status.PlacedSince != nil || apps.Status.Rules != ""
	if r.placer == nil || !pass.place.Split && len(pass.place.Lenders) == 0 && !wrote {
		return errors.Join(r.setNodes(ctx, pass), r.setPools(ctx, pass, false))
	}

	in, err := r.placer.ReadPlacement(ctx)
	if err != nil {
		if errors.Is(err, ErrProviderNotReady) {
			return RequeueAfter{}
		}
		return fmt.Errorf("placement: %w", err)
	}
	pass.work, pass.refuses = in.Work, in.Refuses
	pass.place = topology.Place(pass.poolViews(), pass.machineViews(in))
	pass.strict = pass.place.Strict
	applyErr := r.apply(ctx, pass, in)
	moving, moveErr := r.move(ctx, pass)
	returning, returnErr := r.goBack(ctx, pass)
	if err := errors.Join(applyErr, moveErr, returnErr, r.setPools(ctx, pass, true)); err != nil {
		return err
	}
	if moving || returning {
		return RequeueAfter{Delay: moveRecheck}
	}
	return nil
}

func (p *placementPass) pool(id string) *resource.NodePool {
	for i := range p.pools {
		if p.pools[i].Metadata.ID == id {
			return &p.pools[i]
		}
	}
	return nil
}

func (p *placementPass) poolViews() []topology.PoolView {
	out := make([]topology.PoolView, 0, len(p.pools))
	for _, pl := range p.pools {
		out = append(out, topology.PoolView{ID: pl.Metadata.ID, Name: pl.Metadata.Name, Role: pl.Spec.Role, Borrows: pl.Spec.Borrows})
	}
	return out
}

func (p *placementPass) machineViews(in PlacementInCluster) []topology.MachineView {
	out := make([]topology.MachineView, 0, len(p.nodes))
	for _, n := range p.nodes {
		out = append(out, topology.MachineView{Name: n.Status.ClusterName, Pool: n.Spec.PoolID(), Primary: n.Status.Primary,
			On: p.on(n), Keeps: in.Volumes[n.Status.ClusterName], Storage: in.Unpinned})
	}
	return out
}

// on reports a machine that new work can start on.
func (p *placementPass) on(n resource.Node) bool {
	return nodeOn(n) && p.refuses[n.Status.ClusterName] == ""
}

// nodeOn reports a machine that's ready and that Serendip lets new work
// start on.
func nodeOn(n resource.Node) bool {
	return n.Status.Phase == resource.NodeJoined && n.Status.Ready == string(resource.ConditionTrue) && n.Spec.IsSchedulable() &&
		!n.Spec.Drain && !n.Spec.Remove
}

// apply makes the cluster hold the placement. What closes something goes
// before what opens something, and when closing fails nothing is opened.
func (r *PlacementReconciler) apply(ctx context.Context, pass *placementPass, in PlacementInCluster) error {
	apps := pass.pool(resource.PoolApps)
	before := PlacementRules(apps.Status.Rules)
	fail := func(err error) error {
		pass.placed = placementFailed(err)
		return fmt.Errorf("placement: %w", err)
	}
	if !pass.place.Split {
		// Until all of it is taken back, it's noted that something was put
		// there, so a pass that fails is tried again.
		if pass.rules = before; before == "" {
			pass.rules = RulesNotNeeded
		}
		if before != RulesNotNeeded && before != "" {
			if err := r.placer.RemoveRules(ctx); err != nil {
				return fail(err)
			}
		}
		if err := r.setMachines(ctx, pass, in); err != nil {
			return err
		}
		pass.rules = ""
		if len(pass.place.Lenders) > 0 {
			pass.rules = RulesNotNeeded // machines have labels to take back one day
		}
		pass.placed = stepTrue(ReasonRulesNotNeeded, "the cluster's machines all do the same work, so nothing says where it goes")
		return nil
	}

	have, err := r.placer.Rules(ctx, pass.strict)
	if err != nil {
		pass.rules = before
		pass.keepClosed(in)
		return errors.Join(fail(err), r.setMachines(ctx, pass, in))
	}
	if have == RulesNotAvailable {
		// Without rules the labels still serve apps that ask for a named
		// pool. The control plane's machines stay open: apps would have to
		// be kept off by a rule there isn't.
		pass.rules, pass.strict = have, false
		pass.placed = stepFalse(ReasonRulesNotAvailable, "this cluster can't place work by rules of its own (Kubernetes 1.36 or later can): work may run on any machine but a named pool's")
		for i := range pass.place.Machines {
			if pass.place.Machines[i].Taint == topology.TaintControlPlane {
				pass.place.Machines[i].Taint = topology.TaintNone
			}
		}
		return r.setMachines(ctx, pass, in)
	}
	rules := func() error {
		if have != RulesInPlace {
			// Only rules that should have been these are a gap: another
			// placement, or another version of Serendip, changes them too.
			if before == RulesInPlace && apps.Status.Strict == pass.strict && (have == RulesMissing || r.seen) {
				if err := r.noteGap(ctx, pass, have); err != nil {
					return err
				}
			}
			pass.rules = have
			if err := r.placer.EnsureRules(ctx, pass.strict); err != nil {
				return fail(err)
			}
		}
		r.seen, pass.rules = true, RulesInPlace
		pass.placed = stepTrue(ReasonRulesInPlace, "the cluster sends work to its pool")
		return nil
	}
	if pass.strict {
		if err := rules(); err != nil {
			pass.keepClosed(in)
			return errors.Join(err, r.setMachines(ctx, pass, in))
		}
		return r.setMachines(ctx, pass, in)
	}
	machines := r.setMachines(ctx, pass, in)
	if machines != nil && apps.Status.Strict {
		// A machine may still be open: the refusals stay until it isn't.
		pass.strict = true
		if have, err = r.placer.Rules(ctx, true); err != nil {
			pass.rules = before
			return errors.Join(machines, fail(err))
		}
	}
	return errors.Join(machines, rules())
}

// keepClosed leaves the control plane's taint where it is.
func (p *placementPass) keepClosed(in PlacementInCluster) {
	closed := map[string]bool{}
	for _, m := range in.Machines {
		closed[m.Name] = m.Taint == topology.TaintControlPlane
	}
	for i, m := range p.place.Machines {
		if closed[m.Name] && m.Taint == topology.TaintNone {
			p.place.Machines[i].Taint = topology.TaintControlPlane
		}
	}
}

// noteGap records rules that were in place and aren't any more, before
// they're put back, so the gap has an entry even when that fails.
func (r *PlacementReconciler) noteGap(ctx context.Context, pass *placementPass, have PlacementRules) error {
	apps := pass.pool(resource.PoolApps)
	log.Printf("serendipd: placement: the cluster's rules are %s; putting them back", have)
	apps.Status.Rules = string(have)
	apps.Status.Conditions = setCondition(apps.Status.Conditions, PoolConditionPlaced, resource.ConditionFalse, string(have),
		"the rules that place work were changed or removed in the cluster", pass.now)
	updated, err := r.pools.Update(ctx, *apps)
	if err != nil {
		return err
	}
	*apps = updated
	return nil
}

func placementFailed(err error) stepResult {
	if errors.Is(err, ErrProtectionNotAllowed) {
		return stepFalse(ReasonRulesNotAllowed, err.Error())
	}
	return stepFalse(ReasonRulesFailed, err.Error())
}

// setMachines sets up each machine that isn't as it should be, and says so
// on its Node, which is each change's and each repair's entry in Activity.
// One that left the cluster meanwhile is the Node reconciler's to say.
func (r *PlacementReconciler) setMachines(ctx context.Context, pass *placementPass, in PlacementInCluster) error {
	have := make(map[string]topology.MachineSetup, len(in.Machines))
	for _, m := range in.Machines {
		have[m.Name] = m
	}
	var errs []error
	pass.notSet, pass.machine = map[string]bool{}, map[string]*resource.NodePlacement{}
	for _, m := range pass.place.Machines {
		h, ok := have[m.Name]
		if !ok {
			continue
		}
		wrote := false
		if !reflect.DeepEqual(h, m) {
			var err error
			// A taint the cluster's own set-up gave a control-plane machine
			// isn't Serendip's to take away; SetMachine knows whose it is.
			wrote, err = r.placer.SetMachine(ctx, m)
			if err != nil {
				if !errors.Is(err, ErrNotInCluster) {
					errs = append(errs, fmt.Errorf("placement: %w", err))
				}
				pass.notSet[m.Name] = true
				continue
			}
		}
		var want *resource.NodePlacement
		if m.Pool != "" || len(m.Serves) > 0 {
			want = &resource.NodePlacement{Serves: m.Serves, Keeps: m.Keeps, Closed: m.Taint != topology.TaintNone}
		}
		errs = append(errs, r.updateNode(ctx, pass.nodeByID[m.Name].Metadata.ID, func(n *resource.Node) {
			was := n.Status.Placement
			if want == nil {
				n.Status.Placement = nil
				return
			}
			next := *want
			if was != nil {
				next = *was
				next.Serves, next.Keeps, next.Closed = want.Serves, want.Keeps, want.Closed
				if wrote && reflect.DeepEqual(next, *was) && n.Status.Pool == n.Spec.PoolID() {
					next.RepairedAt = &pass.now
				}
			}
			next.Refuses = in.Refuses[m.Name]
			if ready, ok := in.Ready[m.Name]; ok {
				next = seenMachine(next, ready, pass.now)
			}
			n.Status.Placement, pass.machine[m.Name] = &next, &next
		}))
	}
	return errors.Join(errs...)
}

// move takes machines that changed pool to their new one: work of pools the
// machine doesn't serve any more is asked to leave, and once it's gone the
// Node says it's in the new pool, which the approval waits for. A machine
// that never had a pool is only given it.
func (r *PlacementReconciler) move(ctx context.Context, pass *placementPass) (moving bool, err error) {
	serves := map[string][]string{}
	for _, m := range pass.place.Machines {
		serves[m.Name] = m.Serves
	}
	var errs []error
	for _, n := range pass.nodes {
		to, name := n.Spec.PoolID(), n.Status.ClusterName
		if n.Status.Pool == to || pass.notSet[name] || pass.pool(to) == nil {
			continue
		}
		if n.Status.Pool != "" && n.Spec.Role == resource.NodeRoleWorker && pass.place.Split {
			left, err := r.placer.EvictOthers(ctx, name, serves[name])
			if err != nil {
				errs = append(errs, fmt.Errorf("placement: move %s: %w", n.Metadata.Name, err))
				continue
			}
			// What nothing would start again stays, and is named as outside
			// its pool.
			left = slices.DeleteFunc(left, func(p PodRef) bool { return p.Reason == PodUnmanaged })
			errs = append(errs, r.updateNode(ctx, n.Metadata.ID, func(n *resource.Node) {
				if n.Status.Placement != nil {
					next := *n.Status.Placement
					next.Leaving = len(left)
					n.Status.Placement = &next
				}
			}))
			if len(left) > 0 {
				moving = true
				continue
			}
		}
		errs = append(errs, r.setNodePool(ctx, n.Metadata.ID, to))
	}
	return moving, errors.Join(errs...)
}

// setNodes gives each Node its pool where the cluster needs nothing for it.
func (r *PlacementReconciler) setNodes(ctx context.Context, pass *placementPass) error {
	if r.placer == nil {
		return nil
	}
	var errs []error
	for _, n := range pass.nodes {
		if to := n.Spec.PoolID(); n.Status.Pool != to {
			errs = append(errs, r.setNodePool(ctx, n.Metadata.ID, to))
		}
	}
	return errors.Join(errs...)
}

func (r *PlacementReconciler) setNodePool(ctx context.Context, id, pool string) error {
	return r.updateNode(ctx, id, func(n *resource.Node) {
		if n.Spec.PoolID() == pool {
			n.Status.Pool = pool
		}
	})
}

// updateNode writes what change does to the Node, if it does anything. change
// replaces what it changes, and never writes through a pointer.
func (r *PlacementReconciler) updateNode(ctx context.Context, id string, change func(*resource.Node)) error {
	for try := 1; ; try++ {
		n, err := r.nodes.Get(ctx, id)
		if err != nil {
			return ignoreNotFound(err)
		}
		was := n.Status
		if change(&n); reflect.DeepEqual(was, n.Status) {
			return nil
		}
		if _, err = r.nodes.Update(ctx, n); !errors.Is(err, store.ErrConflict) || try == maxNodeWriteTries {
			return err
		}
	}
}

// setPools writes each pool's status when it changed. read says the cluster
// was read; without it only the machines are counted.
func (r *PlacementReconciler) setPools(ctx context.Context, pass *placementPass, read bool) error {
	var errs []error
	for _, p := range pass.pools {
		st := p.Status
		st.Conditions = slices.Clone(st.Conditions)
		st.Machines, st.On, st.Lenders = 0, 0, nil
		for _, n := range pass.nodes {
			if n.Spec.PoolID() == p.Metadata.ID {
				st.Machines++
				if pass.on(n) {
					st.On++
				}
			}
		}
		for _, name := range pass.place.Lenders[p.Metadata.ID] {
			id := pass.nodeByID[name].Metadata.ID
			if pass.notSet[name] && !slices.Contains(p.Status.Lenders, id) {
				continue // it doesn't lend until it's set up
			}
			st.Lenders = append(st.Lenders, id)
		}
		slices.Sort(st.Lenders)
		st.Waits = pass.waits(p, st)
		st.Waiting, st.Outside = nil, nil
		if read {
			now := p
			now.Status = st
			st.Waiting, st.Outside = pass.workOf(now)
			st.Returning, st.Stayed = pass.going[p.Metadata.ID], pass.stayed[p.Metadata.ID]
		}
		if p.Metadata.ID == resource.PoolApps && read {
			st.Rules, st.Strict = string(pass.rules), pass.strict
			if pass.placed.reason != "" {
				st.Conditions = setCondition(st.Conditions, PoolConditionPlaced, pass.placed.status, pass.placed.reason, pass.placed.message, pass.now)
			}
			switch {
			case !pass.place.Split:
				st.Strict = false
				st.PlacedSince = nil
			case st.PlacedSince == nil:
				st.PlacedSince = &pass.now
			}
		}
		if reflect.DeepEqual(st, p.Status) {
			continue
		}
		p.Status = st
		if _, err := r.pools.Update(ctx, p); err != nil && !errors.Is(err, store.ErrNotFound) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// waits says why a pool's apps can't start, in words for the app's page.
func (p *placementPass) waits(pool resource.NodePool, st resource.NodePoolStatus) string {
	if pool.Spec.Role != resource.PoolRoleApps || st.On > 0 || len(st.Lenders) > 0 {
		return ""
	}
	if !p.place.Split && pool.Metadata.ID == resource.PoolApps {
		return "" // every machine is every pool's
	}
	name := pool.Metadata.Name
	why := fmt.Sprintf("no machine in the %s pool is on", name)
	if st.Machines == 0 {
		why = fmt.Sprintf("the %s pool has no machine", name)
	} else if n, mark := p.refusing(pool.Metadata.ID); n != "" {
		why = fmt.Sprintf("no machine in the %s pool takes work: %s is on, but its mark %s keeps work off it, and Serendip didn't set that", name, n, mark)
	}
	if pool.Spec.Borrows {
		return why + ", and no machine of the platform pool is on to borrow"
	}
	return why + ", and the pool doesn't borrow"
}

// refusing is a machine of the pool that would be on but for a mark, and the
// mark.
func (p *placementPass) refusing(pool string) (machine, mark string) {
	for _, n := range p.nodes {
		if m := p.refuses[n.Status.ClusterName]; m != "" && n.Spec.PoolID() == pool && nodeOn(n) {
			return n.Metadata.Name, m
		}
	}
	return "", ""
}

// workOf is the pool's work that waits, and what runs outside the pool.
func (p *placementPass) workOf(pool resource.NodePool) (waiting, outside []resource.PoolWork) {
	since := p.now
	if s := p.pool(resource.PoolApps).Status.PlacedSince; s != nil {
		since = *s
	}
	setups := make(map[string]topology.MachineSetup, len(p.place.Machines))
	for _, m := range p.place.Machines {
		setups[m.Name] = m
	}
	for _, w := range p.work {
		if w.Pool != pool.Metadata.Name {
			continue
		}
		out := resource.PoolWork{Name: w.String(), Started: w.Created.UTC()}
		if w.Machine == "" {
			if w.Waiting == "" || p.now.Sub(w.Created) < poolSettling {
				continue
			}
			out.Reason, out.Message = resource.PoolWorkWaiting, p.whyWaiting(pool, w)
			waiting = append(waiting, out)
			continue
		}
		m, known := setups[w.Machine]
		if !known || !p.place.Split {
			continue
		}
		out.Node = p.nodeByID[w.Machine].Metadata.Name
		inPool := w.Fixed || slices.Contains(m.Serves, w.Pool) || w.Volume && slices.Contains(m.Keeps, w.Pool)
		early := w.Created.Before(since)
		switch {
		case !inPool && p.beforePools(w):
			out.Reason, out.Message = resource.PoolWorkEarlier, "it started before machines had pools; it goes to its pool when it next starts"
		case !inPool && !w.Placed:
			out.Reason, out.Message = resource.PoolWorkUnplaced, "it started while the rules that place work failed or were gone"
			if m.Pool == resource.BuiltInPoolName(resource.PoolPlatform) && pool.Spec.Role == resource.PoolRoleApps {
				out.Message += "; " + p.whenBack(pool, w)
			}
		case !inPool && m.Pool == resource.BuiltInPoolName(resource.PoolPlatform):
			out.Reason, out.Message = resource.PoolWorkBorrowed, "it runs on a machine its pool borrowed; "+p.whenBack(pool, w)
		case !inPool:
			out.Reason, out.Message = resource.PoolWorkMoved, "the machine doesn't take its pool's work any more; it goes to its pool when it next starts"
		case !w.Prioritized && !early && p.rules != RulesNotAvailable:
			out.Reason, out.Message = resource.PoolWorkNoPriority, "it started without its priority, while the rules that place work failed or were gone; it gets it when it next starts"
		default:
			continue
		}
		outside = append(outside, out)
	}
	// Those that need somebody first, so the bound never hides them.
	rank := func(w resource.PoolWork) int {
		if w.Reason == resource.PoolWorkUnplaced || w.Reason == resource.PoolWorkNoPriority {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(outside, func(a, b resource.PoolWork) int { return rank(a) - rank(b) })
	return firstWork(waiting), firstWork(outside)
}

func firstWork(w []resource.PoolWork) []resource.PoolWork {
	return w[:min(len(w), resource.MaxPoolWork)]
}

func (p *placementPass) whyWaiting(pool resource.NodePool, w PlacedWork) string {
	if w.Volume && pool.Status.On == 0 {
		return VolumeWaits(pool.Metadata.Name)
	}
	if pool.Status.Waits != "" {
		return pool.Status.Waits
	}
	if w.Volume {
		return fmt.Sprintf("no machine of the %s pool takes it; its files may be on a machine outside the pool: %s", pool.Metadata.Name, strings.TrimSpace(w.Waiting))
	}
	return "no machine of the pool takes it: " + strings.TrimSpace(w.Waiting)
}

// VolumeWaits says why work with files can't borrow.
func VolumeWaits(pool string) string {
	return fmt.Sprintf("its files are on a machine's own disk, and no machine in the %s pool is on: it can't run on another one", pool)
}

// PlacementAttention counts what needs somebody: work that was never given
// its pool or its priority, and rules that couldn't be put back, each for
// longer than resource.PoolWorkAlertAfter.
func PlacementAttention(pools []resource.NodePool, now time.Time) int {
	n := 0
	for _, p := range pools {
		for _, w := range p.Status.Outside {
			if w.NeedsAttention(now) {
				n++
			}
		}
		if c := findCondition(p.Status.Conditions, PoolConditionPlaced); c != nil && c.Status == resource.ConditionFalse &&
			c.Reason != ReasonRulesNotAvailable && now.Sub(c.LastTransitionTime) >= resource.PoolWorkAlertAfter {
			n++
		}
	}
	return n
}

// PlacementReadiness is the placement's entry in the readiness report. ok is
// false while every machine does the same work: there's nothing to say then.
func PlacementReadiness(pools []resource.NodePool) (rd provider.Readiness, ok bool) {
	var without int
	about := ""
	for _, p := range pools {
		if len(p.Status.Outside) == resource.MaxPoolWork {
			about = "at least "
		}
		for _, w := range p.Status.Outside {
			if w.Reason == resource.PoolWorkUnplaced || w.Reason == resource.PoolWorkNoPriority {
				without++
			}
		}
		if p.Metadata.ID != resource.PoolApps || p.Status.PlacedSince == nil {
			continue
		}
		if c := findCondition(p.Status.Conditions, PoolConditionPlaced); c != nil {
			ok = true
			rd = provider.Readiness{Ready: c.Status == resource.ConditionTrue, Reason: c.Reason, Message: c.Message, Since: c.LastTransitionTime}
		}
	}
	if ok && rd.Ready && without > 0 {
		rd.Ready, rd.Reason = false, "WorkWithoutItsPool"
		rd.Message = fmt.Sprintf("%s%d running copies started without their pool or their priority; each gets them when it next starts. The pools' status names them", about, without)
	}
	return rd, ok
}
