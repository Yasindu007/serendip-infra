package reconcile

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// Going back after borrowing (spec 041 plan decision 4): once a pool's
// machines have been well for a while, its apps on the platform's machines
// start again in the pool, one app at a time and each with a new copy
// before an old one stops. An app whose new copy doesn't get ready keeps the
// copy it has.
//
// What's under way is on the pool's status before anything is asked of the
// cluster, so a restart of Serendip goes on with it, and Activity has each.

const (
	// wellFor is how long a machine is well before apps go back to it.
	wellFor = 10 * time.Minute
	// flapWindow: a machine that failed resource.MaxNodeFailures times in it
	// must be well for as long before it's used.
	flapWindow = time.Hour
	// returnTimeout is how long each new copy has. It's under the ten
	// minutes after which the cluster calls the app's update failed.
	returnTimeout = 8 * time.Minute
	// returnAgain is how long an app stays before it's tried again.
	returnAgain = time.Hour
	// spreadAgain is the same for one whose copies stayed together: most
	// often there's no room, and each try starts it again.
	spreadAgain = 24 * time.Hour
)

// AppRollout is how an app's copies are being replaced.
type AppRollout struct {
	// Hold says why the app can't go back without an interruption now; ""
	// when it can.
	Hold string
	// OneStep: its copies can only be replaced by stopping them first, or
	// they aren't to be replaced now.
	OneStep bool
	// Marker is the mark of the last restart asked for, "" without one.
	Marker string
	// Version is what the app's copies are asked to be, less the mark. How
	// many there are isn't in it.
	Version string
	// Updated is how many copies of the current version there are.
	Updated int32
	// Done: every copy is of the current version and answers.
	Done bool
}

// AppFinder answers the Deployment that the cluster's names for a Component
// and an Environment stand for, "" when there's none.
type AppFinder func(ctx context.Context, component, environment string) (string, error)

// FindApps lets the pool's status name the Deployment an app belongs to.
func (r *PlacementReconciler) FindApps(f AppFinder) *PlacementReconciler {
	r.findApp = f
	return r
}

// seenMachine notes how the machine is now. changed is the cluster's own time for
// the last change, only ever compared with itself: it shows a failure that
// was over before anybody looked.
func seenMachine(p resource.NodePlacement, m MachineReady, now time.Time) resource.NodePlacement {
	was := p.WellSince != nil
	between := m.Ready && was && !p.ReadyChanged.IsZero() && !m.Changed.Equal(p.ReadyChanged)
	if was && !m.Ready || between {
		p.Failures = append(slices.Clone(p.Failures), now)
		p.Failures = p.Failures[max(0, len(p.Failures)-resource.MaxNodeFailures):]
		p.WellSince = nil
	}
	if m.Ready && p.WellSince == nil {
		p.WellSince = &now
	}
	p.ReadyChanged = m.Changed
	return p
}

// steadyIn is how long until the machine may be used to go back to; 0 when
// it may now. A machine that isn't well has no such time: ok is false.
func steadyIn(p *resource.NodePlacement, now time.Time) (left time.Duration, flaps, ok bool) {
	if p == nil || p.WellSince == nil {
		return 0, false, false
	}
	need := wellFor
	if n := len(p.Failures); n >= resource.MaxNodeFailures && p.Failures[n-1].Sub(p.Failures[n-resource.MaxNodeFailures]) <= flapWindow {
		need, flaps = flapWindow, true
	}
	return max(0, need-now.Sub(*p.WellSince)), flaps, true
}

// notYet says why the pool's apps don't go back now, "" when they may.
// Every machine of the pool that's on must be steady: a new copy lands on
// any of them, and the way to leave a bad one out is to cordon it.
func (p *placementPass) notYet(pool resource.NodePool) string {
	id := pool.Metadata.ID
	if p.rules == RulesNotAvailable {
		return "it goes to its pool when it next starts"
	}
	if p.rules != RulesInPlace {
		return "it goes back once the rules that place work are there"
	}
	if !p.place.Split || pool.Spec.Role != resource.PoolRoleApps || len(p.place.Lenders[id]) > 0 {
		return "it goes back once a machine in its pool is on"
	}
	on := 0
	for _, n := range p.nodes {
		if n.Spec.PoolID() != id || !p.on(n) {
			continue
		}
		on++
		left, flaps, ok := steadyIn(p.machine[n.Status.ClusterName], p.now)
		switch {
		case !ok || p.notSet[n.Status.ClusterName] || n.Status.Pool != id:
			return fmt.Sprintf("it goes back once %s has been on for 10 minutes", n.Metadata.Name)
		case left > 0 && flaps:
			return fmt.Sprintf("%s failed three times in an hour, so it goes back once that machine has been on for an hour. Cordon it if it isn't to be used", n.Metadata.Name)
		case left > 0:
			return fmt.Sprintf("it goes back once %s has been on for 10 minutes", n.Metadata.Name)
		}
	}
	if on == 0 {
		return "it goes back once a machine in its pool is on"
	}
	return ""
}

