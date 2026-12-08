-- Base200 schema v4: PHP version registry, modules and per-site settings.

CREATE TABLE IF NOT EXISTS php_versions (
    version         TEXT PRIMARY KEY,
    status          TEXT NOT NULL DEFAULT 'active',
    eol_date        TEXT NOT NULL DEFAULT '',
    security_date   TEXT NOT NULL DEFAULT '',
    installed       INTEGER NOT NULL DEFAULT 0,
    enabled         INTEGER NOT NULL DEFAULT 0,
    is_default      INTEGER NOT NULL DEFAULT 0,
    metadata_source TEXT NOT NULL DEFAULT 'builtin'
);

CREATE TABLE IF NOT EXISTS php_modules (
    version   TEXT NOT NULL,
    name      TEXT NOT NULL,
    installed INTEGER NOT NULL DEFAULT 0,
    enabled   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (version, name)
);

ALTER TABLE sites ADD COLUMN php_settings TEXT NOT NULL DEFAULT '{}';
