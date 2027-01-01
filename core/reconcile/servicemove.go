package reconcile

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/graph"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// Moving the platform's own services to the platform pool (spec 041 plan
// decision 9), and deleting what a move leaves.
//
// The planner proposes the move while a service's files are outside the
// pool, and the deletion while old volumes are kept. Each waits for its own
// Approval, like every plan.
//
// A service's files are copied while it's stopped. Until every copy was
// checked, its claims are the old volumes': whatever stops the move, the
// service starts where it was. From the switch on, the cluster itself holds
// what's needed to finish it (VolumeMover), so a restart of Serendip in
// between can't start the service on half of it. The old volumes are kept.

// MovableService is one of the platform's own services that has files.
type MovableService struct {
	// Name never changes. Title and Interrupts are for people
	// (topology.ServicePlace).
	Name, Title, Interrupts string
	// Gate is the name it's held under while it moves (ServiceGate): its
	// own, or its package's.
	Gate   string
	Keeper StateKeeper
	// Stays says why it isn't moved, "" when it is.
	Stays string
}

// VolumeMove is one service's move between two machines, by the cluster's
// names for them.
type VolumeMove struct {
	Service  string
	Volumes  []StateVolume
	From, To string
}

// MoveReady is what preparing a move found.
type MoveReady struct {
	// Ready: everything that can be done while the service runs is done.
	// Waiting says what isn't yet.
	Ready   bool
	Waiting string
	// Bytes are the files to copy.
	Bytes int64
}

// ErrMoveRefused marks a move that can't be made as things are: no room on
// the machine, or a volume that can't be moved. Its text is for people.
var ErrMoveRefused = errors.New("the move can't be made")

// VolumePlace is where a service's volumes are now.
type VolumePlace struct {
	// Found: they exist. Local: each is on one machine's disk, and Machine
	// is that machine when it's the same for all.
	Found, Local bool
	Machine      string
}

// SwitchState is which volumes a service's claims have.
type SwitchState string

const (
	// SwitchedNone: still the old ones, untouched.
	SwitchedNone SwitchState = "None"
	// SwitchedSome: it was begun, and has to be finished in one direction.
	SwitchedSome SwitchState = "Some"
	SwitchedAll  SwitchState = "All"
)

// KeptVolume is an old volume that a move left.
type KeptVolume struct {
	Service, Volume, Machine string
	// Copy: it's the copy of a move that failed after the service was
	// started on it.
	Copy bool
}

// VolumeMover copies a stopped service's volumes to another machine and
// gives the service the copies under the same names, so nothing that uses
// them has to change. Every call may be repeated, and continues from what
// the cluster shows.
type VolumeMover interface {
	Place(ctx context.Context, vs []StateVolume) (VolumePlace, error)
	// UsedBytes is how much they hold, when that can be read while the
	// service runs.
	UsedBytes(ctx context.Context, vs []StateVolume) (int64, bool)
	// PrepareMove makes the empty volumes on the other machine and what does
	// the copying, and checks that the files and the service fit there.
	PrepareMove(ctx context.Context, m VolumeMove) (MoveReady, error)
	// CopyVolumes copies every file and reads both sides back. It answers an
	// error unless they're the same, owners and modes too. The service must
	// be stopped.
	CopyVolumes(ctx context.Context, m VolumeMove) (files, bytes int64, err error)
	// Switched answers which volumes the service has.
	Switched(ctx context.Context, m VolumeMove) (SwitchState, error)
	// Switch takes one pass at giving the service the new volumes, or with
	// back the old ones. Before the first claim is touched the cluster is
	// told how to finish it. The service must be stopped.
	Switch(ctx context.Context, m VolumeMove, back bool) (done bool, err error)
	// EndMove removes what the move no longer needs. When the service has
	// the new volumes the old ones are marked as kept; when it has the old
	// ones a copy it never used is deleted, and one it did use is kept.
	EndMove(ctx context.Context, m VolumeMove) (done bool, err error)
	KeptVolumes(ctx context.Context) ([]KeptVolume, error)
	// DeleteKept deletes one kept volume with its files. It refuses any that
	// isn't one, or that a claim has.
	DeleteKept(ctx context.Context, volume string) (gone bool, err error)
}

// ServiceMoves is what moving the platform's services needs.
type ServiceMoves struct {
	// Services answers every service with files that this install has, in
	// the order to move them, before they're set up too.
	Services func(ctx context.Context) ([]MovableService, error)
	// Ready answers ErrProviderNotReady while they're being set up. Only a
	// move that was cut short goes on then: the set-up may wait for it. Nil
	// is always ready.
	Ready   func(ctx context.Context) error
	Volumes VolumeMover
	Gate    *ServiceGate
	Placer  Placer
	Pools   store.Store[resource.NodePoolSpec, resource.NodePoolStatus]
	// The platform backup a move starts with.
	BackupPolicies store.Store[resource.PlatformBackupPolicySpec, resource.PlatformBackupPolicyStatus]
	Backups        store.Store[resource.PlatformRecoveryPointSpec, resource.PlatformRecoveryPointStatus]
	Install        func(ctx context.Context) (string, error)
	Enqueue        func(graph.ResourceRef)
}

const (
	// moveWorkLimit ends a move's work whatever it's doing; each part has
	// its own, shorter limit.
	moveWorkLimit = 6 * time.Hour
	// moveStopLimit is how long a service may take to stop.
	moveStopLimit = 3 * time.Minute
	// movePrepareLimit is how long the preparation may take: two images to
	// fetch, and volumes to make. The service runs meanwhile.
	movePrepareLimit = 10 * time.Minute
	// moveWorkersLimit is for all of the work without files.
	moveWorkersLimit = 30 * time.Minute
	// moveSwitchLimit is how long giving the service its volumes may take.
	moveSwitchLimit = 5 * time.Minute
)

