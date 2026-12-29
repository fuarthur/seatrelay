package main

import (
	"context"
	"database/sql"
	_ "embed"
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

var (
	//go:embed sql/board.sql
	boardSQL string
	//go:embed sql/currentTicket.sql
	currentTicketSQL string
	//go:embed sql/firstWaiting.sql
	firstWaitingSQL string
	//go:embed sql/hasRoom.sql
	hasRoomSQL string
	//go:embed sql/joinLine.sql
	joinLineSQL string
	//go:embed sql/newSession.sql
	newSessionSQL string
	//go:embed sql/readReceipt.sql
	readReceiptSQL string
	//go:embed sql/removeTicket.sql
	removeTicketSQL string
	//go:embed sql/saveReceipt.sql
	saveReceiptSQL string
	//go:embed sql/schema.sql
	schemaSQL string
	//go:embed sql/seed.sql
	seedSQL string
)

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
	if _, err := tx.Exec(schemaSQL); err != nil {
		return err
	}
	if demo {
		var empty bool
		if err := tx.QueryRow("SELECT NOT EXISTS (SELECT 1 FROM sessions)").Scan(&empty); err != nil {
			return err
		}
		if empty {
			if _, err := tx.Exec(seedSQL); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func readBoard(ctx context.Context, db *sql.DB) ([]session, error) {
	rows, err := db.QueryContext(ctx, boardSQL)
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
	err = tx.QueryRowContext(ctx, readReceiptSQL, key).Scan(&request, &record)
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
	if _, err := tx.ExecContext(ctx, saveReceiptSQL, key, payload, record); err != nil {
		return decision{}, false, err
	}
	return d, false, tx.Commit()
}

func (c createSession) apply(ctx context.Context, tx *sql.Tx) (decision, error) {
	d := decision{Outcome: "created"}
	err := tx.QueryRowContext(ctx, newSessionSQL, c.Title, c.Capacity).Scan(&d.SessionID)
	return d, err
}

func (r reserve) apply(ctx context.Context, tx *sql.Tx) (decision, error) {
	var available bool
	err := tx.QueryRowContext(ctx, hasRoomSQL, r.SessionID).Scan(&available)
	if errors.Is(err, sql.ErrNoRows) {
		return decision{Outcome: "session_not_found"}, nil
	}
	if err != nil {
		return decision{}, err
	}
	item := ticket{Alias: r.Alias}
	err = tx.QueryRowContext(ctx, joinLineSQL, r.SessionID, r.Alias).Scan(&item.ID)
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
	err := tx.QueryRowContext(ctx, currentTicketSQL, c.SessionID, c.TicketID).Scan(&withdrawn.Alias, &capacity)
	if errors.Is(err, sql.ErrNoRows) {
		return decision{Outcome: "ticket_not_found"}, nil
	}
	if err != nil {
		return decision{}, err
	}

	d := decision{Outcome: "cancelled", SessionID: c.SessionID, Ticket: &withdrawn}
	var firstWaiting ticket
	err = tx.QueryRowContext(ctx, firstWaitingSQL,
		c.SessionID, capacity).Scan(&firstWaiting.ID, &firstWaiting.Alias)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return decision{}, err
	}
	if firstWaiting.ID > withdrawn.ID {
		d.Promoted = &firstWaiting
	}
	_, err = tx.ExecContext(ctx, removeTicketSQL, c.SessionID, c.TicketID)
	return d, err
}
