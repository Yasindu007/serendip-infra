package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/serendip-infra/serendip-infra/core/audit"
	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/topology"
)

// FailureHandler says what a machine's failure does (spec 041 plan decision
// 7): to one app, to everything on one machine, and to apps now. The words
// are core's, so every interface says the same. Azure's nearest are Resource
// Health and an availability set's description.
type FailureHandler struct {
	deploys store.Store[resource.DeploymentSpec, resource.DeploymentStatus]
	envs    store.Store[resource.EnvironmentSpec, resource.EnvironmentStatus]
	nodes   store.Store[resource.NodeSpec, resource.NodeStatus]
	copies  copiesDefault
	cluster NodeCluster

	// The cluster is read at most once in failuresFor, whoever asks.
	mu   sync.Mutex
	read []reconcile.AppFailure
	at   time.Time
	now  func() time.Time
}

const failuresFor = 10 * time.Second

func (h *FailureHandler) Register(mux Mux) {
	mux.HandleFunc("GET /v1/failures", h.list)
	mux.HandleFunc("GET /v1/deployments/{id}/failure", h.deployment)
	mux.HandleFunc("GET /v1/nodes/{id}/failure", h.node)
	mux.HandleFunc("GET /v1/environments/{id}/copies", h.defaults)
}

// failureRoutes: who may read an app reads where it runs too, by the
// machines' names: what a failure does can't be said without them (spec 041
// plan decision 7). Anything else about a machine takes reading the Node.
func failureRoutes() map[string]rule {
	return map[string]rule{
		// Filtered by its handler to the Deployments the caller may read.
		"GET /v1/failures":                 {list: true, kind: resource.KindDeployment},
		"GET /v1/deployments/{id}/failure": {action: action(resource.KindDeployment, "read"), target: targetResource, kind: resource.KindDeployment},
		"GET /v1/nodes/{id}/failure":       {action: action(resource.KindNode, "read"), target: targetResource, kind: resource.KindNode},
		"GET /v1/environments/{id}/copies": {action: action(resource.KindEnvironment, "read"), target: targetResource, kind: resource.KindEnvironment},
	}
}

func (h *FailureHandler) apps(ctx context.Context) ([]reconcile.AppFailure, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.read != nil && h.now().Sub(h.at) < failuresFor {
		return h.read, nil
	}
	apps, err := h.cluster.Failures.Apps(ctx)
	if err != nil {
		return nil, err
	}
	h.read, h.at = apps, h.now()
	return apps, nil
}

