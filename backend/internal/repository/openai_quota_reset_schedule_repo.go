package repository

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type openAIQuotaResetScheduleRepo struct{ db *sql.DB }

func NewOpenAIQuotaResetScheduleRepository(db *sql.DB) service.OpenAIQuotaResetScheduleRepository {
	return &openAIQuotaResetScheduleRepo{db: db}
}

const resetScheduleFields = `account_id, id, scheduled_at, status, finished_at, error_code`

func scanResetSchedule(row interface{ Scan(...any) error }) (*service.OpenAIQuotaResetSchedule, error) {
	var job service.OpenAIQuotaResetSchedule
	err := row.Scan(&job.AccountID, &job.ID, &job.ScheduledAt, &job.Status, &job.FinishedAt, &job.ErrorCode)
	return &job, err
}

func (r *openAIQuotaResetScheduleRepo) List(ctx context.Context, ids []int64) (map[int64]*service.OpenAIQuotaResetSchedule, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+resetScheduleFields+` FROM openai_quota_reset_schedules WHERE account_id = ANY($1)`, pq.Array(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := make(map[int64]*service.OpenAIQuotaResetSchedule)
	for rows.Next() {
		job, err := scanResetSchedule(rows)
		if err != nil {
			return nil, err
		}
		jobs[job.AccountID] = job
	}
	return jobs, rows.Err()
}

// An edit must still refer to the pending revision the operator saw. Never
// turn a delayed edit into a second redemption after a worker claimed the first.
func (r *openAIQuotaResetScheduleRepo) Save(ctx context.Context, job *service.OpenAIQuotaResetSchedule, previousID string) error {
	var row *sql.Row
	if previousID == "" {
		row = r.db.QueryRowContext(ctx, `
            INSERT INTO openai_quota_reset_schedules (account_id, id, scheduled_at)
            VALUES ($1, $2, $3)
            ON CONFLICT (account_id) DO UPDATE SET id = EXCLUDED.id, scheduled_at = EXCLUDED.scheduled_at,
                status = 'pending', started_at = NULL, finished_at = NULL, error_code = ''
            WHERE openai_quota_reset_schedules.status NOT IN ('pending', 'running')
            RETURNING status`, job.AccountID, job.ID, job.ScheduledAt)
	} else {
		row = r.db.QueryRowContext(ctx, `
            UPDATE openai_quota_reset_schedules SET id = $2, scheduled_at = $3
            WHERE account_id = $1 AND id = $4 AND status = 'pending'
            RETURNING status`, job.AccountID, job.ID, job.ScheduledAt, previousID)
	}
	return resetScheduleWriteError(row.Scan(&job.Status))
}

func resetScheduleWriteError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrOpenAIResetScheduleChanged
	}
	return err
}

func (r *openAIQuotaResetScheduleRepo) Cancel(ctx context.Context, accountID int64, id string) error {
	return resetScheduleWriteError(r.db.QueryRowContext(ctx, `
        DELETE FROM openai_quota_reset_schedules WHERE account_id = $1 AND id = $2 AND status = 'pending'
        RETURNING id`, accountID, id).Scan(&id))
}

// A crashed worker may already have spent a credit. Mark abandoned claims
// unknown instead of re-issuing a non-refundable request against the next card.
func (r *openAIQuotaResetScheduleRepo) ClaimDue(ctx context.Context) (*service.OpenAIQuotaResetSchedule, error) {
	job, err := scanResetSchedule(r.db.QueryRowContext(ctx, `
        UPDATE openai_quota_reset_schedules SET
            status = CASE WHEN status = 'running' THEN 'unknown'
                          WHEN scheduled_at < NOW() - INTERVAL '5 minutes' THEN 'missed'
                          ELSE 'running' END,
            started_at = COALESCE(started_at, NOW()),
            finished_at = CASE WHEN status = 'running' OR scheduled_at < NOW() - INTERVAL '5 minutes' THEN NOW() END
        WHERE account_id = (
            SELECT account_id FROM openai_quota_reset_schedules
            WHERE status IN ('pending', 'running') AND scheduled_at <= NOW()
              AND (status = 'pending' OR started_at < NOW() - INTERVAL '2 minutes')
            ORDER BY scheduled_at, account_id LIMIT 1 FOR UPDATE SKIP LOCKED
        ) RETURNING `+resetScheduleFields))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return job, err
}

func (r *openAIQuotaResetScheduleRepo) Finish(ctx context.Context, job *service.OpenAIQuotaResetSchedule) error {
	return resetScheduleWriteError(r.db.QueryRowContext(ctx, `
        UPDATE openai_quota_reset_schedules SET status = $3, error_code = $4, finished_at = NOW()
        WHERE account_id = $1 AND id = $2 AND status = 'running'
        RETURNING finished_at`, job.AccountID, job.ID, job.Status, job.ErrorCode).Scan(&job.FinishedAt))
}
