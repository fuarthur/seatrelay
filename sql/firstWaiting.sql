SELECT id, alias FROM tickets WHERE session_id = ? ORDER BY id LIMIT 1 OFFSET ?;