// beforePools reports whether w started before machines had pools.
func (p *placementPass) beforePools(w PlacedWork) bool {
	since := p.pool(resource.PoolApps).Status.PlacedSince
	return !w.Placed && (since == nil || w.Created.Before(*since))
}

// borrowed are the pool's apps with a copy on a platform machine that isn't
// theirs any more, by the cluster's name, each once. Only what Serendip
// deployed is started again by it, and nothing from before there were pools.
func (p *placementPass) borrowed(pool resource.NodePool) []PlacedWork {
	platform := resource.BuiltInPoolName(resource.PoolPlatform)
	var out []PlacedWork
	for _, w := range p.work {
		if w.Pool != pool.Metadata.Name || w.App == "" || w.Component == "" || w.Volume || w.Fixed || w.Machine == "" || p.beforePools(w) {
			continue
		}
		i := slices.IndexFunc(p.place.Machines, func(m topology.MachineSetup) bool { return m.Name == w.Machine })
		if i < 0 || p.place.Machines[i].Pool != platform || slices.Contains(p.place.Machines[i].Serves, w.Pool) {
			continue
		}
		if !slices.ContainsFunc(out, func(o PlacedWork) bool { return o.AppName() == w.AppName() }) {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b PlacedWork) int { return strings.Compare(a.AppName(), b.AppName()) })
	return out
}

// together are the pool's apps with two copies or more, all on one machine
// of the pool, while it has another that's on (plan decision 6). A new
// version ends like that when a machine had no room for a while, or was off.
// Only copies that were asked to run apart: a start helps no other, and a new
// version of Serendip restarts nothing.
func (p *placementPass) together(pool resource.NodePool) []PlacedWork {
	if on := p.onOne(pool); len(on) > 0 && p.machinesOn(pool) > 1 {
		return on
	}
	return nil
}

func (p *placementPass) machinesOn(pool resource.NodePool) (n int) {
	for _, m := range p.nodes {
		if m.Spec.PoolID() == pool.Metadata.ID && p.on(m) {
			n++
		}
	}
	return n
}

// onOne are those apps, whether or not another machine is on.
func (p *placementPass) onOne(pool resource.NodePool) []PlacedWork {
	on := map[string]bool{}
	for _, n := range p.nodes {
		if n.Spec.PoolID() == pool.Metadata.ID && p.on(n) {
			on[n.Status.ClusterName] = true
		}
	}
	if pool.Spec.Role != resource.PoolRoleApps {
		return nil
	}
	copies := map[string][]PlacedWork{}
	for _, w := range p.work {
		if w.Pool == pool.Metadata.Name && w.App != "" && w.Component != "" {
			copies[w.AppName()] = append(copies[w.AppName()], w)
		}
	}
	var out []PlacedWork
	for _, name := range slices.Sorted(maps.Keys(copies)) {
		all := copies[name]
		if len(all) > 1 && on[all[0].Machine] && !slices.ContainsFunc(all, func(w PlacedWork) bool {
			return w.Machine != all[0].Machine || w.Volume || w.Fixed || !w.Spreads || p.beforePools(w)
		}) {
			out = append(out, all[0])
		}
	}
	return out
}

// misplaced are the apps to start again: those outside their pool first.
func (p *placementPass) misplaced(pool resource.NodePool) (apps []PlacedWork, borrowed int) {
	apps = p.borrowed(pool)
	return append(apps, p.together(pool)...), len(apps)
}

