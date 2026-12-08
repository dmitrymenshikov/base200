-- Base200 schema v3: sites and nginx presets.

CREATE TABLE IF NOT EXISTS presets (
    id                INTEGER PRIMARY KEY AUTOINCREMENT,
    key               TEXT NOT NULL UNIQUE,
    name              TEXT NOT NULL,
    description       TEXT NOT NULL DEFAULT '',
    category          TEXT NOT NULL DEFAULT '',
    version           TEXT NOT NULL DEFAULT '',
    template          TEXT NOT NULL,
    is_system         INTEGER NOT NULL DEFAULT 0,
    origin_key        TEXT NOT NULL DEFAULT '',
    update_available  INTEGER NOT NULL DEFAULT 0,
    created_at        TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at        TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS sites (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    name            TEXT NOT NULL UNIQUE,
    domain          TEXT NOT NULL UNIQUE,
    aliases         TEXT NOT NULL DEFAULT '[]',
    root            TEXT NOT NULL,
    preset_key      TEXT NOT NULL DEFAULT '',
    php_version     TEXT NOT NULL DEFAULT '8.4',
    is_active       INTEGER NOT NULL DEFAULT 1,
    custom_index    TEXT NOT NULL DEFAULT '',
    directives      TEXT NOT NULL DEFAULT '',
    config_path     TEXT NOT NULL DEFAULT '',
    config_snapshot TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at      TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_sites_preset ON sites(preset_key);