// moveServeLimit is how long a service may take to serve from its new
// volumes before it goes back. Tests shorten it.
var moveServeLimit = 5 * time.Minute

// The platform pool's condition on its services.
const (
	// PoolConditionServices is on the platform pool while it has a machine:
	// whether the platform's own services are on it.
	PoolConditionServices = "ServicesInPool"
	ReasonServicesInPool  = "InPool"
	ReasonServicesOutside = "Outside"
	// ReasonServicesNeedBackup: they can't be moved before platform backups
	// are set up.
	ReasonServicesNeedBackup = "PlatformBackupNeeded"
)

// servicesSeen is what the planner knows of the services.
type servicesSeen struct {
	all     []MovableService
	places  []topology.ServicePlace // those on one machine's disk
	staying []string                // the others, with why
}

func (s servicesSeen) place(name string) (topology.ServicePlace, bool) {
	i := slices.IndexFunc(s.places, func(p topology.ServicePlace) bool { return p.Name == name })
	if i < 0 {
		return topology.ServicePlace{}, false
	}
	return s.places[i], true
}

// seeServices reads where the services' files are, by Node name. A machine
// that's no Node keeps the cluster's name.
func (m *ServiceMoves) seeServices(ctx context.Context, nodes []resource.Node) (servicesSeen, error) {
	all, err := m.ready(ctx)
	if err != nil {
		return servicesSeen{}, err
	}
	out := servicesSeen{}
	for _, s := range all {
		at, err := m.Volumes.Place(ctx, s.Keeper.StateVolumes())
		if err != nil {
			return out, fmt.Errorf("where the files of %s are: %w", s.Title, err)
		}
		if !at.Found {
			continue
		}
		out.all = append(out.all, s)
		why := s.Stays
		if why == "" && (!at.Local || at.Machine == "") {
			why = "its files aren't on one machine's disk"
		}
		if why != "" {
			out.staying = append(out.staying, fmt.Sprintf("%s (%s)", s.Title, why))
			continue
		}
		out.places = append(out.places, topology.ServicePlace{Name: s.Name, Title: s.Title, Interrupts: s.Interrupts, Machine: nodeNameOf(nodes, at.Machine)})
	}
	return out, nil
}

// ready is Services once they're set up.
func (m *ServiceMoves) ready(ctx context.Context) ([]MovableService, error) {
	if m.Ready != nil {
		if err := m.Ready(ctx); err != nil {
			return nil, err
		}
	}
	return m.Services(ctx)
}

func nodeNameOf(nodes []resource.Node, clusterName string) string {
	for _, n := range nodes {
		if n.Status.ClusterName == clusterName && (n.Status.Phase == resource.NodeJoined || n.Status.Phase == resource.NodeDraining) {
			return n.Metadata.Name
		}
	}
	return clusterName
}

func keepPlans(plans []resource.TopologyPlan, desired map[string]resource.TopologyPlanSpec, goals ...resource.PlanGoal) {
	for _, p := range plans {
		if slices.Contains(goals, p.Spec.Goal) && (p.Status.Phase == resource.PlanProposed || p.Status.Phase == resource.PlanApproved) {
			desired[planKey(p.Spec)] = p.Spec
		}
	}
}

// wantServiceMoves adds the move and the deletion to desired when they're
// needed. What can't be read now changes nothing that's proposed already.
func (r *TopologyReconciler) wantServiceMoves(ctx context.Context, all []resource.Node, plans []resource.TopologyPlan, pi *planInventory,
	desired map[string]resource.TopologyPlanSpec) error {
	m := r.c.Moves
	if m == nil || changing(all, plans) {
		return nil
	}
	if !slices.ContainsFunc(pi.inv.Nodes, func(n topology.NodeView) bool {
		return n.Role == resource.NodeRoleWorker && n.Pool == resource.PoolPlatform
	}) {
		// Old volumes wait too: nothing says the service won't go back.
		return r.sayServices(ctx, resource.ConditionUnknown, "", "")
	}
	seen, err := m.seeServices(ctx, all)
	var kept []KeptVolume
	if err == nil {
		kept, err = m.Volumes.KeptVolumes(ctx)
	}
	if err != nil {
		keepPlans(plans, desired, resource.PlanGoalMoveServices, resource.PlanGoalDeleteOldVolumes)
		if !errors.Is(err, ErrProviderNotReady) {
			r.logf("serendipd: the platform's services can't be planned for now: %v", err)
		}
		return nil
	}
	pi.services, pi.kept = seen, kept

	spec, err := topology.PlanMoveServices(pi.inv, seen.places)
	switch {
	case errors.Is(err, topology.ErrNothingToPlan):
		msg := fmt.Sprintf("the platform's services run in the pool, one copy of each: %s", strings.Join(titlesOf(seen.places), ", "))
		if len(seen.staying) > 0 {
			msg += "; not moved: " + strings.Join(seen.staying, ", ")
		}
		err = r.sayServices(ctx, resource.ConditionTrue, ReasonServicesInPool, msg)
	case errors.Is(err, topology.ErrUnhealthy):
		// The plan stands once the machine is back.
		keepPlans(plans, desired, resource.PlanGoalMoveServices)
		err = r.sayServices(ctx, resource.ConditionFalse, ReasonServicesOutside, "the platform's services can't be moved to the pool now: "+reasonOf(err))
	case errors.Is(err, topology.ErrRefused):
		err = r.sayServices(ctx, resource.ConditionFalse, ReasonServicesOutside, "the platform's services can't be moved to the pool: "+reasonOf(err))
	case err == nil:
		outside := "outside the pool: " + strings.Join(outsideOf(spec, seen), ", ")
		var ok bool
		if _, ok, err = m.backupPolicy(ctx); err != nil {
			break
		}
		if !ok {
			err = r.sayServices(ctx, resource.ConditionFalse, ReasonServicesNeedBackup,
				outside+". Before they can be moved, set up platform backups and confirm that the recovery kit is saved")
			break
		}
		if spec, err = pi.withIDs(spec); err != nil {
			break
		}
		desired[planKey(spec)] = spec
		err = r.sayServices(ctx, resource.ConditionFalse, ReasonServicesOutside, outside+". A plan that moves them waits for your approval")
	}
	if err != nil {
		return err
	}

	// A move and a deletion aren't offered together: a service that still
	// has to move may need the room, and the person one decision at a time.
	if _, moving := desired[string(resource.PlanGoalMoveServices)]; moving {
		return nil
	}
	spec, err = topology.PlanDeleteOldVolumes(pi.inv, oldVolumes(kept, seen, all))
	if errors.Is(err, topology.ErrNothingToPlan) {
		return nil
	}
	if err == nil {
		spec, err = pi.withIDs(spec)
	}
	if err != nil {
		return err
	}
	desired[planKey(spec)] = spec
	return nil
}

