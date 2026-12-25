-- S16: outgoing mail relay settings (Postfix send-only + smarthost).
CREATE TABLE IF NOT EXISTS mail_settings (
    id   INTEGER PRIMARY KEY CHECK (id = 1),
    data TEXT NOT NULL DEFAULT '{}'
);
