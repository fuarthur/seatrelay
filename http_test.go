package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRequestsRejectedBeforeProcessing(t *testing.T) {
	base, _ := startServer(t, filepath.Join(t.TempDir(), "envelope.db"), false)
	const body = `{"title":"Graphs","capacity":1}`
	tests := []struct {
		name   string
		alter  func(*http.Request)
		status int
	}{
		{"duplicate key header", func(r *http.Request) { r.Header.Add("Idempotency-Key", "second") }, 400},
		{"missing media type", func(r *http.Request) { r.Header.Del("Content-Type") }, 415},
		{"duplicate media type", func(r *http.Request) { r.Header.Add("Content-Type", "text/plain") }, 415},
		{"different host", func(r *http.Request) { r.Host = "elsewhere.example" }, 403},
		{"cross-site post", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, 403},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest("POST", base+createPath, strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Idempotency-Key", "create")
			req.Header.Set("Content-Type", "application/json")
			tc.alter(req)
			r, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Body.Close()
			if r.StatusCode != tc.status {
				t.Fatalf("want %d, got %d", tc.status, r.StatusCode)
			}
		})
	}
	post(base, createPath, "create", body+strings.Repeat(" ", 4096)).check(t, 413, "invalid_request")
	if len(board(t, base)) != 0 {
		t.Fatal("invalid requests spent the key or created a session")
	}
	create(t, base, 1)
}

func TestRetryAfterBusyWriter(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy.db")
	db, err := openDB(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout=5"); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler(db))
	defer server.Close()
	create(t, server.URL, 1)
	other, err := openDB(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	lock, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	join(server.URL, "pending", "Pine").check(t, 503, "busy")
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	receipt := join(server.URL, "pending", "Pine")
	receipt.check(t, 201, "seated")
	if receipt.replayed != "false" {
		t.Fatal("a busy response consumed a request key")
	}
}
