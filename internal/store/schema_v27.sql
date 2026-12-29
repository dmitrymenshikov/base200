-- S27: one database belongs to at most one site. Existing duplicates keep the
-- newest binding; a unique index guarantees the rule for future writes.
DELETE FROM site_databases WHERE rowid NOT IN (
    SELECT MAX(rowid) FROM site_databases GROUP BY database_id
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_site_databases_one_site ON site_databases(database_id);
