-- S22: Basic Auth credentials belong to basic_auth_users (hashed). Remove the
-- legacy plaintext user/password that older versions stored in site_features.
UPDATE site_features
SET settings = json_remove(settings, '$.user', '$.password')
WHERE feature = 'basic_auth' AND json_valid(settings);
