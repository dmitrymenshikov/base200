-- S24: persisted per-site usage (requests, errors, latency histogram) with a
-- 30-day horizon. The collector keeps recent buckets in memory and flushes
-- them here so charts and slow-page tables survive restarts and reboots.
CREATE TABLE site_usage_buckets (
    site_id      INTEGER NOT NULL,
    resolution   TEXT    NOT NULL, -- 'minute' | 'hour'
    bucket_start INTEGER NOT NULL, -- unix seconds, UTC-aligned
    requests     INTEGER NOT NULL,
    errors_4xx   INTEGER NOT NULL,
    errors_5xx   INTEGER NOT NULL,
    bytes        INTEGER NOT NULL,
    duration_us  INTEGER NOT NULL,
    max_us       INTEGER NOT NULL,
    upstream_us  INTEGER NOT NULL,
    hits         TEXT    NOT NULL, -- 8 comma-separated histogram counts
    PRIMARY KEY (site_id, resolution, bucket_start)
);

CREATE TABLE site_path_usage (
    site_id      INTEGER NOT NULL,
    bucket_start INTEGER NOT NULL, -- unix hour, unix seconds
    path         TEXT    NOT NULL,
    requests     INTEGER NOT NULL,
    errors_4xx   INTEGER NOT NULL,
    errors_5xx   INTEGER NOT NULL,
    bytes        INTEGER NOT NULL,
    duration_us  INTEGER NOT NULL,
    max_us       INTEGER NOT NULL,
    upstream_us  INTEGER NOT NULL,
    hits         TEXT    NOT NULL,
    PRIMARY KEY (site_id, bucket_start, path)
);

CREATE INDEX idx_site_usage_buckets_start ON site_usage_buckets(bucket_start);
CREATE INDEX idx_site_path_usage_start ON site_path_usage(site_id, bucket_start);
