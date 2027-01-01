package resource

import (
	"slices"
	"time"
)

// KindTopologyPlan is a recommended change of node roles: ordered steps,
// approved once, run one at a time with each checked before the next
// (spec 031 plan decisions 2 and 11). The planner proposes; only an
// executed apply Approval runs it. Azure: an Advisor recommendation,
// applied as a deployment after its what-if.
const KindTopologyPlan Kind = "TopologyPlan"

// PlanGoal is what a plan achieves.
type PlanGoal string

const (
	// PlanGoalHA: three control-plane members.
	PlanGoalHA PlanGoal = "ha"
	// PlanGoalOddMembers: back to an odd number of control-plane members
	// after a removal.
	PlanGoalOddMembers PlanGoal = "oddMembers"
	// PlanGoalRemoveBundledIngress: the cluster's bundled ingress
	// controller, which Serendip doesn't use, removed from every
	// control-plane member, the gateway definitions kept (spec 037).
	PlanGoalRemoveBundledIngress PlanGoal = "removeBundledIngress"
	// PlanGoalReplicatedStorage: every machine set up for the installed
	// replicated storage package (spec 032 T016).
	PlanGoalReplicatedStorage PlanGoal = "prepareReplicatedStorage"
	// PlanGoalMoveServices: the platform's own services, with their files,
	// on a machine of the platform pool (spec 041 plan decision 9).
	PlanGoalMoveServices PlanGoal = "movePlatformServices"
	// PlanGoalDeleteOldVolumes: the volumes a move left behind, deleted.
	PlanGoalDeleteOldVolumes PlanGoal = "deleteOldVolumes"
)

var planGoals = []PlanGoal{PlanGoalHA, PlanGoalOddMembers, PlanGoalRemoveBundledIngress, PlanGoalReplicatedStorage,
	PlanGoalMoveServices, PlanGoalDeleteOldVolumes}

// PlanAction is what one step does.
type PlanAction string

const (
	PlanSnapshotObjects  PlanAction = "snapshotObjects"
	PlanBackupDatastore  PlanAction = "backupDatastore"
	PlanConvertDatastore PlanAction = "convertDatastore"
	PlanCompareObjects   PlanAction = "compareObjects"
	// PlanRefreshWatchers restarts what ran through the conversion: the
	// new datastore's revisions start below the old one's, so a watch
	// resumed across it sees nothing (plan Amendment 2, T026 F11).
	PlanRefreshWatchers  PlanAction = "refreshWatchers"
	PlanJoinControlPlane PlanAction = "joinControlPlane"
	// PlanDrain empties a worker before its own promotion, while the
	// cluster doesn't yet depend on two members (spec 041 T008).
	PlanDrain      PlanAction = "drain"
	PlanPromote    PlanAction = "promote"
	PlanDemote     PlanAction = "demote"
	PlanRemove     PlanAction = "remove"
	PlanFinalCheck PlanAction = "finalCheck"
	// PlanClaimDefinitions makes Serendip the gateway definitions' only
	// owner, marked to be kept when another owner uninstalls (spec 037).
	PlanClaimDefinitions PlanAction = "claimDefinitions"
	// PlanDisableBundledIngress turns the bundled ingress controller off
	// on one control-plane member (spec 037).
	PlanDisableBundledIngress PlanAction = "disableBundledIngress"
	// PlanPrepareReplicatedStorage sets one machine up for the replicated
	// storage package (spec 032 T016).
	PlanPrepareReplicatedStorage PlanAction = "prepareReplicatedStorage"
	// PlanBackupPlatform makes a platform backup, and waits until it's in
	// the vault.
	PlanBackupPlatform PlanAction = "backupPlatform"
	// PlanMoveService stops one platform service, copies its volumes to the
	// step's Node, and starts it there.
	PlanMoveService PlanAction = "moveService"
	// PlanMoveWorkers has the platform's work without files start again in
	// the platform pool, each new copy before the old one goes.
	PlanMoveWorkers PlanAction = "moveWorkers"
	// PlanCheckServices checks that the services are where the plan put them.
	PlanCheckServices PlanAction = "checkServices"
	// PlanDeleteOldVolumes deletes the volumes a service left on the step's
	// Node, for good.
	PlanDeleteOldVolumes PlanAction = "deleteOldVolumes"
)

