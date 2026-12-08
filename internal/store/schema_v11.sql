-- S12: every panel account gets a real UNIX user that owns its site files
-- and can log in over SFTP. System accounts live in their own table so the
-- existing per-site sftp_accounts (with their NOT NULL site FK) stay intact.

ALTER TABLE users ADD COLUMN system_user TEXT NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS system_users (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    username   TEXT NOT NULL UNIQUE,
    home       TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
