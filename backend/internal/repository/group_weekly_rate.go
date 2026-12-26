package repository

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

// Count all live bindings before checking the account type. Disabling or
// rate-limiting a second account must not turn a pool into a single-account group.
// Only project the quota fields, never credentials or other account metadata.
const groupWeeklyRateSQL = `
	SELECT single_group.group_id, jsonb_build_object(
		'codex_7d_used_percent', a.extra->'codex_7d_used_percent',
		'codex_7d_reset_at', a.extra->'codex_7d_reset_at',
		'codex_7d_reset_after_seconds', a.extra->'codex_7d_reset_after_seconds',
		'codex_usage_updated_at', a.extra->'codex_usage_updated_at',
		'codex_7d_window_minutes', a.extra->'codex_7d_window_minutes',
		'codex_7d_window_pending', a.extra->'codex_7d_window_pending'
	)
	FROM (
		SELECT ag.group_id, MIN(bound.id) AS account_id
		FROM account_groups ag JOIN accounts bound ON bound.id = ag.account_id
		WHERE ag.group_id = ANY($1) AND bound.deleted_at IS NULL
		GROUP BY ag.group_id HAVING COUNT(*) = 1
	) single_group JOIN accounts a ON a.id = single_group.account_id
	WHERE a.platform = $2 AND a.type IN ($3, $4) AND a.parent_account_id IS NULL`

func (r *groupRepository) WeeklyRateSnapshots(ctx context.Context, ids []int64) (map[int64]map[string]any, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if len(ids) > 1 {
		return r.loadWeeklyRateSnapshots(ctx, ids)
	}
	// Coalesce simultaneous requests only. Never cache membership or a quote
	// across requests, window changes, or a manual reset.
	value, err, _ := r.weeklyRateLoads.Do(strconv.FormatInt(ids[0], 10), func() (any, error) {
		return r.loadWeeklyRateSnapshots(ctx, ids)
	})
	if err != nil {
		return nil, err
	}
	snapshots, _ := value.(map[int64]map[string]any)
	return snapshots, nil
}

func (r *groupRepository) loadWeeklyRateSnapshots(ctx context.Context, ids []int64) (map[int64]map[string]any, error) {
	rows, err := r.sql.QueryContext(ctx, groupWeeklyRateSQL, pq.Array(ids), service.PlatformOpenAI, service.AccountTypeOAuth, service.AccountTypeSetupToken)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	snapshots := make(map[int64]map[string]any, len(ids))
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var extra map[string]any
		if err := json.Unmarshal(raw, &extra); err != nil {
			return nil, err
		}
		snapshots[id] = extra
	}
	return snapshots, rows.Err()
}
