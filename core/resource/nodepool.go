package resource

import (
	"regexp"
	"strings"
	"time"
)

// KindNodePool is a group of machines that run the same sort of work (spec
// 041 plan decision 1, ADR 0038; Azure: an AKS node pool). A machine is in
// exactly one.
const KindNodePool Kind = "NodePool"

// NodePoolRole is what a pool's machines run.
type NodePoolRole string

const (
	// PoolRoleControlPlane runs the cluster's control plane.
	PoolRoleControlPlane NodePoolRole = "controlPlane"
	// PoolRolePlatform runs the platform's own services. It's the only one
	// that ever lends its machines.
	PoolRolePlatform NodePoolRole = "platform"
	// PoolRoleApps runs apps and builds.
	PoolRoleApps NodePoolRole = "apps"
)

// The built-in pools' IDs: their names after "pool-", since an ID is unique
// among every kind and somebody's app may be called "apps". Every install has
// them (migration 0032), and they can't be deleted.
const (
	PoolControlPlane = "pool-control-plane"
	PoolPlatform     = "pool-platform"
	PoolApps         = "pool-apps"
)

// BuiltInPool reports whether id is a built-in pool's.
func BuiltInPool(id string) bool {
	return id == PoolControlPlane || id == PoolPlatform || id == PoolApps
}

// BuiltInPoolName is a built-in pool's name, from its ID.
func BuiltInPoolName(id string) string { return strings.TrimPrefix(id, "pool-") }

// NodePoolSpec is what a pool is for.
type NodePoolSpec struct {
	// Role never changes. Every pool a person makes is for apps.
	Role NodePoolRole `json:"role"`
	// Borrows says that while none of the pool's machines is on, its apps
	// run on the platform pool's; otherwise they wait. Only a pool for apps
	// may, and there's nothing to say which pool lends: no other ever does,
	// so neither the control plane nor a named pool can become a lender.
	Borrows bool `json:"borrows,omitempty"`
}

// NodePoolStatus is what the cluster has of the pool (spec 041 plan
// decisions 3, 13 and 14), kept by the placement reconciler.
type NodePoolStatus struct {
	Status
	// Machines counts the machines in the pool, and On those that are ready
	// and take new work.
	Machines int `json:"machines,omitempty"`
	On       int `json:"on,omitempty"`
	// Lenders are the Nodes that run the pool's apps while none of its own
	// is on.
	Lenders []string `json:"lenders,omitempty"`
	// Waits says why the pool's work can't start now, "" when it can.
	Waits string `json:"waits,omitempty"`
	// Waiting and Outside are work that found no machine, and work that
	// runs outside its pool; at most MaxPoolWork of each.
	Waiting []PoolWork `json:"waiting,omitempty"`
	Outside []PoolWork `json:"outside,omitempty"`
	// Returning is the pool's app that's going back to it now, after
	// borrowing: one at a time.
	Returning *PoolReturn `json:"returning,omitempty"`
	// Stayed are those that couldn't, and still run where they are; at most
	// MaxPoolWork.
	Stayed []PoolReturn `json:"stayed,omitempty"`
	// Rules is what the cluster holds of the rules that place work: they're
	// the whole cluster's, and said on the apps pool only.
	Rules string `json:"rules,omitempty"`
	// Strict: an app that wasn't given its pool is refused, on the apps
	// pool only.
	Strict bool `json:"strict,omitempty"`
	// PlacedSince is when machines first had different work, on the apps
	// pool only: what started before it was never given a pool.
	PlacedSince *time.Time `json:"placedSince,omitempty"`
}

// MaxPoolWork is how many pieces of work a pool's status names.
const MaxPoolWork = 20

// PoolReturn is an app on its way back to its pool, or one that stayed.
// Spread: it's in its pool, with all its copies on one machine, and is
// started again to have them on two.
type PoolReturn struct {
	// App is the cluster's name for it, namespace/name, and Deployment the
	// ID of the Deployment it is.
	App        string `json:"app"`
	Deployment string `json:"deployment,omitempty"`
	Spread     bool   `json:"spread,omitempty"`
	// At is when it began, or was given up.
	At time.Time `json:"at"`
	// Before is the mark of the restart before this one, to undo it, and
	// Version the app's once it was asked: another is somebody's deploy.
	// Asked: the cluster was, and didn't take it.
	Before  string `json:"before,omitempty"`
	Version string `json:"version,omitempty"`
	Asked   bool   `json:"asked,omitempty"`
	// Updated is how many new copies there are, and Since when the last one
	// began.
	Updated int32      `json:"updated,omitempty"`
	Since   *time.Time `json:"since,omitempty"`
	// Message says why it stayed. On one still going back, it's about to be
	// undone.
	Message string `json:"message,omitempty"`
}

