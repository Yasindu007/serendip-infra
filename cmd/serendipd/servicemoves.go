package main

import (
	"context"
	"database/sql"
	"errors"
	"sync"

	"github.com/serendip-infra/serendip-infra/core/event"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
	"github.com/serendip-infra/serendip-infra/providers/ai/llamacpp"
	buildplane "github.com/serendip-infra/serendip-infra/providers/build/openchoreo"
	"github.com/serendip-infra/serendip-infra/providers/identity/thunderid"
	obsplane "github.com/serendip-infra/serendip-infra/providers/observability/openchoreo"
	"github.com/serendip-infra/serendip-infra/providers/secrets/openbao"
	"github.com/serendip-infra/serendip-infra/providers/storage/localpath"
)

// The packages whose services have files, by the catalogue's names.
const (
	pkgBuilds        = "openchoreo-workflow-plane"
	pkgObservability = "openchoreo-observability-plane"
	pkgLocalModel    = "llamacpp"
)

// platformServices are the platform's services with files, in the order a
// move takes them: first what the others wait for. A new one is added here,
// or its files stay where they are and nothing says so.
func platformServices(kube *kubeWiring) func(context.Context) ([]reconcile.MovableService, error) {
	return func(context.Context) ([]reconcile.MovableService, error) {
		var out []reconcile.MovableService
		if k := (secretsKeeper{find: kube.secrets.get, before: openbao.NewState(kube.client)}); k.offered() {
			out = append(out, reconcile.MovableService{Name: "secrets", Title: "Secrets", Gate: reconcile.GateSecrets, Keeper: k,
				Interrupts: "secret values can't be read or changed, and a pod that reads its secrets when it starts waits; apps that run keep theirs"})
		}
		return append(out,
			reconcile.MovableService{Name: "identity", Title: "Sign-in", Gate: reconcile.GateIdentity, Keeper: thunderid.NewState(kube.client),
				Interrupts: "nobody can sign in, to the console or to an app that signs people in; who is signed in stays so"},
			reconcile.MovableService{Name: "images", Title: "The image registry", Gate: pkgBuilds, Keeper: buildplane.RegistryState(kube.client),
				Interrupts: "a build can't store its image, and a machine that doesn't have a built image yet can't fetch it; apps that run keep running"},
			reconcile.MovableService{Name: "logs", Title: "Logs and traces", Gate: pkgObservability, Keeper: obsplane.LogState(kube.client),
				Interrupts: "logs can't be read; each machine holds its new lines back and sends them afterwards"},
			reconcile.MovableService{Name: "metrics", Title: "Metrics", Gate: pkgObservability, Keeper: obsplane.MetricState(kube.client),
				Interrupts: "metrics can't be read, and the time it's away is missing from them for good; alerts on them wait"},
			reconcile.MovableService{Name: "observer", Title: "The log and metric queries", Gate: pkgObservability, Keeper: obsplane.ObserverState(kube.client),
				Interrupts: "logs and metrics can't be read"},
			reconcile.MovableService{Name: "model", Title: "The local model", Gate: pkgLocalModel, Keeper: llamacpp.ModelState(kube.client),
				Stays: "it runs where the GPU is"},
		), nil
	}
}

// secretsKeeper is the Secrets service's, also before it's set up: a move
// that was cut short may be what the set-up waits for. It looks for the
// provider at every call, since only that can say that the service serves, and
// one move may go on from before the set-up's end to after it.
type secretsKeeper struct {
	find   func() (reconcile.SecretsProvider, error)
	before reconcile.StateKeeper
}

func (k secretsKeeper) now() reconcile.StateKeeper {
	if p, err := k.find(); err == nil {
		if s, ok := p.(reconcile.StateKeeper); ok {
			return s
		}
	}
	return k.before
}

// offered is false for a provider that can't hand its state over.
func (k secretsKeeper) offered() bool {
	p, err := k.find()
	if err != nil {
		return true
	}
	_, ok := p.(reconcile.StateKeeper)
	return ok
}

func (k secretsKeeper) StateVolumes() []reconcile.StateVolume { return k.now().StateVolumes() }
func (k secretsKeeper) StateVersion() string                  { return k.now().StateVersion() }
func (k secretsKeeper) StopState(ctx context.Context) error   { return k.now().StopState(ctx) }
func (k secretsKeeper) StartState(ctx context.Context) error  { return k.now().StartState(ctx) }
func (k secretsKeeper) State(ctx context.Context) (reconcile.StateService, error) {
	return k.now().State(ctx)
}

// serviceMoves is what moving them needs; nil without a cluster.
func serviceMoves(db *sql.DB, bus event.Bus, engine *reconcile.Engine, nodes sqlite.NodeStores, kube *kubeWiring) *reconcile.ServiceMoves {
	if kube == nil {
		return nil
	}
	placer, _ := kube.compute.(reconcile.Placer)
	return &reconcile.ServiceMoves{
		Services: platformServices(kube),
		Ready: func(context.Context) error {
			_, err := stateKeepers(kube)()
			return err
		},
		Volumes: kube.mover, Gate: kube.gate, Placer: placer, Pools: nodes.Pools,
		BackupPolicies: sqlite.NewStore[resource.PlatformBackupPolicySpec, resource.PlatformBackupPolicyStatus](db, resource.KindPlatformBackupPolicy).SetBus(bus),
		Backups:        sqlite.NewStore[resource.PlatformRecoveryPointSpec, resource.PlatformRecoveryPointStatus](db, resource.KindPlatformRecoveryPoint).SetBus(bus),
		Install:        sqlite.VaultMarks{DB: db}.Install,
		Enqueue:        engine.Enqueue,
	}
}

// finishMovesFirst ends the switches that a restart cut short, once. Until
// then nothing else may set a service up: with some of its volumes only, it
// would start as a new one.
func finishMovesFirst(gate *reconcile.ServiceGate, mover *localpath.Mover) func(context.Context) error {
	const who = "the start of Serendip"
	gate.Hold(who, reconcile.GateSecrets, reconcile.GateIdentity, pkgBuilds, pkgObservability, pkgLocalModel)
	var mu sync.Mutex
	done := false
	return func(ctx context.Context) error {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return nil
		}
		if err := mover.FinishSwitches(ctx); err != nil {
			return err
		}
		done = true
		gate.Release(who)
		return nil
	}
}

// holdIdentity is thunderid.HTTPSOptions.Hold.
func holdIdentity(gate *reconcile.ServiceGate) func() (func(), error) {
	const who = "a change of the sign-in's address"
	return func() (func(), error) {
		if !gate.Hold(who, reconcile.GateIdentity) {
			return nil, errors.New("waiting for sign-in to be backed up or moved")
		}
		return func() { gate.Release(who) }, nil
	}
}
