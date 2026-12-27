package main

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-sqlite3"
)

//go:embed web
var assets embed.FS

var validKey = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,96}$`)
var validAlias = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,23}$`)

func handler(db *sql.DB) http.Handler {
	files, err := fs.Sub(assets, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /api/sessions", func(w http.ResponseWriter, r *http.Request) {
		sessions, err := readBoard(r.Context(), db)
		if err != nil {
			failure(w, err)
			return
		}
		writeJSON(w, 200, sessions)
	})
	mutate := func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if len(r.Header.Values("Idempotency-Key")) != 1 || !validKey.MatchString(key) {
			reject(w, 400, "Use one Idempotency-Key with 1 to 96 letters, digits or . _ : -")
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
			reject(w, 415, "Use application/json.")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			reject(w, 413, "Send a JSON object of at most 4 KiB.")
			return
		}
		op, problem := parseAction(r, body)
		if problem != "" {
			reject(w, 400, problem)
			return
		}
		d, replayed, err := decide(r.Context(), db, key, op)
		if err != nil {
			failure(w, err)
			return
		}
		w.Header().Set("Idempotency-Replayed", strconv.FormatBool(replayed))
		switch d.Outcome {
		case "created", "seated", "waitlisted":
			writeJSON(w, 201, d)
		case "cancelled":
			writeJSON(w, 200, d)
		case "ticket_not_found", "session_not_found":
			writeJSON(w, 404, d)
		case "key_conflict", "already_joined":
			writeJSON(w, 409, d)
		default:
			failure(w, errors.New("unknown decision"))
		}
	}
	mux.HandleFunc("POST /api/sessions", mutate)
	mux.HandleFunc("POST /api/sessions/{session}/tickets", mutate)
	mux.HandleFunc("POST /api/sessions/{session}/tickets/{ticket}/cancel", mutate)
	protect := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "Use the loopback address.", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		protect.ServeHTTP(w, r)
	})
}

func readFields(body []byte, fields map[string]any) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') || !utf8.Valid(body) {
		return false
	}
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || fields[name] == nil || decoder.Decode(fields[name]) != nil {
			return false
		}
		delete(fields, name)
	}
	end, err := decoder.Token()
	return err == nil && end == json.Delim('}') && len(fields) == 0 && decoder.Decode(new(any)) == io.EOF
}

func parseAction(r *http.Request, body []byte) (action, string) {
	if r.PathValue("session") == "" {
		var create createSession
		if !readFields(body, map[string]any{"title": &create.Title, "capacity": &create.Capacity}) {
			return nil, "Include only title and capacity."
		}
		create.Title = strings.TrimSpace(create.Title)
		if create.Title == "" || utf8.RuneCountInString(create.Title) > 80 || strings.IndexFunc(create.Title, unicode.IsControl) >= 0 {
			return nil, "Use a title with 1 to 80 printable characters."
		}
		if create.Capacity < 1 || create.Capacity > 100 {
			return nil, "Choose 1 to 100 seats."
		}
		return create, ""
	}
	id, err := strconv.ParseInt(r.PathValue("session"), 10, 64)
	if err != nil || id < 1 {
		return nil, "Use a positive session ID."
	}
	if r.PathValue("ticket") == "" {
		var input string
		if !readFields(body, map[string]any{"alias": &input}) {
			return nil, "Include only alias."
		}
		alias := strings.TrimSpace(input)
		if !validAlias.MatchString(alias) {
			return nil, "Start with a letter. Use up to 24 English letters, numbers, hyphens or underscores."
		}
		return reserve{SessionID: id, Alias: alias}, ""
	}
	item, err := strconv.ParseInt(r.PathValue("ticket"), 10, 64)
	if err != nil || item < 1 || !readFields(body, nil) {
		return nil, "Use a positive ticket ID and an empty JSON object."
	}
	return cancel{SessionID: id, TicketID: item}, ""
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(body)
}

func reject(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"outcome": "invalid_request", "message": message})
}

func failure(w http.ResponseWriter, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) && (sqliteErr.Code == sqlite3.ErrBusy || sqliteErr.Code == sqlite3.ErrLocked) {
		w.Header().Set("Retry-After", "1")
		writeJSON(w, 503, decision{Outcome: "busy"})
		return
	}
	log.Print(err)
	writeJSON(w, 500, decision{Outcome: "internal_error"})
}
