-- S26: persisted critical system events (OOM, kernel faults, threshold alerts)
-- with typed JSON details, so diagnostics survive daemon restarts.
CREATE TABLE system_events (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    time_ns INTEGER NOT NULL, -- unix nanoseconds, UTC
    level   TEXT    NOT NULL,
    type    TEXT    NOT NULL,
    source  TEXT    NOT NULL,
    message TEXT    NOT NULL,
    details TEXT              -- JSON EventDetails, NULL when absent
);

CREATE INDEX idx_system_events_time ON system_events(time_ns);
