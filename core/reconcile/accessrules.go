package reconcile

import (
	"context"
	"fmt"
	"strings"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

// AccessRules is the compute capability's part of a person's direct access
// to the cluster (spec 041, ADR 0040): what the cluster refuses by itself,
// whatever Serendip lets through, and the rules for pods.
type AccessRules interface {
	// AccessRules answers what the cluster holds now. It changes nothing.
	AccessRules(ctx context.Context) (PlacementRules, error)
	// EnsureAccessRules writes what's missing or differs.
	EnsureAccessRules(ctx context.Context) error
	// PodRules checks every place outside the platform's. It changes
	// nothing.
	PodRules(ctx context.Context) ([]PlacePodRules, error)
	// EnforcePodRules makes the cluster refuse pods that don't pass, there.
	EnforcePodRules(ctx context.Context, place string) error
}

// PlacePodRules is one place, and the rules its pods have.
type PlacePodRules struct {
	Name     string
	Enforced bool
	// Problems are what wouldn't pass, when it isn't enforced.
	Problems []string
	// Restricted says the strictest level would pass as well.
	Restricted bool
}

// Reasons on ProtectionPodRules.
const (
	ReasonPodRulesEnforced = "Enforced"
	ReasonPodRulesNotAll   = "NotEverywhere"
)

// WithAccessRules has the reconciler keep them too.
func (r *ProtectionReconciler) WithAccessRules(a AccessRules) *ProtectionReconciler {
	r.access = a
	return r
}

func unreadStep(err error) stepResult {
	return stepResult{status: resource.ConditionUnknown, reason: ReasonProtectionUnreachable, message: "can't tell what the cluster holds: " + err.Error()}
}

// directAccess is the DirectAccess condition: whether the cluster refuses,
// by itself, what a person's tool mustn't do. own: as for the protection,
// nothing is written before Serendip goes by its own name.
func (r *ProtectionReconciler) directAccess(ctx context.Context, s resource.ProtectionSetting, own bool) stepResult {
	have, err := r.access.AccessRules(ctx)
	switch {
	case err != nil:
		return protectionUnknown(err)
	case have == RulesNotAvailable:
		return stepFalse(ReasonRulesNotAvailable, "this cluster doesn't have the admission rules that changing it with kubectl needs (Kubernetes 1.36 or later has them), so kubectl only reads")
	case have != RulesInPlace && !own:
		return stepFalse(ReasonProtectionMissing, "the rules for kubectl wait until Serendip goes by its own name in the cluster. kubectl only reads until then")
	}
	message := "the cluster refuses by itself what kubectl mustn't do"
	if have != RulesInPlace {
		was := findCondition(s.Status.Conditions, resource.ProtectionDirectAccess)
		if err := r.access.EnsureAccessRules(ctx); err != nil {
			return protectionFailed(err)
		}
		if was != nil && was.Status == resource.ConditionTrue {
			// Its own text, so Activity has an entry for it.
			message += ". The rules were " + string(have) + ", and were put back"
		}
	}
	return stepTrue(ReasonProtectionEnforced, message)
}

// podRules is the PodRules condition. A place whose pods pass gets the
// rules; one that has something that doesn't is left as it is, and named.
func (r *ProtectionReconciler) podRules(ctx context.Context, own bool) stepResult {
	places, err := r.access.PodRules(ctx)
	if err != nil {
		return unreadStep(err)
	}
	var open, tight, now []string
	for _, p := range places {
		switch {
		case p.Enforced:
		case len(p.Problems) > 0:
			open = append(open, p.Name+" ("+firstFew(p.Problems, 3, "; ")+")")
			continue
		case !own:
			open = append(open, p.Name+" (waits until Serendip goes by its own name in the cluster)")
			continue
		default:
			if err := r.access.EnforcePodRules(ctx, p.Name); err != nil {
				failed := protectionFailed(err)
				if len(now) > 0 { // the next pass can't tell any more
					failed.message += ". Put on before that: " + firstFew(now, 10, ", ")
				}
				return failed
			}
			now = append(now, p.Name)
		}
		if p.Restricted {
			tight = append(tight, p.Name)
		}
	}
	also := ""
	if len(now) > 0 { // in the text, so Activity has an entry for it
		also = ". Put on now: " + firstFew(now, 10, ", ")
	}
	if len(tight) > 0 {
		also += ". These would pass the restricted rules too: " + firstFew(tight, 10, ", ")
	}
	if len(open) > 0 {
		return stepFalse(ReasonPodRulesNotAll, fmt.Sprintf("%s without the baseline pod rules, as something there wouldn't pass: %s. kubectl changes nothing there%s",
			countOf(len(open), "namespace"), firstFew(open, 5, ", "), also))
	}
	return stepTrue(ReasonPodRulesEnforced, "every namespace outside the platform's own has the baseline pod rules"+also)
}

func countOf(n int, what string) string {
	if n == 1 {
		return "1 " + what + " is"
	}
	return fmt.Sprintf("%d %ss are", n, what)
}

func firstFew(all []string, n int, sep string) string {
	if len(all) <= n {
		return strings.Join(all, sep)
	}
	return fmt.Sprintf("%s and %d more", strings.Join(all[:n], sep), len(all)-n)
}
