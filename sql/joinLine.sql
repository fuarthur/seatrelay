INSERT INTO tickets(session_id, alias) VALUES (?, ?)
ON CONFLICT(session_id, alias) DO NOTHING RETURNING id;
