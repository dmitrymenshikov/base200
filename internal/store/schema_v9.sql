-- Base200 schema v9: backup policies, backups and panel snapshots.

CREATE TABLE IF NOT EXISTS backup_policies (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    owner_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name      TEXT NOT NULL,
    site_ids  TEXT NOT NULL DEFAULT '[]',
    db_ids    TEXT NOT NULL DEFAULT '[]',
    schedule  TEXT NOT NULL DEFAULT '0 3 * * *',
    retention INTEGER NOT NULL DEFAULT 7,
    format    TEXT NOT NULL DEFAULT 'tar.gz',
    enabled   INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS backups (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    policy_id   INTEGER NOT NULL DEFAULT 0,
    kind        TEXT NOT NULL DEFAULT 'user',
    name        TEXT NOT NULL DEFAULT '',
    path        TEXT NOT NULL DEFAULT '',
    size_bytes  INTEGER NOT NULL DEFAULT 0,
    checksum    TEXT NOT NULL DEFAULT '',
    status      TEXT NOT NULL DEFAULT 'running',
    error       TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_backups_policy ON backups(policy_id);
