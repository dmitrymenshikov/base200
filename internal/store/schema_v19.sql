-- S15: per-site nginx log policy. Journal files move to
-- /var/log/base200/sites/<site> so the panel can rotate them with per-site
-- retention and size caps instead of relying on the distro-wide stanza for
-- /var/log/nginx.
ALTER TABLE sites ADD COLUMN log_rotate TEXT NOT NULL DEFAULT 'daily';
ALTER TABLE sites ADD COLUMN log_keep INTEGER NOT NULL DEFAULT 5;
ALTER TABLE sites ADD COLUMN log_max_mb INTEGER NOT NULL DEFAULT 100;
