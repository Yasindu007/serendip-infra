package topology

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// What a machine's failure does to an app (spec 041 plan decision 7): worked
// out here, so that the console, the CLI, an assistant and an alert say the
// same.

// Outcomes are stable, for clients.
type FailureOutcome string

const (
	// GoesOn: another copy answers.
	GoesOn FailureOutcome = "goesOn"
	// StartsAgain: it's away until a new copy runs on another machine.
	StartsAgain FailureOutcome = "startsAgain"
	// WaitsForMachine: it's away until the machine is back.
	WaitsForMachine FailureOutcome = "waitsForMachine"
	// NotAffected: none of its copies is there. NotRunning: it has none.
	NotAffected FailureOutcome = "notAffected"
	NotRunning  FailureOutcome = "notRunning"
)

// What a failure takes beside the time an app stays on the machine that's
// gone: 50 s until the cluster says so, and a start (measured, T005).
const aroundAMove = time.Minute

// AppCopies is what's known of an app's copies.
type AppCopies struct {
	// Machines are where they run, one entry per copy; Waiting is how many
	// have no machine.
	Machines []string
	Waiting  int
	// Unready are the machines of its copies that don't answer yet, one entry
	// per copy; they're in Machines too.
	Unready []string
	// Files: it has a volume. FilesOn is the machine whose disk they're on,
	// "" when they aren't on one machine's only.
	Files   bool
	FilesOn string
	// Away is how long a copy stays on a machine that's gone before another
	// is started.
	Away time.Duration
	// Elsewhere reports whether another machine would take its work with
	// this one gone.
	Elsewhere func(gone string) bool
	// Held: so many machines are off that the cluster moves nothing.
	Held func(gone string) bool
	// TakesAlong is what else stops with a machine.
	TakesAlong func(gone string) Along
}

// Along is what stops with a machine beside the apps on it.
type Along struct {
	// ControlPlane: Kubernetes' own, so nothing is started elsewhere.
	ControlPlane bool
	// Gateway: no request from outside reaches any app.
	Gateway bool
}

// Failure is what one machine's failure does to an app.
type Failure struct {
	Outcome FailureOutcome `json:"outcome"`
	// Machine is the one that fails: the worst for it, unless one was asked
	// for.
	Machine string `json:"machine,omitempty"`
	// BackAfterMinutes is about how long it's away, with startsAgain.
	BackAfterMinutes int    `json:"backAfterMinutes,omitempty"`
	Text             string `json:"text"`
}

