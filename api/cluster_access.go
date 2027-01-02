package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/serendip-infra/serendip-infra/core/audit"
	"github.com/serendip-infra/serendip-infra/core/clusteraccess"
	"github.com/serendip-infra/serendip-infra/core/id"
	"github.com/serendip-infra/serendip-infra/core/identity"
	"github.com/serendip-infra/serendip-infra/core/policy"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
)

// A person's own kubectl, through Serendip (spec 041, ADR 0039 and 0040).
// kubectl's server is …/v1/cluster, and its credential is the person's
// sign-in. Each request is checked for who sends it and for whether it's on
// the list; a change, a shell and a port-forward have their entry in the
// activity log first, and without one they aren't passed on.

const (
	clusterPath = "/v1/cluster/"

	// Open answers (watches, followed logs, shells, port-forwards).
	maxClusterStreams       = 50
	maxClusterStreamsPerson = 10
	// clusterAnswer is how long an ordinary answer may take.
	clusterAnswer = 50 * time.Second
)

// ClusterRecheck is how often an open answer's person is checked again. One
// that is blocked is cut at once; one who loses a role, by then. Set it
// before NewServer; tests shorten it.
var ClusterRecheck = 30 * time.Second

// ClusterSessionLimit ends every open answer: a shell, as a terminal, and a
// watch or a followed log too, which kubectl can start again.
var ClusterSessionLimit = time.Hour

// WithClusterAccess lets people use kubectl through gate. Without it the
// routes answer 503.
func WithClusterAccess(gate clusteraccess.Gate) ServerOption {
	return func(o *serverOptions) { o.clusterGate = gate }
}

var clusterMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE"}

func clusterAccessRoutes() map[string]rule {
	read := rule{action: policy.Action{Name: policy.ActionClusterAccessRead}, target: targetRoot, kind: audit.KindClusterObject}
	out := map[string]rule{"POST /v1/clusteraccess/confirm": read}
	for _, m := range clusterMethods {
		out[m+" "+clusterPath+"{path...}"] = read
	}
	return out
}

// clusterActions is the right each request takes at "/".
var clusterActions = map[clusteraccess.Need]string{
	clusteraccess.Read:         policy.ActionClusterAccessRead,
	clusteraccess.Logs:         policy.ActionComponentLogsRead,
	clusteraccess.PlatformLogs: policy.ActionClusterAccessPlatformLogs,
	clusteraccess.Change:       policy.ActionClusterAccessWrite,
	clusteraccess.Shell:        policy.ActionClusterAccessShell,
	clusteraccess.Forward:      policy.ActionClusterAccessShell,
}

type clusterAccessHandler struct {
	gate         clusteraccess.Gate // nil without a cluster
	log          store.ClusterAccessLog
	members      *identity.Memberships
	recordDenied dbForAudit
	console      *Console
	decide       func(ctx context.Context, p policy.Principal, a policy.Action, at resource.Scope) (policy.Decision, error)
	// terminals says whether an Environment allows them.
	terminals func(ctx context.Context, environment string) (bool, error)
	recheck   time.Duration
	stopping  <-chan struct{}
	pause     *reconcile.Pause
	now       func() time.Time

	mu   sync.Mutex
	open map[string]int // by person
	all  int
	// proved is when a token's holder last entered their password, by the
	// token's hash. kubectl can't send the proof with its own request.
	proved map[[sha256.Size]byte]time.Time
}

