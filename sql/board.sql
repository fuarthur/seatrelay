SELECT s.id, s.title, s.capacity, coalesce(t.id,0), coalesce(t.alias,'')
FROM sessions AS s LEFT JOIN tickets AS t ON t.session_id = s.id
ORDER BY s.id DESC, t.id;
