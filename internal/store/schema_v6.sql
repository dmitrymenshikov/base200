-- Base200 schema v6: managed system services.

CREATE TABLE IF NOT EXISTS services (
    name      TEXT PRIMARY KEY,
    package   TEXT NOT NULL DEFAULT '',
    unit      TEXT NOT NULL DEFAULT '',
    installed INTEGER NOT NULL DEFAULT 0,
    active    INTEGER NOT NULL DEFAULT 0,
    port      INTEGER NOT NULL DEFAULT 0,
    memory_mb INTEGER NOT NULL DEFAULT 0,
    bind      TEXT NOT NULL DEFAULT '127.0.0.1',
    config    TEXT NOT NULL DEFAULT ''
);