func newClusterAccessHandler(gate clusteraccess.Gate, stopping <-chan struct{}, pause *reconcile.Pause, log store.ClusterAccessLog, members *identity.Memberships, recordDenied dbForAudit, console *Console,
	engine *policy.Engine, environments store.Store[resource.EnvironmentSpec, resource.EnvironmentStatus]) *clusterAccessHandler {
	h := &clusterAccessHandler{gate: gate, stopping: stopping, pause: pause, log: log, members: members, recordDenied: recordDenied, console: console, recheck: ClusterRecheck, now: time.Now,
		open: map[string]int{}, proved: map[[sha256.Size]byte]time.Time{}}
	if engine != nil {
		h.decide = engine.Decide
	}
	h.terminals = func(ctx context.Context, id string) (bool, error) {
		env, err := environments.Get(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return env.Spec.Terminals, err
	}
	return h
}

func (h *clusterAccessHandler) Register(mux Mux) {
	for _, m := range clusterMethods {
		mux.HandleFunc(m+" "+clusterPath+"{path...}", h.pass)
	}
	mux.HandleFunc("POST /v1/clusteraccess/confirm", h.confirm)
}

func tokenHash(r *http.Request) [sha256.Size]byte {
	token, _ := bearerToken(r)
	return sha256.Sum256([]byte(token))
}

// confirm takes the person's proof (SignInProofHeader) for what their
// kubectl does with the same token in the next 5 minutes. 204.
func (h *clusterAccessHandler) confirm(w http.ResponseWriter, r *http.Request) {
	if s := signInFrom(r.Context()); s == nil || !s.bearer {
		WriteProblem(w, http.StatusForbidden, "forbidden", "this is for the sign-in that kubectl uses", audit.RequestIDFrom(r.Context()))
		return
	}
	if h.console.refuseUnproved(w, r, "a shell or a port-forward takes entering your password again", h.recordDenied, audit.KindClusterObject, "") {
		return
	}
	now := h.now()
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, at := range h.proved {
		if now.Sub(at) >= confirmedFor {
			delete(h.proved, k)
		}
	}
	h.proved[tokenHash(r)] = now
	w.WriteHeader(http.StatusNoContent)
}

func (h *clusterAccessHandler) isProved(r *http.Request) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	at, ok := h.proved[tokenHash(r)]
	return ok && h.now().Sub(at) < confirmedFor
}

// take counts an open answer, or says why there's no room.
func (h *clusterAccessHandler) take(person string) (release func(), full string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.open[person] >= maxClusterStreamsPerson:
		return nil, fmt.Sprintf("you have %d watches, logs, shells and port-forwards open, the most one person can have; close one first", maxClusterStreamsPerson)
	case h.all >= maxClusterStreams:
		return nil, fmt.Sprintf("%d watches, logs, shells and port-forwards are open, the most Serendip allows; try again later", maxClusterStreams)
	}
	h.open[person]++
	h.all++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.all--
		if h.open[person]--; h.open[person] == 0 {
			delete(h.open, person)
		}
	}, ""
}

