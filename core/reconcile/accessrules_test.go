package reconcile_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
)

type accessWorld struct {
	*protectionWorld
	rules           reconcile.PlacementRules
	places          []reconcile.PlacePodRules
	err             error
	wrote, enforced int
}

func (w *accessWorld) AccessRules(context.Context) (reconcile.PlacementRules, error) {
	return w.rules, w.err
}
func (w *accessWorld) EnsureAccessRules(context.Context) error {
	w.wrote++
	w.rules = reconcile.RulesInPlace
	return nil
}
func (w *accessWorld) PodRules(context.Context) ([]reconcile.PlacePodRules, error) {
	return w.places, w.err
}
func (w *accessWorld) EnforcePodRules(_ context.Context, name string) error {
	w.enforced++
	for i := range w.places {
		if w.places[i].Name == name {
			w.places[i].Enforced = true
		}
	}
	return nil
}
func (w *accessWorld) pass(t *testing.T) {
	t.Helper()
	_ = reconcile.NewProtectionReconciler(w, w, w.whoAmI, selfInCluster).WithAccessRules(w).Reconcile(t.Context(), reconcile.ProtectionRef)
}
func (w *accessWorld) message(typ string) string {
	for _, c := range w.setting.Status.Conditions {
		if c.Type == typ {
			return c.Message
		}
	}
	return ""
}

func TestProtection_AccessRules(t *testing.T) {
	good, bad := reconcile.PlacePodRules{Name: "shop"}, reconcile.PlacePodRules{Name: "room", Problems: []string{"home uses the host's network"}}
	for name, c := range map[string]struct {
		set             func(*accessWorld)
		access, pods    string
		wrote, enforced int
	}{
		"new":                    {func(*accessWorld) {}, "True Enforced", "True Enforced", 1, 1},
		"in place":               {func(w *accessWorld) { w.rules, w.places[0].Enforced = reconcile.RulesInPlace, true }, "True Enforced", "True Enforced", 0, 0},
		"under another name":     {func(w *accessWorld) { w.who = "admin" }, "False Missing", "False NotEverywhere", 0, 0},
		"an older cluster":       {func(w *accessWorld) { w.rules = reconcile.RulesNotAvailable }, "False NotAvailable", "True Enforced", 0, 1},
		"something doesn't pass": {func(w *accessWorld) { w.places = append(w.places, bad) }, "True Enforced", "False NotEverywhere", 1, 1},
		"cluster down":           {func(w *accessWorld) { w.err = errors.New("refused") }, "Unknown ClusterUnreachable", "Unknown ClusterUnreachable", 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			w := &accessWorld{protectionWorld: newProtectionWorld(resource.ProtectionEnforce), rules: reconcile.RulesMissing, places: []reconcile.PlacePodRules{good}}
			c.set(w)
			w.pass(t)
			if said := strings.Contains(w.message(resource.ProtectionPodRules), "Put on now: shop"); said != (c.enforced > 0) {
				t.Errorf("says what it put on: %v", said)
			}
			for range 2 { // another pass writes nothing more
				w.pass(t)
			}
			if a, p := w.condition(resource.ProtectionDirectAccess), w.condition(resource.ProtectionPodRules); a != c.access || p != c.pods || w.wrote != c.wrote || w.enforced != c.enforced {
				t.Errorf("%s, %s, wrote %d, enforced %d", a, p, w.wrote, w.enforced)
			}
			if c.pods == "False NotEverywhere" && name == "something doesn't pass" && !strings.Contains(w.message(resource.ProtectionPodRules), "room (home uses the host's network)") {
				t.Error(w.message(resource.ProtectionPodRules))
			}
		})
	}
}

// Somebody loosens the rules: they're put back, and it's said.
func TestProtection_AccessRulesPutBack(t *testing.T) {
	w := &accessWorld{protectionWorld: newProtectionWorld(resource.ProtectionEnforce), rules: reconcile.RulesMissing}
	w.pass(t)
	if strings.Contains(w.message(resource.ProtectionDirectAccess), "put back") {
		t.Error("the first time isn't putting back")
	}
	w.rules = reconcile.RulesMissing
	w.pass(t)
	if m := w.message(resource.ProtectionDirectAccess); w.wrote != 2 || !strings.Contains(m, "put back") {
		t.Errorf("wrote %d, %q", w.wrote, m)
	}
}
