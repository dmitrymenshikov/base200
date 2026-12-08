-- Base200 schema v14: configurable gzip compression for backup policies.
-- Retention (existing column) now means the number of archives to keep and is
-- enforced by the backup job, not just displayed in the UI.

ALTER TABLE backup_policies ADD COLUMN compression_level INTEGER NOT NULL DEFAULT 3;
CREATE INDEX IF NOT EXISTS idx_backups_policy_prune ON backups(policy_id, status, id);