var planActions = []PlanAction{PlanSnapshotObjects, PlanBackupDatastore, PlanConvertDatastore,
	PlanCompareObjects, PlanRefreshWatchers, PlanJoinControlPlane, PlanDrain, PlanPromote, PlanDemote, PlanRemove, PlanFinalCheck,
	PlanClaimDefinitions, PlanDisableBundledIngress, PlanPrepareReplicatedStorage,
	PlanBackupPlatform, PlanMoveService, PlanMoveWorkers, PlanCheckServices, PlanDeleteOldVolumes}

// clusterWide are the actions that read the whole cluster and act on no
// one Node; every other action names its Node.
var clusterWide = []PlanAction{PlanSnapshotObjects, PlanCompareObjects, PlanRefreshWatchers, PlanFinalCheck, PlanClaimDefinitions,
	PlanBackupPlatform, PlanMoveWorkers, PlanCheckServices}

// ofService are the actions on one platform service.
var ofService = []PlanAction{PlanMoveService, PlanDeleteOldVolumes}

// PlanStep is one step, as reviewed.
type PlanStep struct {
	N      int        `json:"n"`
	Action PlanAction `json:"action"`
	// NodeID is the Node the step acts on, when it acts on one.
	NodeID string `json:"nodeId,omitempty"`
	// Service is the platform service the step acts on, when it acts on one.
	Service string `json:"service,omitempty"`
	// Volumes are the cluster's names of the volumes a deletion deletes:
	// these and no others.
	Volumes []string `json:"volumes,omitempty"`
	Why     string   `json:"why"`
	Risk    string   `json:"risk,omitempty"`
	Check   string   `json:"check"`
}

// TopologyPlanSpec is the plan as the planner wrote it.
type TopologyPlanSpec struct {
	Goal  PlanGoal   `json:"goal"`
	Steps []PlanStep `json:"steps"`
	// InventoryVersion is a digest of the inventory the plan was made
	// from: a plan for an inventory that has moved on is superseded.
	InventoryVersion string `json:"inventoryVersion"`
}

// PlanPhase is where a plan is.
type PlanPhase string

const (
	PlanProposed   PlanPhase = "Proposed"
	PlanApproved   PlanPhase = "Approved"
	PlanRunning    PlanPhase = "Running"
	PlanSucceeded  PlanPhase = "Succeeded"
	PlanFailed     PlanPhase = "Failed"
	PlanSuperseded PlanPhase = "Superseded"
)

// StepResult is how one step went.
type StepResult struct {
	N          int       `json:"n"`
	Phase      string    `json:"phase"` // Running, Succeeded, Failed
	StartedAt  time.Time `json:"startedAt,omitzero"`
	FinishedAt time.Time `json:"finishedAt,omitzero"`
	Message    string    `json:"message,omitempty"`
}

// TopologyPlanStatus is recorded by the server.
type TopologyPlanStatus struct {
	Status
	Phase PlanPhase `json:"phase"`
	// Current is the step running or last run.
	Current int          `json:"current,omitempty"`
	Steps   []StepResult `json:"steps,omitempty"`
	// ClusterState says, after a failure, what state the cluster is in
	// and what to do (never undone automatically).
	ClusterState string `json:"clusterState,omitempty"`
	// Baseline is the cluster objects Serendip manages, as the plan
	// found them before it changed anything: the conversion and the
	// final check compare against it.
	Baseline []ClusterObject `json:"baseline,omitempty"`
	// Backup is where the datastore's backup was written on the primary
	// (the way back after a failed conversion).
	Backup string `json:"backup,omitempty"`
	// PlatformBackup is the PlatformRecoveryPoint a move started with.
	PlatformBackup string `json:"platformBackup,omitempty"`
	// Moves are how each service's move went, in the order they ran.
	Moves []ServiceMove `json:"moves,omitempty"`
}

// MovePhase is how far a service's move got.
type MovePhase string

const (
	// MoveCopying: the service is stopped and its files are copied. The old
	// volumes are still its own.
	MoveCopying MovePhase = "Copying"
	// MoveSwitching: every copy was checked, and the service's claims are
	// being given the new volumes.
	MoveSwitching MovePhase = "Switching"
	// MoveStarting: the service starts on the new volumes.
	MoveStarting MovePhase = "Starting"
	// MoveReturning: it never served from the new volumes, and is going back
	// to the old ones.
	MoveReturning MovePhase = "Returning"
	// MoveDone: it serves from the new volumes.
	MoveDone MovePhase = "Moved"
	// MoveReturned: it's where it was.
	MoveReturned MovePhase = "Returned"
	// MoveUnsure: it has the new volumes and doesn't serve, and it may have
	// served while nobody looked. Both sets of files are kept, and a person
	// decides.
	MoveUnsure MovePhase = "Unsure"
)

