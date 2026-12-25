-- S14: extra SFTP accounts are optional and no longer bound to exactly one
-- site. The account is chrooted into the owner's home and sees all of that
-- user's sites; site_id is only an optional label for the operator.
-- SQLite cannot drop NOT NULL in place, so the table is recreated.
CREATE TABLE sftp_accounts_v18 (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    site_id    INTEGER REFERENCES sites(id) ON DELETE SET NULL,
    username   TEXT NOT NULL UNIQUE,
    public_key TEXT NOT NULL DEFAULT '',
    is_active  INTEGER NOT NULL DEFAULT 1,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
INSERT INTO sftp_accounts_v18 (id, user_id, site_id, username, public_key, is_active, created_at)
SELECT id, user_id, site_id, username, public_key, is_active, created_at FROM sftp_accounts;
DROP TABLE sftp_accounts;
ALTER TABLE sftp_accounts_v18 RENAME TO sftp_accounts;
CREATE INDEX IF NOT EXISTS idx_sftp_site ON sftp_accounts(site_id);