func titlesOf(ps []topology.ServicePlace) []string {
	var out []string
	for _, p := range ps {
		out = append(out, fmt.Sprintf("%s on %s", p.Title, p.Machine))
	}
	return out
}

func outsideOf(spec resource.TopologyPlanSpec, seen servicesSeen) []string {
	var out []topology.ServicePlace
	for _, s := range spec.Steps {
		if p, ok := seen.place(s.Service); ok && s.Action == resource.PlanMoveService {
			out = append(out, p)
		}
	}
	return titlesOf(out)
}

// oldVolumes groups the kept volumes by service and machine, sorted, without
// those of a service that isn't there any more: nobody can say then that
// nothing needs them.
func oldVolumes(kept []KeptVolume, seen servicesSeen, nodes []resource.Node) []topology.OldVolumes {
	var out []topology.OldVolumes
	for _, k := range kept {
		place, ok := seen.place(k.Service)
		if !ok {
			continue
		}
		machine := nodeNameOf(nodes, k.Machine)
		i := slices.IndexFunc(out, func(o topology.OldVolumes) bool {
			return o.Service.Name == k.Service && o.Machine == machine && o.Copy == k.Copy
		})
		if i < 0 {
			out, i = append(out, topology.OldVolumes{Service: place, Machine: machine, Copy: k.Copy}), len(out)
		}
		out[i].Volumes = append(out[i].Volumes, k.Volume)
	}
	slices.SortFunc(out, func(a, b topology.OldVolumes) int {
		return strings.Compare(fmt.Sprint(a.Service.Name, "\x00", a.Machine, "\x00", a.Copy), fmt.Sprint(b.Service.Name, "\x00", b.Machine, "\x00", b.Copy))
	})
	return out
}

// sayServices keeps the platform pool's condition. An empty reason takes it
// away.
func (r *TopologyReconciler) sayServices(ctx context.Context, status resource.ConditionStatus, reason, message string) error {
	p, err := r.c.Moves.Pools.Get(ctx, resource.PoolPlatform)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	have := findCondition(p.Status.Conditions, PoolConditionServices)
	conds := slices.Clone(p.Status.Conditions)
	switch {
	case reason == "" && have == nil, have != nil && have.Status == status && have.Reason == reason && have.Message == message:
		return nil
	case reason == "":
		p.Status.Conditions = removeCondition(conds, PoolConditionServices)
	default:
		p.Status.Conditions = setCondition(conds, PoolConditionServices, status, reason, message, r.now().UTC())
	}
	if _, err := r.c.Moves.Pools.Update(ctx, p); err != nil && !errors.Is(err, store.ErrConflict) {
		return err
	}
	return nil
}

// backupPolicy is the platform's backup policy, once a person has saved the
// recovery kit of its vault.
func (m *ServiceMoves) backupPolicy(ctx context.Context) (resource.PlatformBackupPolicy, bool, error) {
	all, err := m.BackupPolicies.List(ctx, store.ListOptions{})
	if err != nil {
		return resource.PlatformBackupPolicy{}, false, fmt.Errorf("read the platform backup's policy: %w", err)
	}
	for _, p := range all {
		if p.Status.Kit != nil && p.Status.Kit.From.Vault == p.Spec.Vault {
			return p, true, nil
		}
	}
	return resource.PlatformBackupPolicy{}, false, nil
}

// moveConsequence is what the move's approval says.
func (r *TopologyReconciler) moveConsequence(ctx context.Context, spec resource.TopologyPlanSpec, pi planInventory) string {
	var move []topology.ServiceSize
	to := ""
	for _, s := range spec.Steps {
		if s.Action != resource.PlanMoveService {
			continue
		}
		for _, n := range pi.byName {
			if n.Metadata.ID == s.NodeID {
				to = n.Metadata.Name
			}
		}
		place, _ := pi.services.place(s.Service)
		size := topology.ServiceSize{Service: place, Bytes: -1}
		if i := slices.IndexFunc(pi.services.all, func(m MovableService) bool { return m.Name == s.Service }); i >= 0 {
			if b, ok := r.c.Moves.Volumes.UsedBytes(ctx, pi.services.all[i].Keeper.StateVolumes()); ok {
				size.Bytes = b
			}
		}
		move = append(move, size)
	}
	return topology.MoveConsequence(pi.inv, to, move, slices.Clone(pi.services.staying))
}