// PoolWork is one running copy of an app or a service that isn't where its
// pool would have it.
type PoolWork struct {
	// Name is the cluster's: namespace/name.
	Name string `json:"name"`
	// Node is the machine it's on, "" while it waits.
	Node    string    `json:"node,omitempty"`
	Reason  string    `json:"reason"`
	Message string    `json:"message"`
	Started time.Time `json:"started"`
}

// Why work is outside its pool, or waits.
const (
	// PoolWorkBorrowed: it ran on a machine that lent, and hasn't gone back.
	PoolWorkBorrowed = "Borrowed"
	// PoolWorkEarlier: it started before machines had pools.
	PoolWorkEarlier = "StartedBeforePools"
	// PoolWorkUnplaced: it started while the rules that place work failed or
	// were gone.
	PoolWorkUnplaced = "StartedWithoutItsPool"
	// PoolWorkNoPriority: it's in its pool, without its priority.
	PoolWorkNoPriority = "WithoutItsPriority"
	// PoolWorkMoved: its machine changed pool, and it stayed.
	PoolWorkMoved = "PoolChanged"
	// PoolWorkWaiting: no machine takes it.
	PoolWorkWaiting = "Waiting"
)

// PoolWorkAlertAfter is how long work may be without its pool or its
// priority before an alert says so.
const PoolWorkAlertAfter = 10 * time.Minute

// NeedsAttention reports work that should have been placed and wasn't, for
// longer than PoolWorkAlertAfter.
func (w PoolWork) NeedsAttention(now time.Time) bool {
	return (w.Reason == PoolWorkUnplaced || w.Reason == PoolWorkNoPriority) && now.Sub(w.Started) >= PoolWorkAlertAfter
}

type NodePool = Resource[NodePoolSpec, NodePoolStatus]

// NodePoolKey is a pool's unique key: its name.
func NodePoolKey(p NodePool) string { return p.Metadata.Name }

// poolNameRE is a name the cluster's labels and taints can carry.
var poolNameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$`)

// ValidateNodePool checks a pool.
func ValidateNodePool(m Metadata, s NodePoolSpec) error {
	if !poolNameRE.MatchString(m.Name) {
		return invalid("metadata.name: 1 to 40 lowercase letters, digits and hyphens, starting with a letter")
	}
	if len(m.OwnerRefs) > 0 {
		return invalid("metadata.ownerRefs: a pool belongs to the whole platform")
	}
	switch s.Role {
	case PoolRoleApps:
	case PoolRoleControlPlane, PoolRolePlatform:
		if s.Borrows {
			return invalid("spec.borrows: only a pool for apps borrows machines")
		}
	default:
		return invalid("spec.role: controlPlane, platform or apps")
	}
	return nil
}

// ValidatePoolRef checks the ID of a pool something names.
func ValidatePoolRef(id string) error {
	if !validRefID(id) {
		return invalid("pool: a NodePool's ID")
	}
	return nil
}

// PoolID is the pool the machine is in: the control plane's for a member of
// it, whatever Pool says, and the apps pool for a worker that names none
// (one that joined before pools existed). "" for a machine that never
// joined.
func (s NodeSpec) PoolID() string {
	switch {
	case s.Role == NodeRoleControlPlane:
		return PoolControlPlane
	case s.Role == "":
		return ""
	case s.Pool == "":
		return PoolApps
	}
	return s.Pool
}

// AppPool is the pool an app runs in: the one its Component asks for, else
// its Environment's, else the apps pool.
func AppPool(c ComponentSpec, e EnvironmentSpec) string {
	switch {
	case c.Pool != "":
		return c.Pool
	case e.Pool != "":
		return e.Pool
	}
	return PoolApps
}
