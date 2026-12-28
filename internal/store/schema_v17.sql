-- S15: optional SSH shell access for a panel account's UNIX user.
-- ssh_access = 1 means the b2u-* account gets a real shell and no SFTP-only
-- Match block; authorized_keys lives in the user's home.
ALTER TABLE system_users ADD COLUMN ssh_access INTEGER NOT NULL DEFAULT 0;
ALTER TABLE system_users ADD COLUMN public_key TEXT NOT NULL DEFAULT '';
