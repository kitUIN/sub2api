-- One explicit admin action per account, independent of editable account.extra.
-- Keep the latest result, never the upstream credit or redemption identifiers.
CREATE TABLE IF NOT EXISTS openai_quota_reset_schedules (
    account_id BIGINT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    id UUID NOT NULL,
    scheduled_at TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'running', 'success', 'no_credit', 'failed', 'unknown', 'missed')),
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    error_code TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_openai_quota_reset_due
    ON openai_quota_reset_schedules (scheduled_at, account_id)
    WHERE status IN ('pending', 'running');