// IfFails is what happens to the app when machine fails, or with "" when the
// worst one for it does.
func (a AppCopies) IfFails(machine string) Failure {
	if len(a.Machines) == 0 {
		f := Failure{Outcome: NotRunning, Text: "It doesn't run on any machine now."}
		switch {
		case a.Waiting > 0 && a.FilesOn != "":
			f.Text = fmt.Sprintf("It doesn't run now: it waits for %s, where its files are.", a.FilesOn)
		case a.Waiting > 0:
			f.Text = "It doesn't run now: it waits for a machine."
		}
		return f
	}
	if machine == "" {
		n := 0
		for _, m := range slices.Compact(slices.Sorted(slices.Values(a.Machines))) {
			c := count(a.Machines, m)
			if a.TakesAlong != nil && a.TakesAlong(m).Gateway {
				c = len(a.Machines) + 1 // no copy elsewhere helps then
			}
			if c > n {
				machine, n = m, c
			}
		}
	}
	lost := count(a.Machines, machine)
	f := Failure{Machine: machine}
	if lost == 0 {
		f.Outcome, f.Text = NotAffected, fmt.Sprintf("None of its copies is on %s.", machine)
		return f
	}
	var along Along
	if a.TakesAlong != nil {
		along = a.TakesAlong(machine)
	}
	left := len(a.Machines) - lost
	if left > 0 && along.Gateway {
		f.Outcome = WaitsForMachine
		f.Text = fmt.Sprintf("Its %s on other machines goes on working, but nobody reaches it from outside until that machine is back, because the gateway runs there.", copies(left))
		if left > 1 {
			f.Text = strings.Replace(strings.Replace(f.Text, "goes on", "go on", 1), "reaches it", "reaches them", 1)
		}
		return f
	}
	if left > 0 {
		f.Outcome = GoesOn
		f.Text = fmt.Sprintf("It goes on answering from its %s on other machines. Requests that the lost copy was answering fail.", copies(left))
		return f
	}
	what := "It stops"
	if lost > 1 {
		what = fmt.Sprintf("All its copies are on %s, so it stops", machine)
	}
	switch {
	case a.Files && a.FilesOn != "":
		f.Outcome, f.Text = WaitsForMachine, what+" until that machine is back, because its files are only there."
	case a.Files:
		f.Outcome, f.Text = WaitsForMachine, what+" until that machine is back or is removed: its files have copies on other machines, but the cluster can't tell that nothing writes to them any more."
	case along.ControlPlane:
		f.Outcome, f.Text = WaitsForMachine, what+" until that machine is back: Kubernetes' control plane stops with it, so nothing is started elsewhere."
	case along.Gateway:
		f.Outcome, f.Text = WaitsForMachine, what+". It may start on another machine, but nobody reaches it from outside until that machine is back, because the gateway runs there."
	case a.Held != nil && a.Held(machine):
		f.Outcome, f.Text = WaitsForMachine, what+" until that machine or another is back: with more than half of the machines off, Kubernetes moves nothing."
	case a.Elsewhere != nil && !a.Elsewhere(machine):
		f.Outcome, f.Text = WaitsForMachine, what+" until that machine is back, because no other machine takes its work."
	default:
		f.Outcome, f.BackAfterMinutes = StartsAgain, minutes(a.Away)
		f.Text = fmt.Sprintf("%s for about %d minutes, until it has started on another machine, if one has room.", what, f.BackAfterMinutes)
	}
	return f
}

// Trouble is what a machine that's off does to an app now.
type Trouble struct {
	// Down: no copy of it is left. Otherwise it goes on with fewer.
	Down    bool           `json:"down"`
	Outcome FailureOutcome `json:"outcome"`
	// Machines are those that are off.
	Machines []string `json:"machines"`
	// BackBy is about when it answers again, when that's known.
	BackBy *time.Time `json:"backBy,omitempty"`
	Text   string     `json:"text"`
}

