// Package clusteraccess is a person's own tool (kubectl) at the cluster's
// API, through Serendip (spec 041, ADR 0039 and 0040): what a request is, and
// what the compute capability's provider does with one that's allowed. Who
// may send it, and its entry in the activity log, are the API's.
package clusteraccess

import (
	"context"
	"net/http"
)

// Need is the right a request takes. Each is a role's at "/".
type Need string

const (
	// Read looks at objects. Never a Secret.
	Read Need = "read"
	// Logs reads what an app writes: not every role that reads may.
	Logs Need = "logs"
	// PlatformLogs reads what the platform's own services write.
	PlatformLogs Need = "platformLogs"
	// Change creates or changes an object, or deletes a pod.
	Change Need = "change"
	// Shell is inside a container: a command, or its screen.
	Shell Need = "shell"
	// Forward is a connection to a pod's port.
	Forward Need = "forward"
)

// Writes says whether it takes an entry in the activity log first.
func (n Need) Writes() bool { return n == Change || n == Shell || n == Forward }

// Request is a request that's on the provider's list.
type Request struct {
	Need Need
	// Verb and Object are in the cluster's own words: "patch",
	// "deployments/scale web".
	Verb, Object string
	// Place is where the object is, "" for the whole cluster.
	Place string
	// Changes are the fields a change writes, and what it sets for the few
	// that say what happens (how many copies). Never another value.
	Changes []string
	// Stream is open until one side ends it: a watch, followed logs, a
	// shell, a port-forward.
	Stream bool
	// DryRun changes nothing.
	DryRun bool
}

// Refused is a request that isn't passed on, in words for its person.
type Refused struct{ Why string }

func (r *Refused) Error() string { return r.Why }

// Gate passes requests on.
type Gate interface {
	// Read says what r asks, or a *Refused when it isn't on the list. path
	// is the cluster's own, from its root. It leaves r's body readable.
	Read(r *http.Request, path string) (Request, error)
	// Environment is the Environment whose apps are in place, "" for a
	// place of no Environment's.
	Environment(ctx context.Context, place string) (string, error)
	// Guarded is nil while the cluster itself refuses what Serendip does:
	// without that, only reading is passed on.
	Guarded(ctx context.Context) error
	// Forward passes r on as the person and answers w, until the request or
	// its context ends.
	Forward(w http.ResponseWriter, r *http.Request, path, person string, req Request)
}
