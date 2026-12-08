-- S13: database users get an access level (read / read+write / all), and jobs
-- expose a short human-readable progress line for long-running operations.
-- Both columns are additive so an installed panel upgrades without data loss.

ALTER TABLE db_users ADD COLUMN privileges TEXT NOT NULL DEFAULT 'all';
ALTER TABLE jobs ADD COLUMN progress TEXT NOT NULL DEFAULT '';