// Now is what the machines that are off do to the app, nil when that's
// nothing. off are those, each with when it stopped answering; pool are the
// ones in off that had its work before, for copies that wait or start already.
func (a AppCopies) Now(off map[string]time.Time, pool []string) *Trouble {
	lost := slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(a.Machines))), func(m string) bool { _, gone := off[m]; return !gone })
	runs := 0
	for _, m := range a.Machines {
		if _, gone := off[m]; !gone {
			runs++
		}
	}
	starting := 0
	for _, m := range a.Unready {
		if _, gone := off[m]; !gone {
			starting++
		}
	}
	runs -= starting
	waits := len(lost) == 0
	switch {
	case !waits:
	case runs > 0 && (a.Waiting == 0 || a.Files || len(pool) == 0):
		return nil // what's missing isn't known to be the machine's doing
	case runs > 0:
		lost = slices.Sorted(slices.Values(pool))
	case a.FilesOn != "":
		if _, gone := off[a.FilesOn]; !gone || a.Waiting == 0 {
			return nil
		}
		lost = []string{a.FilesOn}
	case a.Waiting+starting == 0 || len(pool) == 0:
		return nil
	default:
		lost = slices.Sorted(slices.Values(pool))
	}
	t := &Trouble{Down: runs <= 0, Machines: lost}
	name := strings.Join(lost, " and ") + " " + plural(len(lost), "is", "are") + " off"
	if !t.Down {
		t.Outcome, t.Text = GoesOn, fmt.Sprintf("%s. It goes on with %s.", name, copies(runs))
		return t
	}
	if starting > 0 {
		t.Outcome, t.Text = StartsAgain, name+". Its copy on another machine doesn't answer yet."
		return t
	}
	held := a.Held != nil && a.Held("")
	if waits && !held && !a.Files {
		t.Outcome, t.Text = WaitsForMachine, name+". It waits for a machine with room."
		return t
	}
	f := a.IfFails(lost[0])
	switch {
	case a.Files:
		t.Outcome, t.Text = WaitsForMachine, name+". It's back when that machine is, because of its files."
	case held:
		t.Outcome, t.Text = WaitsForMachine, name+". With more than half of the machines off, Kubernetes moves nothing: it's back when a machine is."
	case f.Outcome == WaitsForMachine || len(lost) > 1 && a.Elsewhere != nil && slices.ContainsFunc(lost, func(m string) bool { return !a.Elsewhere(m) }):
		t.Outcome, t.Text = WaitsForMachine, name+". No other machine takes its work: it's back when one is."
	default:
		t.Outcome = StartsAgain
		first := off[lost[0]]
		for _, m := range lost {
			if off[m].Before(first) {
				first = off[m]
			}
		}
		// off is when the cluster said so, most of a minute after it was.
		by := first.Add(a.Away + aroundAMove/2)
		t.BackBy = &by
		t.Text = fmt.Sprintf("%s. It starts on another machine about %d minutes after that, if one has room.", name, minutes(a.Away))
	}
	return t
}

func minutes(away time.Duration) int { return int((away + aroundAMove).Round(time.Minute).Minutes()) }

func copies(n int) string {
	if n == 1 {
		return "one copy"
	}
	return fmt.Sprintf("%d copies", n)
}

func count(all []string, m string) int {
	n := 0
	for _, x := range all {
		if x == m {
			n++
		}
	}
	return n
}

// MovesNothing reports whether the cluster's own safety stops it from moving
// work (RP-393): more than two machines are off, and they're at least 55 in a
// hundred. Serendip never overrides it.
func MovesNothing(off, all int) bool { return off > 2 && off*100 >= all*55 }

// DefaultCopies is how many copies a new app gets when nobody says, and why:
// two in production where two machines can run them. One that isn't open to
// the outside may be doing work that mustn't be done twice, which nothing
// here can tell, and one with files runs one copy at a time.
func DefaultCopies(production, answers, files bool, machinesOn int) (n int, why string) {
	switch {
	case files:
		return 1, "One copy: only one at a time may use its files. If its machine fails, it stops until that machine is back."
	case !production:
		return 1, "One copy: this environment isn't marked as production."
	case !answers:
		return 1, "One copy: it isn't open to the outside, and two copies of a background app may do the same work twice. Ask for two if that's safe."
	case machinesOn < 2:
		return 1, "One copy: fewer than two machines can run it, so a second one wouldn't survive a failure."
	}
	return 2, "Two copies on two machines, so it goes on if one fails. Ask for one if it keeps sign-ins in memory or runs timed jobs."
}

// StopsControlPlane reports whether Kubernetes' control plane stops when one
// of its machines, gone, fails.
func StopsControlPlane(ns []NodeView, gone string) bool {
	members := controlPlane(ns)
	left, one := 0, false
	for _, m := range members {
		if m.ID == gone {
			one = true
		} else if m.Healthy && !m.NotMember {
			left++
		}
	}
	return one && left < len(members)/2+1
}

// ControlPlaneWithout says what becomes of it.
func ControlPlaneWithout(ns []NodeView, gone string) string {
	if !StopsControlPlane(ns, gone) {
		return "Kubernetes' control plane goes on."
	}
	return "Kubernetes' control plane stops with it: apps that run go on, and nothing is started, moved or changed until it's back."
}
