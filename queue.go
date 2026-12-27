package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
)

type ticket struct {
	ID    int64  `json:"id"`
	Alias string `json:"alias"`
}

type session struct {
	ID       int64    `json:"id"`
	Title    string   `json:"title"`
	Capacity int      `json:"capacity"`
	Seated   []ticket `json:"seated"`
	Waiting  []ticket `json:"waiting"`
}

type decision struct {
	Outcome   string  `json:"outcome"`
	SessionID int64   `json:"sessionId,omitempty"`
	Ticket    *ticket `json:"ticket,omitempty"`
	Promoted  *ticket `json:"promoted,omitempty"`
}

type action interface {
	apply(context.Context, *sql.Tx) (decision, error)
}

type createSession struct {
	Title    string `json:"title"`
	Capacity int    `json:"capacity"`
}

type reserve struct {
	SessionID int64  `json:"sessionId"`
	Alias     string `json:"alias"`
}

type cancel struct {
	SessionID int64 `json:"sessionId"`
	TicketID  int64 `json:"ticketId"`
}

const schema = `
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
) STRICT;`

func openDB(filename string, demo bool) (*sql.DB, error) {
	path, err := filepath.Abs(filename)
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: filepath.ToSlash(path),
		RawQuery: "_busy_timeout=5000&_foreign_keys=on&_synchronous=FULL&_txlock=immediate"}
	db, err := sql.Open("sqlite3", dsn.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if err := initialize(db, demo); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func initialize(db *sql.DB, demo bool) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	if demo {
		var empty bool
		if err := tx.QueryRow("SELECT NOT EXISTS (SELECT 1 FROM sessions)").Scan(&empty); err != nil {
			return err
		}
		if empty {
			if _, err := tx.Exec(`
                INSERT INTO sessions(id, title, capacity) VALUES (1, 'Graph traversal clinic', 3);
                INSERT INTO tickets(session_id, alias) VALUES
                    (1,'Finch'),(1,'Maple'),(1,'Rowan'),(1,'Indigo'),(1,'Reed');`); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func readBoard(ctx context.Context, db *sql.DB) ([]session, error) {
	rows, err := db.QueryContext(ctx, `
        SELECT s.id, s.title, s.capacity, coalesce(t.id,0), coalesce(t.alias,'')
        FROM sessions AS s LEFT JOIN tickets AS t ON t.session_id = s.id
        ORDER BY s.id DESC, t.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []session{}
	for rows.Next() {
		var s session
		var item ticket
		if err := rows.Scan(&s.ID, &s.Title, &s.Capacity, &item.ID, &item.Alias); err != nil {
			return nil, err
		}
		if len(result) == 0 || result[len(result)-1].ID != s.ID {
			s.Seated, s.Waiting = []ticket{}, []ticket{}
			result = append(result, s)
		}
		current := &result[len(result)-1]
		if item.ID == 0 {
			continue
		}
		if len(current.Seated) < current.Capacity {
			current.Seated = append(current.Seated, item)
		} else {
			current.Waiting = append(current.Waiting, item)
		}
	}
	return result, rows.Err()
}

func decide(ctx context.Context, db *sql.DB, key string, op action) (decision, bool, error) {
	payload, err := json.Marshal(op)
	if err != nil {
		return decision{}, false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return decision{}, false, err
	}
	defer tx.Rollback()

	var request, record []byte
	err = tx.QueryRowContext(ctx, "SELECT request, decision FROM receipts WHERE key = ?", key).Scan(&request, &record)
	if err == nil {
		if string(request) != string(payload) {
			return decision{Outcome: "key_conflict"}, false, nil
		}
		var prior decision
		err = json.Unmarshal(record, &prior)
		return prior, true, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return decision{}, false, err
	}
	d, err := op.apply(ctx, tx)
	if err != nil {
		return decision{}, false, err
	}
	record, err = json.Marshal(d)
	if err != nil {
		return decision{}, false, err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO receipts(key, request, decision) VALUES (?, ?, ?)", key, payload, record); err != nil {
		return decision{}, false, err
	}
	return d, false, tx.Commit()
}

func (c createSession) apply(ctx context.Context, tx *sql.Tx) (decision, error) {
	d := decision{Outcome: "created"}
	err := tx.QueryRowContext(ctx, "INSERT INTO sessions(title, capacity) VALUES (?, ?) RETURNING id", c.Title, c.Capacity).Scan(&d.SessionID)
	return d, err
}

func (r reserve) apply(ctx context.Context, tx *sql.Tx) (decision, error) {
	var available bool
	err := tx.QueryRowContext(ctx, `
        SELECT capacity > (SELECT count(*) FROM tickets WHERE session_id = sessions.id)
        FROM sessions WHERE id = ?`, r.SessionID).Scan(&available)
	if errors.Is(err, sql.ErrNoRows) {
		return decision{Outcome: "session_not_found"}, nil
	}
	if err != nil {
		return decision{}, err
	}
	item := ticket{Alias: r.Alias}
	err = tx.QueryRowContext(ctx, `
        INSERT INTO tickets(session_id, alias) VALUES (?, ?)
        ON CONFLICT(session_id, alias) DO NOTHING RETURNING id`, r.SessionID, r.Alias).Scan(&item.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return decision{Outcome: "already_joined"}, nil
	}
	if err != nil {
		return decision{}, err
	}
	status := "waitlisted"
	if available {
		status = "seated"
	}
	return decision{Outcome: status, SessionID: r.SessionID, Ticket: &item}, nil
}

func (c cancel) apply(ctx context.Context, tx *sql.Tx) (decision, error) {
	withdrawn := ticket{ID: c.TicketID}
	var capacity int
	err := tx.QueryRowContext(ctx, `
        SELECT t.alias, s.capacity FROM tickets t JOIN sessions s ON s.id=t.session_id
        WHERE t.session_id=? AND t.id=?`, c.SessionID, c.TicketID).Scan(&withdrawn.Alias, &capacity)
	if errors.Is(err, sql.ErrNoRows) {
		return decision{Outcome: "ticket_not_found"}, nil
	}
	if err != nil {
		return decision{}, err
	}

	d := decision{Outcome: "cancelled", SessionID: c.SessionID, Ticket: &withdrawn}
	var firstWaiting ticket
	err = tx.QueryRowContext(ctx, `
        SELECT id, alias FROM tickets WHERE session_id = ? ORDER BY id LIMIT 1 OFFSET ?`,
		c.SessionID, capacity).Scan(&firstWaiting.ID, &firstWaiting.Alias)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return decision{}, err
	}
	if firstWaiting.ID > withdrawn.ID {
		d.Promoted = &firstWaiting
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM tickets WHERE session_id = ? AND id = ?", c.SessionID, c.TicketID)
	return d, err
}
