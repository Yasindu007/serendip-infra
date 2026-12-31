package resource

import (
	"regexp"
	"strings"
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

type NodePoolStatus struct {
	Status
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
