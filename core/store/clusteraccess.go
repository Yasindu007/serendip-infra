package store

import "context"

// ClusterAccessLog keeps what people do straight in the cluster with their
// own tool (spec 041, ADR 0039). It's written before it's done: without an
// entry there is no change.
type ClusterAccessLog interface {
	// Record writes one entry. The caller is the context's.
	Record(ctx context.Context, e ClusterAccessEntry) error
	// EndLeftOpen writes an end for each session that has none: Serendip
	// stopped without writing it.
	EndLeftOpen(ctx context.Context, because string) error
}

// ClusterAccessEntry is one change, or one end of a session.
type ClusterAccessEntry struct {
	// Verb and Object are in the cluster's own words.
	Verb      string `json:"verb"`
	Object    string `json:"object"`
	Namespace string `json:"namespace,omitempty"`
	// Changes are the fields written. Never a value that may be secret.
	Changes []string `json:"changes,omitempty"`
	// Session is a shell's or a port-forward's, whose end names it again.
	Session      string `json:"session,omitempty"`
	EndedBecause string `json:"endedBecause,omitempty"`
	Seconds      *int64 `json:"seconds,omitempty"`
}

// Target names the object, with its namespace.
func (e ClusterAccessEntry) Target() string {
	if e.Namespace == "" {
		return e.Object
	}
	return e.Namespace + "/" + e.Object
}