// deleteConsequence is what the deletion's approval says.
func deleteConsequence(spec resource.TopologyPlanSpec, pi planInventory) string {
	var each []string
	for _, s := range spec.Steps {
		title := s.Service
		if p, ok := pi.services.place(s.Service); ok {
			title = p.Title
		}
		for _, n := range pi.byName {
			if n.Metadata.ID == s.NodeID {
				text := fmt.Sprintf("%s on %s (%s)", title, n.Metadata.Name, countNoun(len(s.Volumes), "volume"))
				if slices.ContainsFunc(pi.kept, func(k KeptVolume) bool { return k.Copy && slices.Contains(s.Volumes, k.Volume) }) {
					text += ", a copy from a move that failed, which may hold changes that are nowhere else"
				}
				each = append(each, text)
			}
		}
	}
	return "These files, which no service uses any more, are deleted for good: " + strings.Join(each, ", ") +
		". Nothing stops. Check first that people can sign in, that secrets, logs and images are there, and that apps work: " +
		"afterwards the only other copy is the last platform backup, which has no logs, metrics or images."
}

// backupPlatform makes a platform backup, and waits for its end.
func (r *TopologyReconciler) backupPlatform(ctx context.Context, p *resource.TopologyPlan) (stepOutcome, error) {
	m := r.c.Moves
	if p.Status.PlatformBackup == "" {
		policy, ok, err := m.backupPolicy(ctx)
		if err != nil {
			return stepOutcome{}, err
		}
		if !ok {
			return stepFailed("platform backups aren't set up, or nobody has confirmed the recovery kit of their vault"), nil
		}
		install, err := m.Install(ctx)
		if err != nil {
			return stepOutcome{}, err
		}
		b := resource.NewPlatformRecoveryPoint(policy.Spec.Vault, install, false, r.now())
		b.Status.RequestedBy = &resource.ApprovalActor{Actor: ActorName}
		b.Status.StopDecision = "the approval of topology plan " + p.Metadata.ID
		if err := resource.ValidatePlatformRecoveryPoint(b.Metadata, b.Spec); err != nil {
			return stepOutcome{}, err
		}
		made, err := m.Backups.Create(ctx, b)
		if err != nil {
			return stepOutcome{}, fmt.Errorf("asking for a platform backup: %w", err)
		}
		p.Status.PlatformBackup = made.Metadata.ID
		return going("platform backup %s asked for", made.Metadata.Name), nil
	}
	b, err := m.Backups.Get(ctx, p.Status.PlatformBackup)
	if errors.Is(err, store.ErrNotFound) {
		return stepFailed("the platform backup was deleted before it ended"), nil
	}
	if err != nil {
		return stepOutcome{}, err
	}
	switch {
	case b.Status.Phase == resource.PlatformBackupFailed:
		why := "its page says why"
		if c := findCondition(b.Status.Conditions, conditionReady); c != nil {
			why = c.Message
		}
		return stepFailed("platform backup %s failed: %s", b.Metadata.Name, why), nil
	case b.Status.Phase != resource.PlatformBackupSucceeded || !b.Status.Settled:
		// Settled: its pods are gone, and the services serve again.
		return going("platform backup %s: %s", b.Metadata.Name, strings.ToLower(string(b.Status.Phase))), nil
	}
	return stepDone("platform backup %s is in the vault", b.Metadata.Name), nil
}

// moveOf is the record of step n's move, or nil.
func moveOf(p *resource.TopologyPlan, n int) *resource.ServiceMove {
	for i := range p.Status.Moves {
		if p.Status.Moves[i].N == n {
			return &p.Status.Moves[i]
		}
	}
	return nil
}

func moveHolder(planID string) string { return "plan " + planID }

