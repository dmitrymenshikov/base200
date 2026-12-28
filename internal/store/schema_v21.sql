-- S17: shared service credentials (Redis/RabbitMQ) and site worker daemons.
ALTER TABLE services ADD COLUMN username TEXT NOT NULL DEFAULT '';
ALTER TABLE services ADD COLUMN password_enc TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS site_workers (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id    INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    command    TEXT NOT NULL,
    unit       TEXT NOT NULL UNIQUE,
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    UNIQUE(site_id, name)
);
CREATE INDEX IF NOT EXISTS idx_site_workers_site ON site_workers(site_id);
