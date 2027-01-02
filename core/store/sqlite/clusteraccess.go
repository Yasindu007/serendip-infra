package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/serendip-infra/serendip-infra/core/audit"
	"github.com/serendip-infra/serendip-infra/core/id"
	"github.com/serendip-infra/serendip-infra/core/store"
)

// ClusterAccess writes what people do straight in the cluster, with their
// own tool, to the activity log (spec 041, ADR 0039).
type ClusterAccess struct{ db *sql.DB }

// NewClusterAccess returns the writer on db.
func NewClusterAccess(db *sql.DB) *ClusterAccess { return &ClusterAccess{db: db} }

var _ store.ClusterAccessLog = (*ClusterAccess)(nil)

// clusterAccessNote is what a row says. Its field names are in audit's
// shown fields. It has no value of what was changed, which may be secret.
type clusterAccessNote struct {
	Kubectl store.ClusterAccessEntry `json:"kubectl"`
}

// Record writes e (store.ClusterAccessLog).
func (c *ClusterAccess) Record(ctx context.Context, e store.ClusterAccessEntry) error {
	return c.record(ctx, e, audit.Record{Actor: audit.ActorFrom(ctx), Interface: audit.InterfaceFrom(ctx),
		PolicyDecision: audit.PolicyDecisionFrom(ctx), RequestID: audit.RequestIDFrom(ctx),
		ActorSubject: audit.SubjectFrom(ctx), ActorSponsor: audit.SponsorFrom(ctx), Cause: audit.CauseFrom(ctx)})
}

func (c *ClusterAccess) record(ctx context.Context, e store.ClusterAccessEntry, rec audit.Record) error {
	fail := func(err error) error { return fmt.Errorf("sqlite: record a change in the cluster: %w", err) }
	after, err := json.Marshal(clusterAccessNote{e})
	if err != nil {
		return fail(err)
	}
	rec.ID, rec.Kind, rec.ResourceID, rec.After = id.New(), string(audit.KindClusterObject), e.Target(), after
	rec.At, rec.Verb, rec.Result = time.Now().UTC(), audit.VerbAction, audit.ResultDone
	if e.Session != "" {
		rec.Verb = audit.VerbSession
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback() //nolint:errcheck // a no-op after Commit
	if err := writeAudit(ctx, tx, rec); err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

// EndLeftOpen writes an end for each session that has none
// (store.ClusterAccessLog).
func (c *ClusterAccess) EndLeftOpen(ctx context.Context, because string) error {
	rows, err := c.db.QueryContext(ctx, `SELECT actor, interface, coalesce(actor_subject, ''), after FROM audit_log AS began
		WHERE kind = ?1 AND verb = ?2 AND json_extract(after, '$.kubectl.endedBecause') IS NULL AND NOT EXISTS (
			SELECT 1 FROM audit_log AS ended WHERE ended.kind = began.kind AND ended.resource_id = began.resource_id AND ended.verb = ?2
			AND json_extract(ended.after, '$.kubectl.session') = json_extract(began.after, '$.kubectl.session')
			AND json_extract(ended.after, '$.kubectl.endedBecause') IS NOT NULL)`,
		string(audit.KindClusterObject), string(audit.VerbSession))
	if err != nil {
		return fmt.Errorf("sqlite: sessions in the cluster without an end: %w", err)
	}
	type left struct {
		e   store.ClusterAccessEntry
		rec audit.Record
	}
	var all []left
	for rows.Next() {
		var l left
		var after string
		var note clusterAccessNote
		if err = rows.Scan(&l.rec.Actor, &l.rec.Interface, &l.rec.ActorSubject, &after); err != nil {
			break
		}
		if err = json.Unmarshal([]byte(after), &note); err != nil {
			break
		}
		l.e = note.Kubectl
		all = append(all, l)
	}
	if err == nil {
		err = rows.Err()
	}
	rows.Close()
	if err != nil {
		return fmt.Errorf("sqlite: sessions in the cluster without an end: %w", err)
	}
	for _, l := range all {
		l.e.EndedBecause = because
		if err := c.record(ctx, l.e, l.rec); err != nil {
			return err
		}
	}
	return nil
}