// moveService takes one pass at a service's move. What happens while the
// service is stopped is moveWork's, and this only starts it, also after a
// restart of Serendip, and reads how it ended.
func (r *TopologyReconciler) moveService(ctx context.Context, p *resource.TopologyPlan, s resource.PlanStep, res resource.StepResult) (stepOutcome, error) {
	m := r.c.Moves
	rec := moveOf(p, s.N)
	list := m.ready
	if rec != nil {
		list = m.Services
	}
	all, err := list(ctx)
	if errors.Is(err, ErrProviderNotReady) {
		return going("waiting for the platform's services to be set up"), nil
	}
	if err != nil {
		return stepOutcome{}, err
	}
	i := slices.IndexFunc(all, func(v MovableService) bool { return v.Name == s.Service })
	if i < 0 {
		return stepFailed("%s isn't installed any more", s.Service), nil
	}
	svc := all[i]
	if rec != nil {
		switch rec.Phase {
		case resource.MoveDone:
			m.Gate.Release(moveHolder(p.Metadata.ID))
			return stepDone("%s serves from its new files: %d files, %d MiB, each the same on both sides; it was away for %s",
				svc.Title, rec.Files, rec.Bytes>>20, rec.ServingAt.Sub(rec.StoppedAt).Round(time.Second)), nil
		case resource.MoveUnsure:
			m.Gate.Release(moveHolder(p.Metadata.ID))
			return stepFailed("%s: %s", svc.Title, rec.Message), nil
		case resource.MoveReturned:
			m.Gate.Release(moveHolder(p.Metadata.ID))
			away := ""
			if !rec.ServingAt.IsZero() {
				away = fmt.Sprintf(" It was away for %s.", rec.ServingAt.Sub(rec.StoppedAt).Round(time.Second))
			}
			return stepFailed("%s is where it was, and its files there weren't changed by the move: %s.%s", svc.Title, rec.Message, away), nil
		}
	}
	if !m.Gate.Hold(moveHolder(p.Metadata.ID), svc.Gate) {
		return going("waiting for %s to be left alone: a backup, an install or a change of it runs", svc.Title), nil
	}
	n, ok, err := r.stepNode(ctx, s)
	if err != nil {
		return stepOutcome{}, err
	}
	w := moveWork{r: r, planID: p.Metadata.ID, n: s.N, svc: svc, to: n.Metadata.Name,
		move: VolumeMove{Service: svc.Name, Volumes: svc.Keeper.StateVolumes(), To: n.Status.ClusterName}}
	if rec != nil {
		// It was cut short: go on from what was written last.
		w.begin(ctx, w.resume)
		return stepOutcome{}, RequeueAfter{}
	}
	if !ok || n.Status.Phase != resource.NodeJoined || n.Spec.PoolID() != resource.PoolPlatform || n.Status.ClusterName == "" {
		m.Gate.Release(moveHolder(p.Metadata.ID))
		return stepFailed("the machine isn't a joined one of the platform pool any more; %s wasn't stopped", svc.Title), nil
	}
	at, err := m.Volumes.Place(ctx, w.move.Volumes)
	if err != nil {
		return stepOutcome{}, err
	}
	if at.Found && at.Local && at.Machine == n.Status.ClusterName {
		m.Gate.Release(moveHolder(p.Metadata.ID))
		return stepDone("%s is on %s already", svc.Title, n.Metadata.Name), nil
	}
	w.move.From = at.Machine
	ready := MoveReady{}
	switch st, serr := svc.Keeper.State(ctx); {
	case !at.Found || !at.Local || at.Machine == "":
		err = fmt.Errorf("%w: its volumes aren't on one machine's disk", ErrMoveRefused)
	case serr != nil:
		return stepOutcome{}, serr
	case !st.Serving:
		// A service that doesn't serve before the move can't show that the
		// move kept it whole.
		if r.now().Sub(res.StartedAt) < movePrepareLimit {
			return going("waiting for %s to serve, before anything is done to it", svc.Title), nil
		}
		err = fmt.Errorf("%w: it doesn't serve now", ErrMoveRefused)
	default:
		ready, err = m.Volumes.PrepareMove(ctx, w.move)
	}
	if err == nil && !ready.Ready && r.now().Sub(res.StartedAt) >= movePrepareLimit {
		err = fmt.Errorf("%w: it wasn't ready in time: %s", ErrMoveRefused, ready.Waiting)
	}
	if errors.Is(err, ErrMoveRefused) {
		if done, eerr := m.Volumes.EndMove(ctx, w.move); eerr != nil || !done {
			return going("%s isn't moved, and wasn't stopped (%v); what was prepared is being removed", svc.Title, err), eerr
		}
		m.Gate.Release(moveHolder(p.Metadata.ID))
		return stepFailed("%s wasn't stopped, and is where it was: %v", svc.Title, err), nil
	}
	if err != nil {
		return stepOutcome{}, err
	}
	if !ready.Ready {
		return going("%s still serves; preparing: %s", svc.Title, ready.Waiting), nil
	}
	w.limit = topology.MoveLimit(ready.Bytes)
	w.begin(ctx, w.whole)
	return stepOutcome{}, RequeueAfter{}
}

// moveWork is one service's move, from its stop to its end.
type moveWork struct {
	r      *TopologyReconciler
	planID string
	n      int
	svc    MovableService
	move   VolumeMove
	to     string // the Node's name
	limit  time.Duration
}

func (w *moveWork) begin(ctx context.Context, do func(context.Context) error) {
	w.r.moving.begin(ctx, w.planID, moveWorkLimit, func(ctx context.Context) {
		if err := do(ctx); err != nil {
			log.Printf("reconcile: plan %s: move of %s: %v", w.planID, w.svc.Name, err)
		}
	}, func() { w.r.c.Moves.Enqueue(graph.ResourceRef{Kind: resource.KindTopologyPlan, ID: w.planID}) })
}

// note writes the move's record. It's tried again until it's written: what
// comes next depends on it. Only the work writes a plan while it runs.
func (w *moveWork) note(ctx context.Context, change func(*resource.ServiceMove)) error {
	return until(ctx, func() (bool, error) {
		p, err := w.r.c.Plans.Get(ctx, w.planID)
		if err != nil {
			return false, err
		}
		p.Status.Moves = slices.Clone(p.Status.Moves)
		rec := moveOf(&p, w.n)
		if rec == nil {
			p.Status.Moves = append(p.Status.Moves, resource.ServiceMove{N: w.n, Service: w.svc.Name})
			rec = moveOf(&p, w.n)
		}
		change(rec)
		if p.Status.Current == w.n && len(p.Status.Steps) >= w.n {
			p.Status.Steps = slices.Clone(p.Status.Steps)
			p.Status.Steps[w.n-1].Message = w.svc.Title + ": " + cmp.Or(rec.Message, movePhaseText[rec.Phase])
		}
		_, err = w.r.c.Plans.Update(ctx, p)
		return err == nil, err
	})
}

// movePhaseText is what a step says while the service is away.
var movePhaseText = map[resource.MovePhase]string{
	resource.MoveCopying:   "it's stopped, and its files are being copied",
	resource.MoveSwitching: "it's stopped; its files were the same on both sides, and it's being given the new ones",
	resource.MoveStarting:  "it starts on its new files",
}

