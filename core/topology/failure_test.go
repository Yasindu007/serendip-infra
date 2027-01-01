package topology

import (
	"strings"
	"testing"
	"time"

	"github.com/serendip-infra/serendip-infra/core/resource"
)

func TestIfFails(t *testing.T) {
	yes, no := func(string) bool { return true }, func(string) bool { return false }
	app := func(away time.Duration, on ...string) AppCopies {
		return AppCopies{Machines: on, Away: away, Elsewhere: yes, Held: no}
	}
	with := func(a AppCopies, change func(*AppCopies)) AppCopies { change(&a); return a }
	for name, tt := range map[string]struct {
		app     AppCopies
		machine string
		outcome FailureOutcome
		text    string
	}{
		"two copies on two machines": {app(5*time.Minute, "a", "b"), "", GoesOn, "It goes on answering from its one copy on other machines. Requests that the lost copy was answering fail."},
		"three, two of them on one":  {app(5*time.Minute, "a", "b", "b"), "", GoesOn, "It goes on answering from its one copy on other machines. Requests that the lost copy was answering fail."},
		"two on one":                 {app(5*time.Minute, "a", "a"), "", StartsAgain, "All its copies are on a, so it stops for about 6 minutes, until it has started on another machine, if one has room."},
		"one":                        {app(5*time.Minute, "a"), "", StartsAgain, "It stops for about 6 minutes, until it has started on another machine, if one has room."},
		"one that said fast":         {app(time.Minute, "a"), "", StartsAgain, "It stops for about 2 minutes, until it has started on another machine, if one has room."},
		"files on one machine": {with(app(time.Minute, "a"), func(a *AppCopies) { a.Files, a.FilesOn = true, "a" }), "", WaitsForMachine,
			"It stops until that machine is back, because its files are only there."},
		"waits for its files": {AppCopies{Waiting: 1, Files: true, FilesOn: "a"}, "", NotRunning, "It doesn't run now: it waits for a, where its files are."},
		"with the control plane": {with(app(5*time.Minute, "a"), func(a *AppCopies) { a.TakesAlong = func(string) Along { return Along{true, true} } }), "", WaitsForMachine,
			"It stops until that machine is back: Kubernetes' control plane stops with it, so nothing is started elsewhere."},
		"with the gateway": {with(app(5*time.Minute, "a"), func(a *AppCopies) { a.TakesAlong = func(string) Along { return Along{Gateway: true} } }), "", WaitsForMachine,
			"It stops. It may start on another machine, but nobody reaches it from outside until that machine is back, because the gateway runs there."},
		"two, one with the gateway": {with(app(5*time.Minute, "a", "b"), func(a *AppCopies) { a.TakesAlong = func(m string) Along { return Along{Gateway: m == "a"} } }), "a", WaitsForMachine,
			"Its one copy on other machines goes on working, but nobody reaches it from outside until that machine is back, because the gateway runs there."},
		"the worst is the gateway's": {with(app(5*time.Minute, "a", "b"), func(a *AppCopies) { a.TakesAlong = func(m string) Along { return Along{Gateway: m == "b"} } }), "", WaitsForMachine,
			"Its one copy on other machines goes on working, but nobody reaches it from outside until that machine is back, because the gateway runs there."},
		"two, one with the control plane": {with(app(5*time.Minute, "a", "b"), func(a *AppCopies) { a.TakesAlong = func(string) Along { return Along{ControlPlane: true} } }), "a", GoesOn,
			"It goes on answering from its one copy on other machines. Requests that the lost copy was answering fail."},
		"files with copies elsewhere": {with(app(time.Minute, "a"), func(a *AppCopies) { a.Files = true }), "", WaitsForMachine,
			"It stops until that machine is back or is removed: its files have copies on other machines, but the cluster can't tell that nothing writes to them any more."},
		"no other machine": {with(app(time.Minute, "a"), func(a *AppCopies) { a.Elsewhere = no }), "", WaitsForMachine,
			"It stops until that machine is back, because no other machine takes its work."},
		"too many machines off": {with(app(time.Minute, "a"), func(a *AppCopies) { a.Held = yes }), "", WaitsForMachine,
			"It stops until that machine or another is back: with more than half of the machines off, Kubernetes moves nothing."},
		"another machine": {app(time.Minute, "a"), "b", NotAffected, "None of its copies is on b."},
		"not running":     {AppCopies{}, "", NotRunning, "It doesn't run on any machine now."},
	} {
		if got := tt.app.IfFails(tt.machine); got.Outcome != tt.outcome || got.Text != tt.text {
			t.Errorf("%s: %s %q", name, got.Outcome, got.Text)
		}
	}
}