// pass checks a request and passes it on.
func (h *clusterAccessHandler) pass(w http.ResponseWriter, r *http.Request) {
	ctx := audit.WithInterface(r.Context(), "kubectl")
	r = r.WithContext(ctx)
	reqID := audit.RequestIDFrom(ctx)
	path := "/" + strings.TrimPrefix(r.URL.EscapedPath(), clusterPath)
	target := strings.TrimPrefix(path, "/")
	if len(target) > 200 {
		target = target[:200]
	}
	// A shell and a port-forward can be a GET, and trying one is written down.
	writes := r.Method != http.MethodGet
	for _, opens := range []string{"/exec", "/attach", "/portforward"} {
		writes = writes || strings.HasSuffix(path, opens)
	}
	refuse := func(act, why string) {
		if writes {
			if err := h.recordDenied(ctx, audit.KindClusterObject, target, "deny: "+act+" at /: "+why); err != nil {
				log.Printf("api: audit a refused kubectl request (request %s): %v", reqID, err)
			}
		}
		WriteProblem(w, http.StatusForbidden, "forbidden", why, reqID)
	}
	fail := func(what string, err error) {
		log.Printf("api: kubectl: %s (request %s): %v", what, reqID, err)
		WriteProblem(w, http.StatusServiceUnavailable, "service unavailable", "Serendip couldn't check this just now, so it wasn't passed on. Try again, quoting request "+reqID, reqID)
	}
	if h.gate == nil {
		WriteProblem(w, http.StatusServiceUnavailable, "service unavailable", "Serendip runs without a cluster", reqID)
		return
	}
	caller, _ := callerFrom(ctx)
	signedIn := signInFrom(ctx)
	// The route's own action is a person's alone already. This says it
	// again: an open answer needs a sign-in that can end. A browser's
	// session isn't kubectl's, and another site's page could use it to open
	// a shell.
	if caller.Type != resource.PrincipalPerson || caller.Guarded() || signedIn == nil || !signedIn.bearer {
		refuse(policy.ActionClusterAccessRead, "kubectl is for a person who signed in themselves, not for a key, an agent or an assistant")
		return
	}
	for name := range r.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), "Impersonate-") {
			refuse(policy.ActionClusterAccessRead, "kubectl can't act as somebody else here (--as)")
			return
		}
	}
	req, err := h.gate.Read(r, path)
	var refused *clusteraccess.Refused
	if errors.As(err, &refused) {
		refuse(policy.ActionClusterAccessWrite, refused.Why)
		return
	}
	if err != nil {
		fail("read the request", err)
		return
	}
	writes = req.Need.Writes()
	entry := store.ClusterAccessEntry{Verb: req.Verb, Object: req.Object, Namespace: req.Place, Changes: req.Changes}
	target = entry.Target()
	act := policy.Action{Name: clusterActions[req.Need]}
	ctx, ok, err := allowedNoted(ctx, act, resource.RootScope)
	if err != nil {
		fail("decide", err)
		return
	}
	if !ok {
		refuse(act.Name, "your role doesn't allow this with kubectl: missing "+act.Name+" at /")
		return
	}
	if writes && h.pause.Paused() {
		// A shell is opened by a GET, which the routes' own pause lets by.
		refuse(act.Name, "Serendip was restored from a backup and is paused: kubectl only reads until a person resumes it")
		return
	}
	if writes {
		if err := h.gate.Guarded(ctx); errors.As(err, &refused) {
			refuse(act.Name, refused.Why)
			return
		} else if err != nil {
			fail("check the cluster's own rules", err)
			return
		}
	}
	session := req.Need == clusteraccess.Shell || req.Need == clusteraccess.Forward
	if req.Need == clusteraccess.Shell {
		env, err := h.gate.Environment(ctx, req.Place)
		if err != nil {
			fail("find the Environment", err)
			return
		}
		if env != "" {
			if allowed, err := h.terminals(ctx, env); err != nil {
				fail("read the Environment", err)
				return
			} else if !allowed {
				refuse(act.Name, "this app's Environment doesn't allow terminals")
				return
			}
		}
	}
	if session && !h.isProved(r) {
		writeProblemType(w, ProblemConfirmSignIn, http.StatusForbidden, "enter your password again",
			"a shell or a port-forward takes entering your password again, within the last 5 minutes", reqID)
		return
	}

	r = r.WithContext(ctx)
	if req.Stream {
		h.stream(w, r, path, req, entry, signedIn, caller.ID, act, session)
		return
	}
	if req.Need == clusteraccess.Change && !req.DryRun {
		if err := h.log.Record(ctx, entry); err != nil {
			fail("write the entry", err)
			return
		}
	}
	limited, cancel := context.WithTimeout(ctx, clusterAnswer)
	defer cancel()
	answer := &codeWriter{ResponseWriter: w}
	h.gate.Forward(answer, r.WithContext(limited), path, caller.ID, req)
	if req.Need == clusteraccess.Change && !req.DryRun && answer.code >= 400 {
		// The entry above says that it was asked for; this, that it wasn't
		// done. The cluster's words can repeat a value, so they stay out.
		if err := h.recordDenied(context.WithoutCancel(ctx), audit.KindClusterObject, target,
			fmt.Sprintf("deny: %s at /: the cluster refused it (%d)", act.Name, answer.code)); err != nil {
			log.Printf("api: audit a change that the cluster refused (request %s): %v", reqID, err)
		}
	}
}

// Why an open answer ended, as the activity log has it.
const (
	clusterEndClosed  = "closed"
	clusterEndAccess  = "notAllowed"
	clusterEndTime    = "timeLimit"
	clusterEndStopped = "serendipStopped"
)

