-- S12: databases, database users, site bindings, per-site Basic Auth users and
-- full redirect rules. Core state stays in SQLite; none of these tables ever
-- connects to PostgreSQL/Redis/Memcached, so the panel keeps working when a
-- site DBMS is down.

CREATE TABLE IF NOT EXISTS databases (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL UNIQUE,
    engine      TEXT NOT NULL DEFAULT 'postgresql',
    owner_id    INTEGER NOT NULL DEFAULT 0,
    redis_db    INTEGER NOT NULL DEFAULT 0,
    status      TEXT NOT NULL DEFAULT 'present',
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at  TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS db_users (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    database_id  INTEGER NOT NULL REFERENCES databases(id) ON DELETE CASCADE,
    username     TEXT NOT NULL,
    password_enc TEXT NOT NULL,
    owner_id     INTEGER NOT NULL DEFAULT 0,
    created_at   TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE (database_id, username)
);

CREATE TABLE IF NOT EXISTS site_databases (
    site_id      INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    database_id  INTEGER NOT NULL REFERENCES databases(id) ON DELETE CASCADE,
    is_primary   INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (site_id, database_id)
);

CREATE TABLE IF NOT EXISTS basic_auth_users (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id       INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    username      TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    created_at    TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE (site_id, username)
);

CREATE TABLE IF NOT EXISTS redirects (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    site_id    INTEGER NOT NULL REFERENCES sites(id) ON DELETE CASCADE,
    source     TEXT NOT NULL,
    target     TEXT NOT NULL,
    code       INTEGER NOT NULL DEFAULT 301,
    enabled    INTEGER NOT NULL DEFAULT 1,
    priority   INTEGER NOT NULL DEFAULT 100,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_db_users_database ON db_users(database_id);
CREATE INDEX IF NOT EXISTS idx_site_databases_database ON site_databases(database_id);
CREATE INDEX IF NOT EXISTS idx_basic_auth_site ON basic_auth_users(site_id);
CREATE INDEX IF NOT EXISTS idx_redirects_site ON redirects(site_id, priority);