// ServiceMove is one service's move.
type ServiceMove struct {
	// N is the plan's step.
	N       int       `json:"n"`
	Service string    `json:"service"`
	Phase   MovePhase `json:"phase"`
	// Files and Bytes are what was copied and found the same on both sides.
	Files int64 `json:"files,omitempty"`
	Bytes int64 `json:"bytes,omitempty"`
	// StoppedAt and ServingAt are the interruption: from the request to stop
	// until it was seen to serve.
	StoppedAt time.Time `json:"stoppedAt,omitzero"`
	ServingAt time.Time `json:"servingAt,omitzero"`
	// Message says why it went back.
	Message string `json:"message,omitempty"`
}

// ClusterObject names one cluster object, with the ID that tells a
// re-created object from the original.
type ClusterObject struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

// Step result phases.
const (
	StepRunning   = "Running"
	StepSucceeded = "Succeeded"
	StepFailed    = "Failed"
)

type TopologyPlan = Resource[TopologyPlanSpec, TopologyPlanStatus]

var planMoves = map[PlanPhase][]PlanPhase{
	PlanProposed: {PlanApproved, PlanSuperseded},
	PlanApproved: {PlanRunning, PlanSuperseded},
	PlanRunning:  {PlanSucceeded, PlanFailed},
}

// PlanTransition checks a phase change. A running plan finishes, it is
// never superseded mid-way.
func PlanTransition(from, to PlanPhase) error {
	if slices.Contains(planMoves[from], to) {
		return nil
	}
	return invalid("a plan can't move from %q to %q", from, to)
}

const (
	// MaxPlanSteps bounds a plan.
	MaxPlanSteps = 20
	// MaxPlanTextLen bounds a step's why, risk and check.
	MaxPlanTextLen = 1024
)

// ValidateTopologyPlan checks a plan as the planner writes it.
func ValidateTopologyPlan(m Metadata, s TopologyPlanSpec) error {
	if len(m.OwnerRefs) != 0 {
		return invalid("metadata.ownerRefs: a plan belongs to the platform (no owner)")
	}
	if !slices.Contains(planGoals, s.Goal) {
		return invalid("goal: ha, oddMembers, removeBundledIngress, prepareReplicatedStorage, movePlatformServices or deleteOldVolumes")
	}
	if len(s.Steps) == 0 || len(s.Steps) > MaxPlanSteps {
		return invalid("steps: 1 to %d", MaxPlanSteps)
	}
	if s.InventoryVersion == "" {
		return invalid("inventoryVersion is required")
	}
	for i, st := range s.Steps {
		if st.N != i+1 {
			return invalid("steps[%d].n: steps are numbered 1, 2, 3, … in order", i)
		}
		if !slices.Contains(planActions, st.Action) {
			return invalid("steps[%d].action: %q is not a plan action", i, st.Action)
		}
		if err := refID("nodeId", st.NodeID, false); err != nil {
			return err
		}
		if wide := slices.Contains(clusterWide, st.Action); wide != (st.NodeID == "") {
			if wide {
				return invalid("steps[%d].nodeId: %s acts on the whole cluster, not one Node", i, st.Action)
			}
			return invalid("steps[%d].nodeId: %s needs the Node it acts on", i, st.Action)
		}
		if (st.Service != "") != slices.Contains(ofService, st.Action) {
			return invalid("steps[%d].service: only %s and %s name a service, and they must", i, PlanMoveService, PlanDeleteOldVolumes)
		}
		if !validText(st.Service, MaxPlanTextLen) {
			return invalid("steps[%d].service: at most %d characters", i, MaxPlanTextLen)
		}
		if (len(st.Volumes) > 0) != (st.Action == PlanDeleteOldVolumes) {
			return invalid("steps[%d].volumes: only %s names volumes, and it must", i, PlanDeleteOldVolumes)
		}
		if err := plainText("why", st.Why, MaxPlanTextLen); err != nil {
			return err
		}
		if err := plainText("check", st.Check, MaxPlanTextLen); err != nil {
			return err
		}
		if !validText(st.Risk, MaxPlanTextLen) {
			return invalid("steps[%d].risk: at most %d characters", i, MaxPlanTextLen)
		}
	}
	return nil
}