// readable are the apps the caller may read, and how many there are.
func readableFailures(ctx context.Context, apps []reconcile.AppFailure) ([]reconcile.AppFailure, error) {
	out := []reconcile.AppFailure{}
	for _, a := range apps {
		ok, err := allowedAt(ctx, action(resource.KindDeployment, "read"), resource.Scope{Kind: resource.KindDeployment, ID: a.Deployment})
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// unread answers that the cluster couldn't be read, or isn't there.
func (h *FailureHandler) unread(w http.ResponseWriter, r *http.Request, err error) {
	reqID := audit.RequestIDFrom(r.Context())
	if err != nil {
		log.Printf("api: what a failure does (request %s): %v", reqID, err)
	}
	WriteProblem(w, http.StatusServiceUnavailable, "service unavailable", "where apps run couldn't be read from the cluster", reqID)
}

// list is what machines that are off do now. While all are on it doesn't ask
// the cluster.
func (h *FailureHandler) list(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	out := []reconcile.AppFailure{}
	if h.cluster.Failures != nil {
		off, err := h.cluster.Failures.AnyOff(ctx)
		if err != nil {
			writeStoreErr(w, r, err)
			return
		}
		if off {
			apps, err := h.apps(ctx)
			if err != nil {
				h.unread(w, r, err)
				return
			}
			affected := slices.DeleteFunc(slices.Clone(apps), func(a reconcile.AppFailure) bool { return a.Now == nil })
			if out, err = readableFailures(ctx, affected); err != nil {
				writeStoreErr(w, r, err)
				return
			}
			for i := range out {
				d, err := h.deploys.Get(ctx, out[i].Deployment)
				if err != nil && !errors.Is(err, store.ErrNotFound) {
					writeStoreErr(w, r, err)
					return
				}
				out[i].Name = d.Metadata.Name
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *FailureHandler) deployment(w http.ResponseWriter, r *http.Request) {
	ctx, id := r.Context(), r.PathValue("id")
	if _, err := h.deploys.Get(ctx, id); err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if h.cluster.Failures == nil {
		h.unread(w, r, nil)
		return
	}
	apps, err := h.apps(ctx)
	if err != nil {
		h.unread(w, r, err)
		return
	}
	for _, a := range apps {
		if a.Deployment == id {
			writeJSON(w, http.StatusOK, a)
			return
		}
	}
	writeJSON(w, http.StatusOK, reconcile.AppFailure{Deployment: id, IfFails: topology.AppCopies{}.IfFails("")})
}

// nodeFailureApp is one app with a copy on the machine.
type nodeFailureApp struct {
	Deployment string `json:"deployment"`
	topology.Failure
}

// nodeFailure is what stops with one machine.
type nodeFailure struct {
	Text string           `json:"text"`
	Apps []nodeFailureApp `json:"apps"`
	// OtherApps counts those the caller may not read.
	OtherApps int `json:"otherApps,omitempty"`
	// Services are the platform's own that run nowhere else.
	Services []string `json:"services,omitempty"`
	Unknown  []string `json:"unknown,omitempty"`
}

func (h *FailureHandler) node(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	n, err := h.nodes.Get(ctx, r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if h.cluster.Failures == nil {
		h.unread(w, r, nil)
		return
	}
	apps, err := h.apps(ctx)
	if err != nil {
		h.unread(w, r, err)
		return
	}
	name := n.Metadata.Name
	here := slices.DeleteFunc(slices.Clone(apps), func(a reconcile.AppFailure) bool { return !slices.Contains(a.Machines, name) })
	shown, err := readableFailures(ctx, here)
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	out := nodeFailure{Apps: []nodeFailureApp{}, OtherApps: len(here) - len(shown)}
	for _, a := range shown {
		out.Apps = append(out.Apps, nodeFailureApp{a.Deployment, a.OnNode(name)})
	}
	stops := 0
	for _, a := range here {
		if a.OnNode(name).Outcome != topology.GoesOn {
			stops++
		}
	}
	all, err := h.nodes.List(ctx, store.ListOptions{})
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	if f := h.cluster.PlatformWorkloads; f == nil {
		out.Unknown = append(out.Unknown, topology.LayerPlatformServices)
	} else if placed, err := f(ctx); err != nil {
		log.Printf("api: what a failure does: platform services (request %s): %v", audit.RequestIDFrom(ctx), err)
		out.Unknown = append(out.Unknown, topology.LayerPlatformServices)
	} else {
		for _, s := range reconcile.ServiceViews(placed, all) {
			if len(s.Nodes) > 0 && !slices.ContainsFunc(s.Nodes, func(m string) bool { return m != name }) && !slices.Contains(out.Services, s.Package) {
				out.Services = append(out.Services, s.Package)
			}
		}
		slices.Sort(out.Services)
	}
	out.Text = nodeFailureText(n, reconcile.AvailabilityNodes(all), len(here), stops, out.Services)
	writeJSON(w, http.StatusOK, out)
}

// nodeFailureText says which of the three goes on: Kubernetes' control plane,
// Serendip and the apps are never one answer (constitution 6).
func nodeFailureText(n resource.Node, all []topology.NodeView, apps, stops int, services []string) string {
	var out []string
	switch {
	case apps == 0:
		out = append(out, "No app runs here.")
	case stops == 0:
		out = append(out, fmt.Sprintf("%s here, and each goes on from other machines.", countOf(apps, "app has a copy", "apps have a copy")))
	default:
		out = append(out, fmt.Sprintf("%s here, and %d of them stop, for a while or until it's back.", countOf(apps, "app has a copy", "apps have a copy"), stops))
	}
	if n.Status.Primary {
		out = append(out, "Serendip itself and the gateway run here, so the console, the API and every app's address stop until it's back.")
	}
	if n.Spec.Role == resource.NodeRoleControlPlane {
		out = append(out, topology.ControlPlaneWithout(all, n.Metadata.Name))
	}
	if len(services) > 0 {
		out = append(out, "Platform services that run only here: "+strings.Join(services, ", ")+".")
	}
	return strings.Join(out, " ")
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// copiesAnswer is how many copies a new app gets in an Environment.
type copiesAnswer struct {
	// Copies is for an app with a port open to the outside (or a health
	// path) and no volume, and Background for one without.
	Copies     int    `json:"copies"`
	Text       string `json:"text"`
	Background int    `json:"background"`
	// BackgroundText and FilesText say why those get what they get.
	BackgroundText string `json:"backgroundText"`
	FilesText      string `json:"filesText"`
	// Machines can run its apps now.
	Machines int `json:"machines"`
}

func (h *FailureHandler) defaults(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	env, err := h.envs.Get(ctx, r.PathValue("id"))
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	on, err := h.copies.machines(ctx, resource.AppPool(resource.ComponentSpec{}, env.Spec))
	if err != nil {
		writeStoreErr(w, r, err)
		return
	}
	out := copiesAnswer{Machines: on}
	out.Copies, out.Text = topology.DefaultCopies(env.Spec.Production, true, false, on)
	out.Background, out.BackgroundText = topology.DefaultCopies(env.Spec.Production, false, false, on)
	_, out.FilesText = topology.DefaultCopies(env.Spec.Production, true, true, on)
	writeJSON(w, http.StatusOK, out)
}
