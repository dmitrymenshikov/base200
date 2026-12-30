-- Base200 schema v28: separate per-target backup records with target metadata.
ALTER TABLE backups ADD COLUMN target_type TEXT NOT NULL DEFAULT '';
ALTER TABLE backups ADD COLUMN target_id INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_backups_policy_target ON backups(policy_id, target_type, target_id, id);