func TestNow(t *testing.T) {
	since := time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)
	off := map[string]time.Time{"a": since}
	yes, no := func(string) bool { return true }, func(string) bool { return false }
	for name, tt := range map[string]struct {
		app     AppCopies
		pool    []string
		outcome FailureOutcome
		down    bool
		text    string
	}{
		"on another machine": {AppCopies{Machines: []string{"b"}}, nil, "", false, ""},
		"one of two":         {AppCopies{Machines: []string{"a", "b"}}, nil, GoesOn, false, "a is off. It goes on with one copy."},
		"its only one": {AppCopies{Machines: []string{"a"}, Away: 5 * time.Minute, Elsewhere: yes, Held: no}, nil, StartsAgain, true,
			"a is off. It starts on another machine about 6 minutes after that, if one has room."},
		"its files": {AppCopies{Machines: []string{"a"}, Files: true, Held: no}, nil, WaitsForMachine, true,
			"a is off. It's back when that machine is, because of its files."},
		"no other machine": {AppCopies{Machines: []string{"a"}, Elsewhere: no, Held: no}, nil, WaitsForMachine, true,
			"a is off. No other machine takes its work: it's back when one is."},
		"its new copy starts": {AppCopies{Machines: []string{"b"}, Unready: []string{"b"}, Held: no}, []string{"a"}, StartsAgain, true,
			"a is off. Its copy on another machine doesn't answer yet."},
		"the other doesn't answer": {AppCopies{Machines: []string{"a", "b"}, Unready: []string{"b"}, Held: no}, nil, StartsAgain, true,
			"a is off. Its copy on another machine doesn't answer yet."},
		"one of two waits": {AppCopies{Machines: []string{"b"}, Waiting: 1, Held: no}, []string{"a"}, GoesOn, false, "a is off. It goes on with one copy."},
		"most are off": {AppCopies{Machines: []string{"a"}, Elsewhere: yes, Held: yes}, nil, WaitsForMachine, true,
			"a is off. With more than half of the machines off, Kubernetes moves nothing: it's back when a machine is."},
		"its new copy finds no room": {AppCopies{Waiting: 1, Held: no}, []string{"a"}, WaitsForMachine, true, "a is off. It waits for a machine with room."},
		"its files, given up there":  {AppCopies{Waiting: 1, Files: true, FilesOn: "a", Held: no}, []string{"a"}, WaitsForMachine, true, "a is off. It's back when that machine is, because of its files."},
		"its files are on another":   {AppCopies{Waiting: 1, Files: true, FilesOn: "b", Held: no}, []string{"a"}, "", false, ""},
		"waits, and all are on":      {AppCopies{Waiting: 1, Held: no}, nil, "", false, ""},
	} {
		got := tt.app.Now(off, tt.pool)
		if got == nil {
			if tt.text != "" {
				t.Errorf("%s: nothing", name)
			}
			continue
		}
		if got.Outcome != tt.outcome || got.Down != tt.down || got.Text != tt.text {
			t.Errorf("%s: %+v", name, *got)
		}
		if by := got.BackBy; (by != nil) != (tt.outcome == StartsAgain && len(tt.app.Unready) == 0) || by != nil && !by.Equal(since.Add(5*time.Minute+30*time.Second)) {
			t.Errorf("%s: back by %v", name, by)
		}
	}
}

// Kubernetes' own rule (RP-393): three machines or more, and 55 in a hundred.
func TestMovesNothing(t *testing.T) {
	for _, tt := range []struct {
		off, all int
		want     bool
	}{{1, 1, false}, {2, 2, false}, {2, 3, false}, {3, 6, false}, {3, 5, true}, {4, 7, true}, {3, 3, true}} {
		if got := MovesNothing(tt.off, tt.all); got != tt.want {
			t.Errorf("%d of %d: %v", tt.off, tt.all, got)
		}
	}
}

func TestDefaultCopies(t *testing.T) {
	for name, tt := range map[string]struct {
		production, answers, files bool
		on, want                   int
		why                        string
	}{
		"production":               {true, true, false, 2, 2, "goes on if one fails"},
		"one machine":              {true, true, false, 1, 1, "fewer than two machines"},
		"with files":               {true, true, true, 3, 1, "may use its files"},
		"not open to the outside":  {true, false, false, 3, 1, "same work twice"},
		"not marked as production": {false, true, false, 3, 1, "isn't marked"},
	} {
		if n, why := DefaultCopies(tt.production, tt.answers, tt.files, tt.on); n != tt.want || !strings.Contains(why, tt.why) {
			t.Errorf("%s: %d, %q", name, n, why)
		}
	}
}

func TestStopsControlPlane(t *testing.T) {
	cp := func(id string) NodeView { return NodeView{ID: id, Role: resource.NodeRoleControlPlane, Healthy: true} }
	for name, tt := range map[string]struct {
		ns   []NodeView
		gone string
		want bool
	}{
		"the only one":   {[]NodeView{cp("a")}, "a", true},
		"one of three":   {[]NodeView{cp("a"), cp("b"), cp("c")}, "a", false},
		"one of two":     {[]NodeView{cp("a"), cp("b")}, "a", true},
		"not one of its": {[]NodeView{cp("a"), {ID: "w", Healthy: true}}, "w", false},
	} {
		if got := StopsControlPlane(tt.ns, tt.gone); got != tt.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A member the cluster doesn't show isn't one that keeps the others going.
func TestStopsControlPlane_AMissingMember(t *testing.T) {
	ns := []NodeView{cp("a", true, true), cp("b", false, true), cp("c", false, true)}
	if StopsControlPlane(ns, "b") {
		t.Error("three members stop without one")
	}
	ns[2].NotMember = true
	if !StopsControlPlane(ns, "b") {
		t.Error("two of three, one of them no member, go on without the other")
	}
}
