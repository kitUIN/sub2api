-- Empty settings retain the original weekly pricing algorithm for existing groups.
ALTER TABLE groups ADD COLUMN IF NOT EXISTS weekly_rate_config JSONB NOT NULL DEFAULT '{}'::jsonb;
