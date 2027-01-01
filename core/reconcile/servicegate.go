package reconcile

import (
	"context"
	"maps"
	"sync"
	"time"
)

// ServiceGate keeps two things from stopping, starting or setting up the
// same platform service at once (spec 041 T009): a start during a move's copy
// would write files that the copy misses. It lives in memory: what was cut
// short by a restart is settled before anything takes the gate again.
//
// A nil gate is always open.
type ServiceGate struct {
	mu   sync.Mutex
	held map[string]string // service or package → who holds it
}

// Hold takes every one of names for who, or none of them. It's true also
// when who holds them already.
func (g *ServiceGate) Hold(who string, names ...string) bool {
	if g == nil {
		return true
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, n := range names {
		if by, ok := g.held[n]; ok && by != who {
			return false
		}
	}
	if g.held == nil {
		g.held = map[string]string{}
	}
	for _, n := range names {
		g.held[n] = who
	}
	return true
}

// Release lets go of everything who holds.
func (g *ServiceGate) Release(who string) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	maps.DeleteFunc(g.held, func(_, by string) bool { return by == who })
}

// The names of the two services that aren't a package's.
const (
	GateSecrets  = "secrets"
	GateIdentity = "identity"
)

// soloWork runs one piece of work at a time outside the engine, for what
// stops a service: a reconcile ends after 10 s, and waiting for the next one
// would lengthen the interruption.
type soloWork struct {
	mu     sync.Mutex
	closed bool
	stop   context.CancelFunc
	id     string // what's worked on, "" for nothing
	wg     sync.WaitGroup
}

func (w *soloWork) doing() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.id
}

// begin runs do for id, unless something runs already; done is called once
// it ended. do gets ctx's values, such as who is acting, and not its
// deadline.
func (w *soloWork) begin(ctx context.Context, id string, limit time.Duration, do func(context.Context), done func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.id != "" {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	w.id, w.stop = id, cancel
	w.wg.Go(func() {
		defer func() {
			cancel()
			w.mu.Lock()
			w.id, w.stop = "", nil
			w.mu.Unlock()
			done()
		}()
		do(wctx)
	})
}

// close ends the work, waits for it, and lets no other begin.
func (w *soloWork) close() {
	w.mu.Lock()
	w.closed = true
	if w.stop != nil {
		w.stop()
	}
	w.mu.Unlock()
	w.wg.Wait()
}

// Taken reports whether another than who holds name.
func (g *ServiceGate) Taken(who, name string) bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	by, ok := g.held[name]
	return ok && by != who
}