// goBack takes one step of bringing apps back, and leaves in the pass what
// each pool's status is to say. busy: look again soon.
func (r *PlacementReconciler) goBack(ctx context.Context, pass *placementPass) (busy bool, err error) {
	pass.going, pass.stayed, pass.hold = map[string]*resource.PoolReturn{}, map[string][]resource.PoolReturn{}, map[string]string{}
	if !pass.place.Split {
		return false, nil
	}
	var now *resource.NodePool
	for i, pool := range pass.pools {
		id := pool.Metadata.ID
		names := map[string]bool{}
		apps, _ := pass.misplaced(pool)
		for _, w := range apps {
			names[w.AppName()] = true
		}
		// With the other machine off for a while, they're still on one.
		onOne := map[string]bool{}
		for _, w := range pass.onOne(pool) {
			onOne[w.AppName()] = true
		}
		// An app that went, or was moved by a deploy, has nothing to say.
		// While the pool borrows again, its apps are where they should be,
		// and what was tried isn't forgotten.
		for _, s := range pool.Status.Stayed {
			if names[s.App] || s.Spread && onOne[s.App] || len(pass.place.Lenders[id]) > 0 {
				pass.stayed[id] = append(pass.stayed[id], s)
			}
		}
		if pool.Status.Returning != nil && now == nil {
			now, pass.going[id] = &pass.pools[i], pool.Status.Returning
		}
	}
	if now != nil {
		if busy, err = r.followReturn(ctx, pass, *now); err != nil {
			return busy, err
		}
	}
	chosen := now != nil
	for _, pool := range pass.pools {
		if pool.Spec.Role != resource.PoolRoleApps || pass.notYet(pool) != "" {
			continue
		}
		apps, borrowed := pass.misplaced(pool)
		for i, w := range apps {
			name, spread := w.AppName(), i >= borrowed
			if now != nil && now.Status.Returning.App == name {
				continue
			}
			// Asked for each, so its message says the same whoever's turn it is.
			ro, err := r.placer.Rollout(ctx, w.Namespace, w.App)
			if errors.Is(err, ErrNotInCluster) {
				continue
			}
			if err != nil {
				return false, fmt.Errorf("placement: %w", err)
			}
			if ro.Hold != "" {
				pass.hold[name] = ro.Hold
				continue
			}
			if !ro.Done { // a deploy under way, or a copy that doesn't answer
				pass.hold[name] = "it goes back once all its copies answer"
				continue
			}
			if chosen {
				continue
			}
			if slices.ContainsFunc(pass.stayed[pool.Metadata.ID], func(s resource.PoolReturn) bool {
				return s.App == name && s.Spread == spread && pass.now.Sub(s.At) < again(s)
			}) {
				continue
			}
			going := &resource.PoolReturn{App: name, Spread: spread, At: pass.now, Before: ro.Marker}
			if r.findApp != nil {
				if going.Deployment, err = r.findApp(ctx, w.Component, w.Environment); err != nil {
					return false, fmt.Errorf("placement: find the app of %s: %w", name, err)
				}
			}
			// The next pass asks the cluster, once this is written.
			pass.going[pool.Metadata.ID] = going
			chosen, busy = true, true
		}
	}
	return busy, nil
}

// again is how long an app that stayed isn't tried.
func again(s resource.PoolReturn) time.Duration {
	if s.Spread {
		return spreadAgain
	}
	return returnAgain
}

// returnMarker marks the restart a return asks for.
func returnMarker(p resource.PoolReturn) string { return p.At.UTC().Format(time.RFC3339Nano) }

