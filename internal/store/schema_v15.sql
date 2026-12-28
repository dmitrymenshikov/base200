-- S14: per-user hosting permissions and quotas.
-- A quota of -1 means "no limit"; 0 means the client may not create that
-- object at all, so an unset column can never silently cap an existing user.
ALTER TABLE users ADD COLUMN can_create_sites INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN limit_sites INTEGER NOT NULL DEFAULT -1;
ALTER TABLE users ADD COLUMN limit_databases INTEGER NOT NULL DEFAULT -1;
ALTER TABLE users ADD COLUMN limit_sftp INTEGER NOT NULL DEFAULT -1;
