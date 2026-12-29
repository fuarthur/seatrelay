SELECT t.alias, s.capacity FROM tickets t JOIN sessions s ON s.id=t.session_id
WHERE t.session_id=? AND t.id=?;
