package reconcile

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// AppFailure is what machines' failures do to one Deployment: what would
// happen, and what's happening.
type AppFailure struct {
	Deployment string `json:"deployment"`
	// Name is the Deployment's, in a list for people to read.
	Name string `json:"name,omitempty"`
	// Copies is how many run, and Machines where, by their Nodes' names.
	Copies   int      `json:"copies"`
	Machines []string `json:"machines,omitempty"`
	// Waiting copies have no machine.
	Waiting int              `json:"waiting,omitempty"`
	IfFails topology.Failure `json:"ifAMachineFails"`
	// Now is there while a machine that's off affects it.
	Now *topology.Trouble `json:"now,omitempty"`

	copies topology.AppCopies
	// starts: a copy of it was made just now.
	starts bool
}

// startsWithin is how long after it was made a copy that doesn't answer is
// taken for one that's starting, a slow image pull included. Later it's the
// app's own trouble, which its own state tells.
const startsWithin = 10 * time.Minute

// Failures works out what machines' failures do to the apps that run.
type Failures struct {
	pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus]
	nodes store.Store[resource.NodeSpec, resource.NodeStatus]
	read  func(context.Context) (PlacementInCluster, error)
	find  AppFinder
	now   func() time.Time
}

// NewFailures reads the cluster through placer, and names the Deployments
// with find. Both must be there.
func NewFailures(pools store.Store[resource.NodePoolSpec, resource.NodePoolStatus], nodes store.Store[resource.NodeSpec, resource.NodeStatus],
	placer Placer, find AppFinder) *Failures {
	return &Failures{pools: pools, nodes: nodes, read: placer.ReadPlacement, find: find, now: time.Now}
}

// machinesOff are the machines in the cluster that aren't ready, each with
// when Serendip saw it stop, and how many there are in all.
func machinesOff(nodes []resource.Node, now time.Time) (off map[string]time.Time, all int) {
	off = map[string]time.Time{}
	for _, n := range nodes {
		if n.Status.ClusterName == "" || n.Status.Phase != resource.NodeJoined && n.Status.Phase != resource.NodeDraining {
			continue
		}
		all++
		if n.Status.Ready == string(resource.ConditionTrue) || n.Status.Ready == "" {
			continue
		}
		since := now
		if p := n.Status.Placement; p != nil && len(p.Failures) > 0 {
			since = p.Failures[len(p.Failures)-1]
		}
		off[n.Metadata.Name] = since
	}
	return off, all
}

// AnyOff reports whether a machine is off now, without asking the cluster.
func (f *Failures) AnyOff(ctx context.Context) (bool, error) {
	nodes, err := f.nodes.List(ctx, store.ListOptions{})
	if err != nil {
		return false, err
	}
	off, _ := machinesOff(nodes, f.now())
	return len(off) > 0, nil
}

// Apps are every app that runs or waits, by Deployment.
func (f *Failures) Apps(ctx context.Context) ([]AppFailure, error) {
	pass := &placementPass{now: f.now(), nodeByID: map[string]resource.Node{}}
	var err error
	if pass.pools, err = f.pools.List(ctx, store.ListOptions{}); err != nil {
		return nil, err
	}
	nodes, err := f.nodes.List(ctx, store.ListOptions{})
	if err != nil {
		return nil, err
	}
	in, err := f.read(ctx)
	if err != nil {
		return nil, fmt.Errorf("read where apps run: %w", err)
	}
	pass.refuses = in.Refuses
	names := map[string]string{} // the cluster's → the Node's
	for _, n := range nodes {
		if n.Status.ClusterName != "" && (n.Status.Phase == resource.NodeJoined || n.Status.Phase == resource.NodeDraining) {
			pass.nodes = append(pass.nodes, n)
			names[n.Status.ClusterName] = n.Metadata.Name
		}
	}
	off, all := machinesOff(nodes, pass.now)

	// takes are, by the machine that's gone, the pools whose work another
	// machine takes then. "" is as it is now.
	takes := map[string]map[string]bool{}
	elsewhere := func(pool string) func(string) bool {
		return func(gone string) bool {
			if takes[gone] == nil {
				takes[gone] = pass.takenWithout(gone, in)
			}
			return takes[gone][pool]
		}
	}
	held := func(gone string) bool {
		n := len(off)
		if _, already := off[gone]; gone != "" && !already {
			n++
		}
		return topology.MovesNothing(n, all)
	}
	views := AvailabilityNodes(nodes)
	along := func(gone string) topology.Along {
		return topology.Along{ControlPlane: topology.StopsControlPlane(views, gone),
			Gateway: slices.ContainsFunc(views, func(v topology.NodeView) bool { return v.ID == gone && v.Primary })}
	}
	type app struct{ component, environment string }
	found := map[app]*AppFailure{}
	var out []*AppFailure
	pools := map[*AppFailure]string{}
	for _, w := range in.Work {
		if w.Component == "" || w.Environment == "" {
			continue
		}
		key := app{w.Component, w.Environment}
		a := found[key]
		if a == nil {
			id, err := f.find(ctx, w.Component, w.Environment)
			if err != nil {
				return nil, err
			}
			a = &AppFailure{Deployment: id, copies: topology.AppCopies{Away: w.Away, Elsewhere: elsewhere(w.Pool), Held: held, TakesAlong: along}}
			found[key] = a
			if id != "" { // one that Serendip no longer has is nobody's
				out, pools[a] = append(out, a), w.Pool
			}
		}
		if w.Volume {
			a.copies.Files = true
			if w.FilesOn != "" {
				a.copies.FilesOn = cmpName(names, w.FilesOn)
			}
		}
		a.copies.Away = max(a.copies.Away, w.Away)
		if w.Machine == "" {
			a.copies.Waiting++
			continue
		}
		name := cmpName(names, w.Machine)
		a.copies.Machines = append(a.copies.Machines, name)
		if !w.Ready {
			a.copies.Unready = append(a.copies.Unready, name)
			if pass.now.Sub(w.Created) < startsWithin {
				a.starts = true
			}
		}
	}
	res := make([]AppFailure, 0, len(out))
	for _, a := range out {
		var pool []string
		if a.copies.Waiting > 0 || a.starts {
			pool = pass.offFor(pools[a], off, !a.copies.Elsewhere(""))
		}
		a.Copies, a.Waiting = len(a.copies.Machines), a.copies.Waiting
		a.Machines = slices.Compact(slices.Sorted(slices.Values(a.copies.Machines)))
		a.IfFails, a.Now = a.copies.IfFails(""), a.copies.Now(off, pool)
		res = append(res, *a)
	}
	slices.SortFunc(res, func(a, b AppFailure) int { return strings.Compare(a.Deployment, b.Deployment) })
	return res, nil
}

