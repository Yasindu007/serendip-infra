package topology

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

// ServicePlace is one of the platform's own services that has files, and the
// machine they're on.
type ServicePlace struct {
	// Name never changes. Title is what people call it, and Interrupts says
	// what they miss while it's stopped.
	Name, Title, Interrupts string
	Machine                 string
}

// OldVolumes are the volumes a service's move left on a machine.
type OldVolumes struct {
	Service ServicePlace
	// Machine is where the old volumes are; Service.Machine is where the
	// service runs now.
	Machine string
	Volumes []string
	// Copy: they're the copy from a move that failed after the service was
	// started on it, and not the files from before a move.
	Copy bool
}

// PlanMoveServices plans the platform's services onto the platform pool
// (spec 041 plan decision 9): a backup, then one service at a time in the
// order given, then the work without files.
//
// They all go to one machine, also when the pool has more: with each of them
// running once, losing either of two machines would stop something, and
// losing the one they aren't on stops nothing.
func PlanMoveServices(inv Inventory, services []ServicePlace) (resource.TopologyPlanSpec, error) {
	none := resource.TopologyPlanSpec{}
	pool := slices.DeleteFunc(slices.Clone(inv.Nodes), func(n NodeView) bool {
		return n.Role == resource.NodeRoleControlPlane || n.Pool != resource.PoolPlatform
	})
	if len(pool) == 0 {
		return none, ErrNothingToPlan
	}
	on := map[string]int{}
	var move []ServicePlace
	for _, s := range services {
		if slices.ContainsFunc(pool, func(n NodeView) bool { return n.ID == s.Machine }) {
			on[s.Machine]++
		} else {
			move = append(move, s)
		}
	}
	if len(move) == 0 {
		return none, ErrNothingToPlan
	}
	// The machine that has some already, whatever its health now: a plan
	// that went elsewhere while it's away would spread them over two.
	slices.SortFunc(pool, func(a, b NodeView) int { return cmp.Or(on[b.ID]-on[a.ID], byStrength(a, b)) })
	to := pool[0]
	if to.Cordoned {
		return none, refuse("%s is cordoned, so nothing can start on it", to.ID)
	}
	if !to.Healthy {
		return none, &Refusal{Reason: to.ID + " isn't healthy", unhealthy: true}
	}
	for _, s := range move {
		if n, ok := find(inv.Nodes, s.Machine); !ok || !n.Healthy {
			return none, &Refusal{Reason: fmt.Sprintf("the files of %s are on %s, which isn't healthy", s.Title, s.Machine), unhealthy: true}
		}
	}

	var s steps
	s.add(resource.PlanBackupPlatform, "",
		"a way back whatever happens to the files: Serendip's own records, its secrets and its sign-in, in the vault",
		"Secrets and sign-in stop for the seconds their files are copied; logs, metrics and images aren't in a platform backup",
		"the backup is in the vault, and both services serve again")
	for _, v := range move {
		s.service(resource.PlanMoveService, to.ID, v.Name, nil,
			fmt.Sprintf("%s has its files on %s, and belongs on the platform's own machine", v.Title, v.Machine),
			fmt.Sprintf("it's stopped while its files are copied: %s. Nothing else stops. If the copy fails it starts again where it was", v.Interrupts),
			fmt.Sprintf("every file is the same on both machines, and it serves from %s. Its old files stay on %s until you have them deleted", to.ID, v.Machine))
	}
	s.add(resource.PlanMoveWorkers, "",
		"the platform's other parts have no files: they start again in the platform pool",
		"none: each new copy answers before the old one stops",
		"each of them runs on a machine of the platform pool, or is named")
	s.add(resource.PlanCheckServices, "",
		"the end state",
		"none: it only reads",
		"every service serves, from the platform pool")
	return resource.TopologyPlanSpec{Goal: resource.PlanGoalMoveServices, Steps: s, InventoryVersion: inv.Version}, nil
}

