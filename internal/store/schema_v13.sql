-- Base200 schema v13: per-site HTTPS and canonical host settings.

ALTER TABLE sites ADD COLUMN canonical_host TEXT NOT NULL DEFAULT '';
ALTER TABLE sites ADD COLUMN https_enabled INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sites ADD COLUMN https_redirect INTEGER NOT NULL DEFAULT 1;
ALTER TABLE sites ADD COLUMN http2 INTEGER NOT NULL DEFAULT 1;

-- Sites that already have a certificate keep working over HTTPS.
UPDATE sites SET https_enabled = 1
 WHERE id IN (SELECT site_id FROM certificates WHERE status = 'active' AND cert_path <> '');
