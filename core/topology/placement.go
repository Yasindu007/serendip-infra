package topology

import (
	"slices"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

// Placement (spec 041 plan decisions 1 to 3 and 13, ADR 0038): from the
// pools and the machines, how each machine must be set up in the cluster so
// that work goes to its pool. It decides; a provider writes it.

// PoolView is a pool as placement sees it.
type PoolView struct {
	ID, Name string
	Role     resource.NodePoolRole
	Borrows  bool
}

// MachineView is a joined machine as placement sees it.
type MachineView struct {
	// Name is the cluster's own name for the machine.
	Name string
	// Pool is the ID of the pool it's in (NodeSpec.PoolID).
	Pool    string
	Primary bool
	// On: it's ready and takes new work.
	On bool
	// Keeps are the names of the pools whose work has a volume on this
	// machine's disk.
	Keeps []string
	// Storage: volumes that aren't tied to one machine are in use, and
	// whether their storage runs behind the control plane's taint hasn't
	// been verified (RP-390).
	Storage bool
}

// MachineTaint is what keeps other work off a machine, whatever happens to
// the rules that place work.
type MachineTaint string

const (
	// TaintNone: other work isn't kept off by the machine itself.
	TaintNone MachineTaint = ""
	// TaintControlPlane keeps everything off that doesn't say it runs
	// beside the control plane.
	TaintControlPlane MachineTaint = "controlPlane"
	// TaintPool keeps everything off that doesn't ask for the machine's
	// pool.
	TaintPool MachineTaint = "pool"
)

// MachineSetup is how one machine is set up.
type MachineSetup struct {
	Name string
	// Pool is its pool's name; "" writes nothing about pools, and takes
	// away what was written.
	Pool    string
	Primary bool
	// Serves are the pools it takes work from; Keeps those whose work with
	// a volume may run here. Both are pools' names, sorted.
	Serves, Keeps []string
	Taint         MachineTaint
}

// Placement is how work is placed.
type Placement struct {
	// Split: machines have different work. False on one machine, and on
	// control-plane machines alone: they're every pool, and no rule is
	// needed.
	Split    bool
	Machines []MachineSetup
	// Strict: an app that wasn't given its pool must not start, because
	// nothing else would keep it off a machine it mustn't be on.
	Strict bool
	// Lenders are, by the ID of a pool that borrows now, the machines that
	// run its work.
	Lenders map[string][]string
}

// Place works out the placement.
//
// Only a machine in the platform pool ever lends. While that pool has no
// machine at all, the platform's own services run beside the control plane,
// which lends nothing to apps then.
func Place(pools []PoolView, machines []MachineView) Placement {
	byID := make(map[string]PoolView, len(pools))
	for _, p := range pools {
		byID[p.ID] = p
	}
	worker := func(m MachineView) bool { return byID[m.Pool].Role != resource.PoolRoleControlPlane }
	platformMachine := func(m MachineView) bool { return byID[m.Pool].Role == resource.PoolRolePlatform }
	out := Placement{Split: slices.ContainsFunc(machines, worker), Lenders: map[string][]string{}}
	hasPlatform := slices.ContainsFunc(machines, platformMachine)

	// A named pool's work starts on that pool's machines only, files or not
	// (plan decision 13).
	named := map[string]string{} // a named pool's name → its ID
	for _, p := range pools {
		if !resource.BuiltInPool(p.ID) {
			named[p.Name] = p.ID
		}
	}
	setups := make(map[string]*MachineSetup, len(machines))
	for _, m := range machines {
		s := &MachineSetup{Name: m.Name, Primary: out.Split && m.Primary}
		setups[m.Name] = s
		if !out.Split {
			continue
		}
		p := byID[m.Pool]
		s.Pool = p.Name
		s.Keeps = slices.DeleteFunc(slices.Clone(m.Keeps), func(pool string) bool {
			id, ok := named[pool]
			return ok && id != m.Pool
		})
		switch {
		case worker(m):
			s.Serves, s.Keeps = append(s.Serves, p.Name), append(s.Keeps, p.Name)
			if p.Role == resource.PoolRoleApps && !resource.BuiltInPool(p.ID) {
				s.Taint = TaintPool
			}
		case !hasPlatform:
			platform := byID[resource.PoolPlatform].Name
			s.Serves, s.Keeps = append(s.Serves, platform), append(s.Keeps, platform)
		case len(m.Keeps) == 0 && !m.Storage:
			// Work with a volume here couldn't start again behind a taint:
			// it goes on once nothing here has one (plan decision 9).
			s.Taint = TaintControlPlane
		}
	}

	for _, p := range pools {
		if p.Role != resource.PoolRoleApps || !out.Split && resource.BuiltInPool(p.ID) {
			continue
		}
		if slices.ContainsFunc(machines, func(m MachineView) bool { return m.Pool == p.ID && m.On }) {
			continue
		}
		if !p.Borrows {
			continue
		}
		for _, m := range machines {
			// Unsplit, every machine is the platform's too.
			if out.Split && !platformMachine(m) || !m.On {
				continue
			}
			s := setups[m.Name]
			s.Serves = append(s.Serves, p.Name)
			out.Lenders[p.ID] = append(out.Lenders[p.ID], m.Name)
		}
	}

	for _, m := range machines {
		s := setups[m.Name]
		s.Serves, s.Keeps = sortedSet(s.Serves), sortedSet(s.Keeps)
		out.Machines = append(out.Machines, *s)
	}
	slices.SortFunc(out.Machines, func(a, b MachineSetup) int { return compare(a.Name, b.Name) })
	if out.Split {
		apps := byID[resource.PoolApps]
		out.Strict = !apps.Borrows || slices.ContainsFunc(machines, func(m MachineView) bool {
			return !worker(m) && setups[m.Name].Taint == TaintNone
		})
	}
	return out
}

func compare(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// sortedSet is s sorted, each once, nil when empty.
func sortedSet(s []string) []string {
	if len(s) == 0 {
		return nil
	}
	s = slices.Clone(s)
	slices.Sort(s)
	return slices.Compact(s)
}
