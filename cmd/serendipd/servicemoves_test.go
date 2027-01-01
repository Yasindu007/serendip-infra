package main

import (
	"context"
	"errors"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
)

type stubKeeper struct {
	reconcile.SecretsProvider
	serving bool
}

func (stubKeeper) StateVolumes() []reconcile.StateVolume { return nil }
func (stubKeeper) StateVersion() string                  { return "" }
func (stubKeeper) StopState(context.Context) error       { return nil }
func (stubKeeper) StartState(context.Context) error      { return nil }
func (k stubKeeper) State(context.Context) (reconcile.StateService, error) {
	return reconcile.StateService{Serving: k.serving}, nil
}

// A move that goes on after a restart waits for a Secrets service whose
// set-up ends meanwhile: the keeper it holds has to see that.
func TestSecretsKeeper_SeesTheSetupEnd(t *testing.T) {
	var provider reconcile.SecretsProvider
	k := secretsKeeper{before: stubKeeper{}, find: func() (reconcile.SecretsProvider, error) {
		if provider == nil {
			return nil, errors.New("not ready")
		}
		return provider, nil
	}}
	if s, _ := k.State(context.Background()); s.Serving || !k.offered() {
		t.Fatalf("before the set-up: serving %v, offered %v", s.Serving, k.offered())
	}
	provider = stubKeeper{serving: true}
	if s, _ := k.State(context.Background()); !s.Serving {
		t.Fatal("the set-up's end isn't seen")
	}
}