// whole is the move from the start.
func (w *moveWork) whole(ctx context.Context) error {
	if err := w.note(ctx, func(m *resource.ServiceMove) {
		m.Phase, m.StoppedAt = resource.MoveCopying, w.r.now().UTC()
	}); err != nil {
		return err // nothing was stopped
	}
	files, bytes, err := w.copyStopped(ctx)
	if err != nil {
		log.Printf("reconcile: plan %s: copy of %s: %v", w.planID, w.svc.Name, err)
		return w.stay(ctx, w.copyFailed(err))
	}
	if err := w.note(ctx, func(m *resource.ServiceMove) {
		m.Phase, m.Files, m.Bytes = resource.MoveSwitching, files, bytes
	}); err != nil {
		return errors.Join(err, w.stay(ctx, "Serendip's store couldn't be written"))
	}
	return w.switchOver(ctx, true)
}

func (w *moveWork) copyFailed(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "Serendip was stopped during the copy"
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Sprintf("the copy took longer than %s", w.limit.Round(time.Second))
	}
	return "its files couldn't be copied, or weren't the same on both sides; serendipd's log says why"
}

func (w *moveWork) stopped(ctx context.Context) (bool, error) {
	s, err := w.svc.Keeper.State(ctx)
	return s.Stopped, err
}

func (w *moveWork) waitStopped(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, moveStopLimit)
	defer cancel()
	if err := until(ctx, func() (bool, error) { err := w.svc.Keeper.StopState(ctx); return err == nil, err }); err != nil {
		return fmt.Errorf("stop it: %w", err)
	}
	if err := until(ctx, func() (bool, error) { return w.stopped(ctx) }); err != nil {
		return fmt.Errorf("wait for it to stop: %w", err)
	}
	return nil
}

// copyStopped stops the service and copies its files. It stays stopped.
func (w *moveWork) copyStopped(ctx context.Context) (files, bytes int64, err error) {
	if err := w.waitStopped(ctx); err != nil {
		return 0, 0, err
	}
	cctx, cancel := context.WithTimeout(ctx, w.limit)
	defer cancel()
	if files, bytes, err = w.r.c.Moves.Volumes.CopyVolumes(cctx, w.move); err != nil {
		return 0, 0, err
	}
	// Started meanwhile, it may have written what the copy misses.
	if still, err := w.stopped(ctx); err != nil || !still {
		return 0, 0, errors.Join(errors.New("it was started during the copy"), err)
	}
	return files, bytes, nil
}

// stay starts the service on the files it always had, and drops the copy.
// It works on when ctx is over: that's Serendip stopping, and the service
// shouldn't wait for its next start.
func (w *moveWork) stay(ctx context.Context, why string) error {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startLimit)
	err := w.svc.Keeper.StartState(sctx)
	cancel()
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), err) // the next start ends it
	}
	if err != nil {
		log.Printf("reconcile: plan %s: start %s again: %v", w.planID, w.svc.Name, err)
	}
	var at time.Time
	if w.serves(ctx, servingWait) {
		at = w.r.now().UTC()
	} else if ctx.Err() != nil {
		return ctx.Err()
	} else {
		why += fmt.Sprintf(". It was started again, and didn't serve within %s", servingWait)
	}
	if err := w.end(ctx); err != nil {
		return err
	}
	return w.note(ctx, func(m *resource.ServiceMove) { m.Phase, m.ServingAt, m.Message = resource.MoveReturned, at, why })
}

func (w *moveWork) end(ctx context.Context) error {
	return until(ctx, func() (bool, error) { return w.r.c.Moves.Volumes.EndMove(ctx, w.move) })
}

// serves starts the service and waits until it serves.
func (w *moveWork) serves(ctx context.Context, limit time.Duration) bool {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	started := false
	for {
		if !started {
			started = w.svc.Keeper.StartState(ctx) == nil
		}
		// A service that starts may answer with errors for long.
		if s, err := w.svc.Keeper.State(ctx); err == nil && s.Serving {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(platformPoll):
		}
	}
}

func (w *moveWork) switchTo(ctx context.Context, back bool) error {
	ctx, cancel := context.WithTimeout(ctx, moveSwitchLimit)
	defer cancel()
	return until(ctx, func() (bool, error) { return w.r.c.Moves.Volumes.Switch(ctx, w.move, back) })
}

// switchOver gives the service its new volumes and starts it on them. watched
// is startNew's.
func (w *moveWork) switchOver(ctx context.Context, watched bool) error {
	if err := w.switchTo(ctx, false); err != nil {
		if ctx.Err() != nil {
			return err // the next start finishes it
		}
		log.Printf("reconcile: plan %s: give %s its new volumes: %v", w.planID, w.svc.Name, err)
		if !watched {
			// It may have served from them. The next pass tries again.
			return errors.Join(err, w.note(ctx, func(m *resource.ServiceMove) {
				m.Message = "it's still being given its new volumes, and is stopped until then; serendipd's log says what's in the way"
			}))
		}
		return w.goBack(ctx, "it couldn't be given its new volumes; serendipd's log says why")
	}
	if err := w.note(ctx, func(m *resource.ServiceMove) { m.Phase = resource.MoveStarting }); err != nil {
		return err
	}
	return w.startNew(ctx, watched)
}

// startNew starts the service on its new volumes. watched: it was stopped
// until now, so if it isn't seen to serve, nothing was written to them that
// the old ones miss, and it may go back.
func (w *moveWork) startNew(ctx context.Context, watched bool) error {
	limit := moveServeLimit
	if !watched {
		limit *= 3 // Serendip is setting it up as well
	}
	if !w.serves(ctx, limit) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !watched {
			// Both sets are kept, and everything else may go on.
			if err := w.end(ctx); err != nil {
				return err
			}
			return w.unsure(ctx)
		}
		return w.goBack(ctx, fmt.Sprintf("it didn't serve from %s within %s", w.to, limit))
	}
	// From here it never goes back by itself: what's written to the new
	// files isn't in the old ones.
	at := w.r.now().UTC()
	if err := w.note(ctx, func(m *resource.ServiceMove) {
		m.Phase, m.ServingAt, m.Message = resource.MoveStarting, at, ""
	}); err != nil {
		return err
	}
	if err := w.end(ctx); err != nil {
		return err
	}
	return w.note(ctx, func(m *resource.ServiceMove) { m.Phase = resource.MoveDone })
}

