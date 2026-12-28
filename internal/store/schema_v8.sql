-- Base200 schema v8: site web features, cron jobs and security state.

CREATE TABLE IF NOT EXISTS site_features (
    site_id  INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    feature  TEXT NOT NULL,
    enabled  INTEGER NOT NULL DEFAULT 0,
    settings TEXT NOT NULL DEFAULT '{}',
    PRIMARY KEY (site_id, feature)
);

CREATE TABLE IF NOT EXISTS cron_jobs (
    id       INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id  INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    site_id  INTEGER NOT NULL DEFAULT 0,
    schedule TEXT NOT NULL,
    command  TEXT NOT NULL,
    enabled  INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_cron_user ON cron_jobs(user_id);