// stream passes on an answer that stays open. It ends at once when its
// person is blocked or signed out everywhere, and within ClusterRecheck when
// their sign-in ends or their role goes.
func (h *clusterAccessHandler) stream(w http.ResponseWriter, r *http.Request, path string, req clusteraccess.Request, entry store.ClusterAccessEntry,
	s *signIn, person string, act policy.Action, session bool) {
	reqID := audit.RequestIDFrom(r.Context())
	release, full := h.take(person)
	if full != "" {
		WriteProblem(w, http.StatusTooManyRequests, "too many requests", full, reqID)
		return
	}
	defer release()
	began := h.now()
	if session {
		entry.Session = id.New()
		if err := h.log.Record(r.Context(), entry); err != nil {
			log.Printf("api: kubectl: write the entry (request %s): %v", reqID, err)
			WriteProblem(w, http.StatusServiceUnavailable, "service unavailable", "Serendip couldn't write this down, so it wasn't opened. Try again", reqID)
			return
		}
	}
	// The server's own limits are for ordinary answers.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	signedIn, stop := whileSignedIn(r.Context())
	defer stop()
	ctx, cancel := context.WithCancelCause(signedIn)
	defer cancel(nil)
	ended := func(why string) { cancel(errors.New(why)) }
	t := time.AfterFunc(ClusterSessionLimit, func() { ended(clusterEndTime) })
	defer t.Stop()
	go func() {
		tick := time.NewTicker(h.recheck)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.stopping:
				ended(clusterEndStopped)
				return
			case <-tick.C:
				if !h.still(ctx, s, act) {
					ended(clusterEndAccess)
					return
				}
			}
		}
	}()
	h.gate.Forward(w, r.WithContext(ctx), path, person, req)
	if !session {
		return
	}
	entry.EndedBecause = clusterEndClosed
	if c := context.Cause(ctx); c != nil && !errors.Is(c, context.Canceled) {
		entry.EndedBecause = c.Error()
	} else if signedIn.Err() != nil && r.Context().Err() == nil {
		entry.EndedBecause = clusterEndAccess
	}
	seconds := int64(h.now().Sub(began) / time.Second)
	entry.Seconds, entry.Changes = &seconds, nil
	if err := h.log.Record(context.WithoutCancel(r.Context()), entry); err != nil {
		log.Printf("api: kubectl: write a session's end (request %s): %v", reqID, err)
	}
}

// still says whether the person may go on. A check that fails ends it, as
// it can't be told.
func (h *clusterAccessHandler) still(ctx context.Context, s *signIn, act policy.Action) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	p, ok, err := s.still(ctx)
	if err != nil || !ok {
		return false
	}
	caller, _ := personPrincipal(ctx, h.members, p)
	d, err := h.decide(ctx, caller, act, resource.RootScope)
	return err == nil && d.Effect == policy.Allow
}

// codeWriter notes the answer's code.
type codeWriter struct {
	http.ResponseWriter
	code int
}

func (c *codeWriter) WriteHeader(code int) {
	if c.code == 0 && code >= 200 {
		c.code = code
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *codeWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }

// kubectlErrors has every refusal under /v1/cluster/ reach kubectl in the
// one form that it shows the words of: the cluster's own Status. Sign-in's
// and the other gates' are among them, so it's outside all of them.
func kubectlErrors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, clusterPath) {
			next.ServeHTTP(w, r)
			return
		}
		s := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(s, r)
		s.finish()
	})
}

type statusWriter struct {
	http.ResponseWriter
	code    int
	problem bool
	body    bytes.Buffer
}

func (s *statusWriter) WriteHeader(code int) {
	if s.code != 0 {
		return
	}
	if code >= 200 || code == http.StatusSwitchingProtocols {
		s.code = code
	}
	if s.problem = code >= 400 && strings.HasPrefix(s.Header().Get("Content-Type"), "application/problem+json"); !s.problem {
		s.ResponseWriter.WriteHeader(code)
	}
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.code == 0 {
		s.WriteHeader(http.StatusOK)
	}
	if s.problem {
		return s.body.Write(b)
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

var statusReasons = map[int]string{http.StatusUnauthorized: "Unauthorized", http.StatusForbidden: "Forbidden", http.StatusNotFound: "NotFound",
	http.StatusTooManyRequests: "TooManyRequests", http.StatusServiceUnavailable: "ServiceUnavailable", http.StatusRequestEntityTooLarge: "RequestEntityTooLarge"}

func (s *statusWriter) finish() {
	if !s.problem {
		return
	}
	var p struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(s.body.Bytes(), &p)
	message := "Serendip: " + p.Detail
	if p.Detail == "" {
		message = "Serendip: " + p.Title
	}
	out, _ := json.Marshal(map[string]any{"kind": "Status", "apiVersion": "v1", "metadata": map[string]any{}, "status": "Failure",
		"message": message, "reason": statusReasons[s.code], "code": s.code})
	s.Header().Del("Content-Length")
	s.Header().Set("Content-Type", "application/json")
	s.ResponseWriter.WriteHeader(s.code)
	_, _ = s.ResponseWriter.Write(out)
}
