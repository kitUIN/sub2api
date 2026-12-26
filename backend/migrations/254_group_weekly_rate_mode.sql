-- Existing groups keep their configured rate until explicitly opted in.
ALTER TABLE groups ADD COLUMN IF NOT EXISTS weekly_rate_mode VARCHAR(16) NOT NULL DEFAULT ''
    CHECK (weekly_rate_mode IN ('', 'standard', 'weekend'));
