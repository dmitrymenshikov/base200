-- S15: nginx preset ownership and protection.
-- owner_id = 0 means a shared preset (system etalon or admin-created): every
-- user can use and clone it, nobody but an administrator can edit it.
-- A non-zero owner_id is a client's private preset.
ALTER TABLE presets ADD COLUMN owner_id INTEGER NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS idx_presets_owner ON presets(owner_id);