// followReturn takes the app that's going back a step further.
func (r *PlacementReconciler) followReturn(ctx context.Context, pass *placementPass, pool resource.NodePool) (busy bool, err error) {
	id, cur := pool.Metadata.ID, *pool.Status.Returning
	end := func(why string) (bool, error) {
		pass.going[id] = nil
		pass.stayed[id] = slices.DeleteFunc(pass.stayed[id], func(s resource.PoolReturn) bool { return s.App == cur.App })
		if why != "" {
			pass.stayed[id] = append(pass.stayed[id], resource.PoolReturn{App: cur.App, Deployment: cur.Deployment, Spread: cur.Spread, At: pass.now, Message: why})
			pass.stayed[id] = pass.stayed[id][max(0, len(pass.stayed[id])-resource.MaxPoolWork):]
		}
		return true, nil // another may go now
	}
	// give ends it with why it stayed, once that's written: so it's still
	// said, and not tried again at once, if Serendip stops in between.
	give := func(why string) (bool, error) {
		cur.Message = why
		pass.going[id] = &cur
		return true, nil
	}
	ns, name, _ := strings.Cut(cur.App, "/")
	apps := pass.borrowed(pool)
	if cur.Spread {
		apps = pass.together(pool)
	}
	misplaced := slices.ContainsFunc(apps, func(w PlacedWork) bool { return w.AppName() == cur.App })
	late := pass.now.Sub(cur.At) > returnTimeout
	ro, err := r.placer.Rollout(ctx, ns, name)
	if errors.Is(err, ErrNotInCluster) {
		return end("")
	}
	if err != nil {
		return true, fmt.Errorf("placement: %w", err)
	}
	ours := ro.Marker == returnMarker(cur)
	switch {
	case !ours && cur.Message != "":
		return end(cur.Message) // undone
	case !ours && cur.Version != "":
		return end("") // somebody restarted it since, and it started in its pool
	case !ours:
		// Asked for now, if it's still as it was when it was chosen.
		if pass.notYet(pool) != "" || ro.Hold != "" || !ro.Done || ro.Marker != cur.Before || !misplaced || late && !cur.Asked {
			return end("")
		}
		if late {
			return end("the cluster wouldn't start a new copy")
		}
		version, err := r.placer.Restart(ctx, ns, name, returnMarker(cur))
		if err != nil {
			cur.Asked = true
			pass.going[id] = &cur
			return true, fmt.Errorf("placement: %w", err)
		}
		cur.Version, cur.Since = version, &pass.now
		pass.going[id] = &cur
		return true, nil
	case cur.Version == "":
		// Restarted, and Serendip stopped before that was written.
		cur.Version, cur.Since = ro.Version, &pass.now
		pass.going[id] = &cur
		return true, nil
	case cur.Version != ro.Version:
		return end("") // a deploy meanwhile: its result stands
	case ro.Done && !misplaced:
		return end("")
	case ro.Done && cur.Message != "":
		return end(cur.Message)
	case ro.Done:
		// Said once the next look agrees: the old copy may have been there
		// when this pass began. Then never again and again.
		if cur.Spread {
			return give("its new copies are on one machine too")
		}
		return give("its new copy started outside its pool too")
	case cur.Message != "":
		// As it was, so the cluster stops the copy that never got ready.
		if _, err := r.placer.Restart(ctx, ns, name, cur.Before); err != nil && !errors.Is(err, ErrNotInCluster) {
			return true, fmt.Errorf("placement: %w", err)
		}
		return end(cur.Message)
	case ro.Updated > cur.Updated:
		cur.Updated, cur.Since = ro.Updated, &pass.now // the next copy's turn
		pass.going[id] = &cur
		return true, nil
	case cur.Since == nil || pass.now.Sub(*cur.Since) <= returnTimeout:
		return true, nil
	}
	for _, w := range pass.work {
		if w.AppName() == cur.App && w.Machine == "" && w.Waiting != "" {
			return give("no machine in its pool had room for its new copy")
		}
	}
	return give("its new copy wasn't ready after 8 minutes")
}

// whenBack says when borrowed work goes back, for its message.
func (p *placementPass) whenBack(pool resource.NodePool, w PlacedWork) string {
	name, id := w.AppName(), pool.Metadata.ID
	if !slices.ContainsFunc(p.borrowed(pool), func(b PlacedWork) bool { return b.AppName() == name }) {
		return "it goes to its pool when it next starts"
	}
	if g := p.going[id]; g != nil && g.App == name {
		return "it's going back now"
	}
	for _, s := range p.stayed[id] {
		if s.App == name {
			return StayedText(s)
		}
	}
	if why := p.hold[name]; why != "" {
		return why
	}
	if why := p.notYet(pool); why != "" {
		return why
	}
	return "it goes back soon, one app at a time"
}

// StayedText says why an app didn't go back, and what happens next.
func StayedText(s resource.PoolReturn) string {
	if s.Spread {
		return "its copies couldn't be put on two machines: " + s.Message + ". They all stop if that machine fails. It's tried again after a day"
	}
	return "it couldn't go back to its pool: " + s.Message + ". It goes on where it is, and is tried again after an hour"
}
