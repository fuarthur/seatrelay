SELECT capacity > (SELECT count(*) FROM tickets WHERE session_id = sessions.id)
FROM sessions WHERE id = ?;
