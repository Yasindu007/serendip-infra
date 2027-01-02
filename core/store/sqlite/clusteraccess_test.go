package sqlite_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/audit"
	"github.com/serendip-infra/serendip-infra/core/store"
	"github.com/serendip-infra/serendip-infra/core/store/sqlite"
)

// A session that Serendip stopped under gets its end once, in the name of
// who opened it. One that has an end gets no other.
func TestClusterAccess_EndLeftOpen(t *testing.T) {
	db, err := sqlite.Open(t.Context(), filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlite.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	log := sqlite.NewClusterAccess(db)
	ctx := audit.WithActor(context.Background(), "person:pat")
	for _, e := range []store.ClusterAccessEntry{
		{Verb: "exec", Object: "pods a", Namespace: "shop", Session: "open"},
		{Verb: "exec", Object: "pods a", Namespace: "shop", Session: "closed"},
		{Verb: "exec", Object: "pods a", Namespace: "shop", Session: "closed", EndedBecause: "it was closed"},
		{Verb: "patch", Object: "deployments web", Namespace: "shop"},
	} {
		if err := log.Record(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := log.EndLeftOpen(audit.WithActor(context.Background(), "system:start"), "Serendip stopped"); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.Query(`SELECT actor || ' ' || resource_id || ' ' || json_extract(after, '$.kubectl.session') || ' ' || json_extract(after, '$.kubectl.endedBecause')
		FROM audit_log WHERE json_extract(after, '$.kubectl.endedBecause') IS NOT NULL ORDER BY rowid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		got = append(got, s)
	}
	if want := []string{"person:pat shop/pods a closed it was closed", "person:pat shop/pods a open Serendip stopped"}; !slices.Equal(got, want) {
		t.Errorf("ends = %q", got)
	}
}