// unsure ends the move of a service that has its new volumes and doesn't serve.
func (w *moveWork) unsure(ctx context.Context) error {
	why := fmt.Sprintf("it has its new files on %s, and doesn't serve from them. It may have while Serendip was away, so it isn't sent back by itself. "+
		"Its old files are kept (operations.md, \"When a platform service's move stops\")", w.to)
	return w.note(ctx, func(m *resource.ServiceMove) { m.Phase, m.Message = resource.MoveUnsure, why })
}

// goBack returns a service that wasn't seen to serve from its new volumes to
// the old ones. The new ones are kept if it was started on them (EndMove).
func (w *moveWork) goBack(ctx context.Context, why string) error {
	if err := w.note(ctx, func(m *resource.ServiceMove) { m.Phase, m.Message = resource.MoveReturning, why }); err != nil {
		return err
	}
	if err := w.waitStopped(ctx); err != nil {
		return err
	}
	if err := w.switchTo(ctx, true); err != nil {
		return err
	}
	return w.stay(ctx, why)
}

// resume goes on with a move that a restart of Serendip, or an error, cut
// short.
func (w *moveWork) resume(ctx context.Context) error {
	p, err := w.r.c.Plans.Get(ctx, w.planID)
	if err != nil {
		return err
	}
	rec := moveOf(&p, w.n)
	if rec == nil {
		return errors.New("its record is gone")
	}
	switch rec.Phase {
	case resource.MoveCopying:
		return w.stay(ctx, "Serendip was stopped during the copy")
	case resource.MoveSwitching:
		at, err := w.r.c.Moves.Volumes.Switched(ctx, w.move)
		if err != nil {
			return err
		}
		if at == SwitchedNone {
			// Setting the service up may have started it on its old files,
			// and it may have written since: the copy is out of date.
			return w.stay(ctx, "Serendip was stopped before the service was given its new volumes")
		}
		return w.switchOver(ctx, false)
	case resource.MoveStarting:
		if !rec.ServingAt.IsZero() {
			if err := w.end(ctx); err != nil {
				return err
			}
			return w.note(ctx, func(m *resource.ServiceMove) { m.Phase = resource.MoveDone })
		}
		at, err := w.r.c.Moves.Volumes.Switched(ctx, w.move)
		switch {
		case err != nil:
			return err
		case at == SwitchedNone:
			// No switch is under way: it ended, or a person undid it.
			on, err := w.r.c.Moves.Volumes.Place(ctx, w.move.Volumes)
			if err != nil {
				return err
			}
			if on.Machine == w.move.To {
				return w.unsure(ctx)
			}
			return w.stay(ctx, "its old volumes were given back by hand")
		case at == SwitchedSome:
			return w.switchOver(ctx, false)
		}
		return w.startNew(ctx, false)
	case resource.MoveReturning:
		at, err := w.r.c.Moves.Volumes.Switched(ctx, w.move)
		switch {
		case err != nil:
			return err
		case at == SwitchedNone:
			return w.stay(ctx, rec.Message)
		case at == SwitchedAll:
			// It didn't serve from the new ones before. If setting it up
			// made it serve, it has written there, and stays; if not, it
			// goes back, and the new ones are kept.
			return w.startNew(ctx, true)
		}
		return w.goBack(ctx, rec.Message)
	}
	return nil
}

// moveWorkers has the platform's work without files start again in its pool,
// one at a time. What can't be replaced without an interruption stays, and
// is named.
func (r *TopologyReconciler) moveWorkers(ctx context.Context, p *resource.TopologyPlan, res resource.StepResult) (stepOutcome, error) {
	placer := r.c.Moves.Placer
	if placer == nil {
		return stepDone("this cluster can't be asked where work runs; nothing was restarted"), nil
	}
	in, err := placer.ReadPlacement(ctx)
	if err != nil {
		return stepOutcome{}, clusterErr(err)
	}
	pool, err := r.platformMachines(ctx)
	if err != nil {
		return stepOutcome{}, err
	}
	late := r.now().Sub(res.StartedAt) > moveWorkersLimit
	var stays []string
	seen := map[string]bool{}
	for _, w := range in.Work {
		app := w.AppName()
		if app == "" || seen[app] || !platformWork(w) || w.Volume || (w.Fixed && !w.Prefers) {
			continue
		}
		mark := "serendip-" + p.Metadata.ID
		outside := slices.ContainsFunc(in.Work, func(o PlacedWork) bool { return o.AppName() == app && !pool[o.Machine] })
		if !outside {
			continue
		}
		seen[app] = true
		at, err := placer.Rollout(ctx, w.Namespace, w.App)
		if errors.Is(err, ErrNotInCluster) {
			continue
		}
		if err != nil {
			return stepOutcome{}, clusterErr(err)
		}
		switch {
		case at.OneStep:
			stays = append(stays, app+" (it can't be replaced without stopping)")
		case at.Marker == mark && at.Done:
			stays = append(stays, app+" (it started again, and found no room in the pool)")
		case late:
			stays = append(stays, app+" (not in time)")
		case at.Marker == mark:
			return going("%s starts again in the platform pool", app), nil
		case !at.Done:
			return going("waiting for %s to finish starting", app), nil
		default:
			if _, err := placer.Restart(ctx, w.Namespace, w.App, mark); err != nil && !errors.Is(err, ErrNotInCluster) {
				return stepOutcome{}, clusterErr(err)
			}
			return going("%s starts again in the platform pool", app), nil
		}
	}
	if len(stays) > 0 {
		slices.Sort(stays)
		return stepDone("the platform's work without files is in the pool, but for %s, which still serves where it is", nameList(stays)), nil
	}
	return stepDone("the platform's work without files is in the pool"), nil
}