// PlanDeleteOldVolumes plans the deletion of what moves left behind.
func PlanDeleteOldVolumes(inv Inventory, old []OldVolumes) (resource.TopologyPlanSpec, error) {
	var s steps
	for _, o := range old {
		n, ok := find(inv.Nodes, o.Machine)
		if !ok || !n.Healthy || len(s) == resource.MaxPlanSteps {
			continue // it waits for its machine: the files can't be deleted without it
		}
		vs := slices.Sorted(slices.Values(o.Volumes))
		what := "its files from before it moved"
		if o.Copy {
			what = "a copy from a move that failed. It was started on them, so they may hold changes that are nowhere else"
		}
		s.service(resource.PlanDeleteOldVolumes, o.Machine, o.Service.Name, vs,
			fmt.Sprintf("%s runs on %s, and these are %s", o.Service.Title, o.Service.Machine, what),
			"they're deleted for good: this copy can't be used to go back any more",
			fmt.Sprintf("%s serves from its own volumes, which aren't these, before anything is deleted; then the volumes are gone", o.Service.Title))
	}
	if len(s) == 0 {
		return resource.TopologyPlanSpec{}, ErrNothingToPlan
	}
	return resource.TopologyPlanSpec{Goal: resource.PlanGoalDeleteOldVolumes, Steps: s, InventoryVersion: inv.Version}, nil
}

func (s *steps) service(a resource.PlanAction, node, service string, volumes []string, why, risk, check string) {
	s.add(a, node, why, risk, check)
	(*s)[len(*s)-1].Service, (*s)[len(*s)-1].Volumes = service, volumes
}

// How long a service is away for its move, measured with spec 041 T009: the
// stop, the switch and the start, and then its files. The rate is for two
// reads and a copy of them over the machines' network, on the slow side.
const (
	moveOverhead       = 40 * time.Second
	moveBytesPerSecond = 20 << 20
)

// MoveTime is about how long a service with this much data is away. It's an
// estimate, and said to be one.
func MoveTime(bytes int64) time.Duration {
	return moveOverhead + time.Duration(bytes/moveBytesPerSecond)*time.Second
}

// MoveLimit is how long a service's files may take to copy before the move
// gives up, and the service starts where it was.
func MoveLimit(bytes int64) time.Duration { return 2*time.Minute + 4*MoveTime(bytes) }

// ServiceSize is a service and how much data it has; negative when that
// couldn't be read.
type ServiceSize struct {
	Service ServicePlace
	Bytes   int64
}

// MoveConsequence is what the move's approval says: each service with its
// interruption, and what still stops with one machine afterwards
// (constitution 6).
func MoveConsequence(inv Inventory, to string, move []ServiceSize, staying []string) string {
	var each []string
	for _, m := range move {
		t := "its size couldn't be read, so how long isn't known"
		if m.Bytes >= 0 {
			t = fmt.Sprintf("%s of files, about %s", sizeText(m.Bytes), MoveTime(m.Bytes).Round(10*time.Second))
		}
		each = append(each, fmt.Sprintf("%s, from %s (%s): %s", m.Service.Title, m.Service.Machine, t, m.Service.Interrupts))
	}
	slices.Sort(staying)
	primary := "the first machine"
	if p, ok := primaryOf(inv.Nodes); ok {
		primary = p.ID
	}
	out := fmt.Sprintf("Each service moves to %s and is away once, one after the other: %s. The platform backup before it stops Secrets and sign-in once more, for seconds. "+
		"Apps keep running, and so does the gateway.", to, strings.Join(each, "; "))
	out += fmt.Sprintf(" This isn't high availability: each service still runs once. Afterwards losing %s stops all of them, sign-in and secrets too, until it's back, "+
		"and losing %s stops Serendip and the gateway.", to, primary)
	if len(staying) > 0 {
		out += " Not moved: " + strings.Join(staying, ", ") + "."
	}
	return out + " The old files stay where they are until you approve their deletion, and take up their space until then."
}

func sizeText(b int64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%d MiB", b>>20)
	}
	return "under 1 MiB"
}
