package reconcile

import (
	"context"
	"time"

	"github.com/serendip-infra/serendip-infra/core/topology"
)

// Placer is the Compute capability's part of node pools (spec 041 plan
// decisions 2, 3, 13 and 14; ADR 0038): the rules inside the cluster that
// send work to its pool, and how each machine is set up for its own. Like
// NodeCluster it takes the cluster's names for machines, and pools' names.
type Placer interface {
	// ReadPlacement answers how the machines are set up and where work
	// runs. It changes nothing.
	ReadPlacement(ctx context.Context) (PlacementInCluster, error)
	// Rules answers what the cluster holds of the rules, against those
	// strict asks for (topology.Placement.Strict). It changes nothing.
	Rules(ctx context.Context, strict bool) (PlacementRules, error)
	// EnsureRules makes the cluster hold the rules; those already right
	// aren't written. ErrProtectionNotAllowed when it isn't let.
	EnsureRules(ctx context.Context, strict bool) error
	// RemoveRules takes them away, for a cluster whose machines all do the
	// same work again. Rules already gone are fine.
	RemoveRules(ctx context.Context) error
	// SetMachine sets one machine up, and writes only what differs; changed
	// says it wrote. It leaves everything that isn't its own.
	SetMachine(ctx context.Context, m topology.MachineSetup) (changed bool, err error)
	// EvictOthers makes one pass at asking the work of other pools than
	// pools to leave the machine, by the cluster's eviction rules. Work with
	// a volume on the machine stays, and so does what was sent to this very
	// machine. remaining are those still leaving or held back.
	EvictOthers(ctx context.Context, machine string, pools []string) (remaining []PodRef, err error)
	// Rollout answers how app's copies are being replaced (PlacedWork.App).
	// It changes nothing. ErrNotInCluster when there's none by that name.
	Rollout(ctx context.Context, namespace, app string) (AppRollout, error)
	// Restart gives the app the mark of a restart. A new one replaces its
	// copies, each once the new one answers; the one it had before gives it
	// back the copies it had. version is the app's after it.
	Restart(ctx context.Context, namespace, app, marker string) (version string, err error)
}

// MachineReady is the cluster's word on a machine.
type MachineReady struct {
	Ready bool
	// Changed is when that last changed, by the cluster's clock.
	Changed time.Time
}

// PlacementRules is what the cluster holds of the rules.
type PlacementRules string

const (
	RulesInPlace PlacementRules = "InPlace"
	RulesMissing PlacementRules = "Missing"
	RulesChanged PlacementRules = "Changed"
	// RulesNotAvailable: this cluster can't have such rules.
	RulesNotAvailable PlacementRules = "NotAvailable"
	// RulesNotNeeded: every machine does the same work, so there are none.
	RulesNotNeeded PlacementRules = "NotNeeded"
)

// PlacementInCluster is what ReadPlacement answers.
type PlacementInCluster struct {
	// Machines are how the machines are set up now.
	Machines []topology.MachineSetup
	// Ready is, by machine, whether the cluster finds it ready.
	Ready map[string]MachineReady
	// Refuses is, by machine, a mark that keeps new work off it and that
	// isn't Serendip's. One without such a mark isn't in it.
	Refuses map[string]string
	// Volumes are, by machine, the pools whose work has a volume on its
	// disk, sorted.
	Volumes map[string][]string
	// Unpinned: a volume in use isn't tied to one machine, so its storage
	// may need any of them.
	Unpinned bool
	Work     []PlacedWork
}

// PlacedWork is one pod that a pool is for: not the cluster's own, nor one
// that runs on every machine.
type PlacedWork struct {
	Namespace, Name string
	// Component names the Component it runs, as the application platform
	// does; "" for the platform's own and for builds.
	Component string
	// Environment names the Environment the same way, and App is the name
	// of what makes its copies and can replace them one by one, "" for work
	// that has none.
	Environment, App string
	// Pool is the name of the pool it's for.
	Pool string
	// Machine is where it runs, "" while it waits, and Waiting then says
	// what the cluster waits for.
	Machine, Waiting string
	// Volume: it uses a volume. Fixed: it was sent to one machine by name.
	Volume, Fixed bool
	// Prefers: of the machines it may run on, it asks for its pool's first.
	Prefers bool
	// FilesOn is the machine whose disk its volume is on, "" when that isn't
	// one machine's only.
	FilesOn string
	// Ready: it answers. Spreads: it was asked to run apart from its app's
	// other copies.
	Ready, Spreads bool
	// Placed: it was given its pool when it was made; Prioritized: its
	// priority too.
	Placed, Prioritized bool
	Created             time.Time
	// Away is how long it stays on a machine that's gone before it's given
	// up there.
	Away time.Duration
}

// String is namespace/name.
func (w PlacedWork) String() string { return w.Namespace + "/" + w.Name }

// AppName is namespace/app, "" without one.
func (w PlacedWork) AppName() string {
	if w.App == "" {
		return ""
	}
	return w.Namespace + "/" + w.App
}
