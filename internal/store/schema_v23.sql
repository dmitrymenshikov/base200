-- S23: rendered service configs are derived from structured fields and must
-- not keep secrets (Redis requirepass) in the core database or its backups.
UPDATE services SET config = '' WHERE config <> '';
