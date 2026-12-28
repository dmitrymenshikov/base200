-- S25: per-site retention horizon for usage metrics (0 = global default 30 days).
ALTER TABLE sites ADD COLUMN usage_retention_days INTEGER NOT NULL DEFAULT 0;