// OnNode is what the failure of one machine does to the app.
func (a AppFailure) OnNode(name string) topology.Failure { return a.copies.IfFails(name) }

// offFor are the machines in off that the pool's work may have been on: its
// own, and while none takes its work, the platform's that it borrows.
func (p *placementPass) offFor(pool string, off map[string]time.Time, none bool) []string {
	borrows := none && slices.ContainsFunc(p.pools, func(o resource.NodePool) bool { return o.Metadata.Name == pool && o.Spec.Borrows })
	var out []string
	for _, n := range p.nodes {
		if _, gone := off[n.Metadata.Name]; !gone {
			continue
		}
		if name := p.poolName(n.Spec.PoolID()); name == pool || borrows && name == resource.BuiltInPoolName(resource.PoolPlatform) {
			out = append(out, n.Metadata.Name)
		}
	}
	return out
}

func cmpName(names map[string]string, cluster string) string {
	if n := names[cluster]; n != "" {
		return n
	}
	return cluster
}

func (p *placementPass) poolName(id string) string {
	if pool := p.pool(id); pool != nil {
		return pool.Metadata.Name
	}
	return ""
}

// takenWithout are the names of the pools whose work a machine takes while
// the Node named gone is off.
func (p *placementPass) takenWithout(gone string, in PlacementInCluster) map[string]bool {
	views := p.machineViews(in)
	on := map[string]bool{}
	for i, n := range p.nodes {
		views[i].On = views[i].On && n.Metadata.Name != gone
		on[views[i].Name] = views[i].On
	}
	place := topology.Place(p.poolViews(), views)
	out := map[string]bool{}
	for _, m := range place.Machines {
		if !on[m.Name] {
			continue
		}
		for _, pool := range m.Serves {
			out[pool] = true
		}
		if !place.Split { // every machine is every pool
			for _, pool := range p.pools {
				out[pool.Metadata.Name] = true
			}
		}
	}
	return out
}

// NodeAlertText names the apps a machine's failure affects, for its alert; ""
// when there's none, or it can't be read.
func (f *Failures) NodeAlertText(ctx context.Context, node string, name func(deployment string) string) string {
	apps, err := f.Apps(ctx)
	if err != nil {
		return ""
	}
	var down, on []string
	for _, a := range apps {
		if a.Now == nil || !slices.Contains(a.Now.Machines, node) {
			continue
		}
		if n := name(a.Deployment); n == "" {
			continue
		} else if a.Now.Down {
			down = append(down, n+" ("+afterName(a.Now.Text)+")")
		} else {
			on = append(on, n)
		}
	}
	var out []string
	if len(down) > 0 {
		out = append(out, "Apps that are down: "+nameList(down))
	}
	if len(on) > 0 {
		out = append(out, "Apps that go on with fewer copies: "+nameList(on))
	}
	return strings.Join(out, ". ")
}

// afterName is the text less its first sentence, which names the machine.
func afterName(text string) string {
	_, rest, ok := strings.Cut(text, ". ")
	if !ok {
		return text
	}
	return strings.TrimSuffix(strings.ToLower(rest[:1])+rest[1:], ".")
}
