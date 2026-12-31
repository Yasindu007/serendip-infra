package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/serendip-infra/serendip-infra/core/graph"
	"github.com/serendip-infra/serendip-infra/core/resource"
	"github.com/serendip-infra/serendip-infra/core/store"
)

// NodePoolDeleteGuard keeps the built-in pools, and a pool while a machine
// is in it or an app asks for it: its apps would have nowhere to run.
func NodePoolDeleteGuard(ctx context.Context, q graph.Queryer, id string, _ json.RawMessage) error {
	if resource.BuiltInPool(id) {
		return fmt.Errorf("%w: every install has the built-in pools", store.ErrInUse)
	}
	rows, err := q.QueryContext(ctx, `
		SELECT kind, count(*) FROM resources
		WHERE json_extract(spec, '$.pool') = ?1 AND (kind IN ('Component', 'Environment')
			OR kind = 'Node' AND json_extract(spec, '$.role') = 'worker' AND json_extract(status, '$.phase') <> 'Removed')
		GROUP BY kind
		UNION ALL
		SELECT 'join request', count(*) FROM resources
		WHERE kind = 'Approval' AND json_extract(spec, '$.action.pool') = ?1 AND json_extract(status, '$.phase') IN ('Pending', 'Approved')
		HAVING count(*) > 0`, id)
	if err != nil {
		return fmt.Errorf("sqlite: find what uses NodePool %s: %w", id, err)
	}
	defer rows.Close()
	words := map[string]string{"Node": "machines in it", "Component": "Components asking for it", "Environment": "Environments asking for it",
		"join request": "open approvals naming it"}
	var uses []string
	for rows.Next() {
		var kind string
		var n int
		if err := rows.Scan(&kind, &n); err != nil {
			return fmt.Errorf("sqlite: find what uses NodePool %s: %w", id, err)
		}
		uses = append(uses, fmt.Sprintf("%d %s", n, words[kind]))
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("sqlite: find what uses NodePool %s: %w", id, err)
	}
	if len(uses) > 0 {
		return fmt.Errorf("%w: the pool has %s; move them first", store.ErrInUse, strings.Join(uses, ", "))
	}
	return nil
}