// platformWork reports whether w is the platform's own.
func platformWork(w PlacedWork) bool {
	return w.Pool == resource.BuiltInPoolName(resource.PoolPlatform) && w.Component == ""
}

// platformMachines are the cluster's names of the platform pool's machines.
func (r *TopologyReconciler) platformMachines(ctx context.Context) (map[string]bool, error) {
	all, err := r.c.Nodes.List(ctx, store.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, n := range all {
		if n.Status.Phase == resource.NodeJoined && n.Spec.PoolID() == resource.PoolPlatform && n.Status.ClusterName != "" {
			out[n.Status.ClusterName] = true
		}
	}
	return out, nil
}

// checkServices is a move's last step.
func (r *TopologyReconciler) checkServices(ctx context.Context, p *resource.TopologyPlan, res resource.StepResult) (stepOutcome, error) {
	m := r.c.Moves
	all, err := m.ready(ctx)
	if errors.Is(err, ErrProviderNotReady) {
		return going("waiting for the platform's services to be set up"), nil
	}
	if err != nil {
		return stepOutcome{}, err
	}
	pool, err := r.platformMachines(ctx)
	if err != nil {
		return stepOutcome{}, err
	}
	var problems, good []string
	for _, s := range all {
		if !slices.ContainsFunc(p.Spec.Steps, func(st resource.PlanStep) bool { return st.Service == s.Name }) {
			continue
		}
		at, err := m.Volumes.Place(ctx, s.Keeper.StateVolumes())
		if err != nil {
			return stepOutcome{}, err
		}
		st, err := s.Keeper.State(ctx)
		if err != nil {
			return stepOutcome{}, err
		}
		switch {
		case !at.Found || !pool[at.Machine]:
			problems = append(problems, s.Title+" isn't on a machine of the pool")
		case !st.Serving:
			problems = append(problems, s.Title+" doesn't serve")
		default:
			good = append(good, s.Title)
		}
	}
	if len(problems) > 0 {
		return r.waitFor(res.StartedAt, "%s", strings.Join(problems, "; ")), nil
	}
	return stepDone("%s serve from the platform pool, one copy of each", strings.Join(good, ", ")), nil
}

// deleteOldVolumes deletes the step's volumes, and no others, once the
// service serves from volumes that aren't among them.
func (r *TopologyReconciler) deleteOldVolumes(ctx context.Context, s resource.PlanStep, res resource.StepResult) (stepOutcome, error) {
	m := r.c.Moves
	all, err := m.ready(ctx)
	if errors.Is(err, ErrProviderNotReady) {
		return going("waiting for the platform's services to be set up"), nil
	}
	if err != nil {
		return stepOutcome{}, err
	}
	kept, err := m.Volumes.KeptVolumes(ctx)
	if err != nil {
		return stepOutcome{}, err
	}
	left := slices.DeleteFunc(slices.Clone(s.Volumes), func(v string) bool {
		return !slices.ContainsFunc(kept, func(k KeptVolume) bool { return k.Volume == v && k.Service == s.Service })
	})
	if len(left) == 0 {
		return stepDone("the old files of %s are gone: %s", s.Service, countNoun(len(s.Volumes), "volume")), nil
	}
	i := slices.IndexFunc(all, func(v MovableService) bool { return v.Name == s.Service })
	if i < 0 {
		return stepFailed("%s isn't installed any more, so nothing says that its old files aren't needed; nothing was deleted", s.Service), nil
	}
	if st, err := all[i].Keeper.State(ctx); err != nil {
		return stepOutcome{}, err
	} else if !st.Serving {
		return r.waitFor(res.StartedAt, "%s doesn't serve now, so its old files are kept", all[i].Title), nil
	}
	for _, v := range left {
		if _, err := m.Volumes.DeleteKept(ctx, v); err != nil {
			if errors.Is(err, ErrMoveRefused) {
				return stepFailed("%v", err), nil
			}
			return stepOutcome{}, err
		}
	}
	return r.waitFor(res.StartedAt, "%s of %s being deleted", countNoun(len(left), "old volume"), all[i].Title), nil
}

// Close ends a move under way, as far as it can be undone, and waits.
func (r *TopologyReconciler) Close() { r.moving.close() }

// serviceMoveState is clusterState for these plans' steps.
func serviceMoveState(s resource.PlanStep) string {
	switch s.Action {
	case resource.PlanBackupPlatform:
		return "nothing was moved. Settle what the platform backup says, then apply the new plan"
	case resource.PlanMoveService:
		return "this service runs where it did before the step, unless the step says otherwise; those of the steps before it stay moved, and their old files are kept. " +
			"Settle what the step says, then apply the new plan, which moves what's left"
	case resource.PlanMoveWorkers, resource.PlanCheckServices:
		return "the services with files were moved, and their old files are kept; see the step's message for what isn't in place"
	case resource.PlanDeleteOldVolumes:
		return "the steps before deleted their volumes; of this step's, some may be gone. What's left is marked, and a new plan is proposed for it"
	}
	return ""
}
