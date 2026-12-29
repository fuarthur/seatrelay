CREATE TABLE IF NOT EXISTS sessions (
    id INTEGER PRIMARY KEY,
    title TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 80),
    capacity INTEGER NOT NULL CHECK (capacity BETWEEN 1 AND 100)
) STRICT;

CREATE TABLE IF NOT EXISTS tickets (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_id INTEGER NOT NULL REFERENCES sessions(id),
    alias TEXT NOT NULL COLLATE NOCASE,
    UNIQUE (session_id, alias)
) STRICT;
CREATE INDEX IF NOT EXISTS queue_order ON tickets(session_id, id);

CREATE TABLE IF NOT EXISTS receipts (
    key TEXT PRIMARY KEY,
    request BLOB NOT NULL,
    decision BLOB NOT NULL
) STRICT;
