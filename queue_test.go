package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const createPath = "/api/sessions"
const joinPath = createPath + "/1/tickets"

func cancelPath(id int64) string { return joinPath + "/" + strconv.FormatInt(id, 10) + "/cancel" }

func startServer(t *testing.T, path string, demo bool) (string, func()) {
	t.Helper()
	db, err := openDB(path, demo)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler(db))
	stop := sync.OnceFunc(func() {
		server.Close()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return server.URL, stop
}

type response struct {
	code     int
	replayed string
	body     []byte
	err      error
}

var client = &http.Client{Timeout: 15 * time.Second}

func post(base, path, key, body string) response {
	req, err := http.NewRequest("POST", base+path, strings.NewReader(body))
	if err != nil {
		return response{err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	res, err := client.Do(req)
	if err != nil {
		return response{err: err}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	return response{res.StatusCode, res.Header.Get("Idempotency-Replayed"), data, err}
}

func (r response) check(t *testing.T, code int, outcome string) decision {
	t.Helper()
	var d decision
	if r.err != nil || r.code != code || json.Unmarshal(r.body, &d) != nil || string(d.Outcome) != outcome {
		t.Fatalf("want %d %s, got %d %s (%v)", code, outcome, r.code, r.body, r.err)
	}
	return d
}

func board(t *testing.T, base string) []session {
	t.Helper()
	res, err := client.Get(base + createPath)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var sessions []session
	if err := json.NewDecoder(res.Body).Decode(&sessions); err != nil || res.StatusCode != 200 || sessions == nil {
		t.Fatalf("GET %s returned %d, sessions=%v, err=%v", base, res.StatusCode, sessions, err)
	}
	return sessions
}

func create(t *testing.T, base string, capacity int) {
	t.Helper()
	body := fmt.Sprintf(`{"title":"Recursion workshop","capacity":%d}`, capacity)
	d := post(base, createPath, "create", body).check(t, 201, "created")
	if d.SessionID != 1 {
		t.Fatalf("session ID = %d", d.SessionID)
	}
}

func join(base, key, alias string) response {
	return post(base, joinPath, key, fmt.Sprintf(`{"alias":%q}`, alias))
}

func TestPromotionAndDurableReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue + 2?#.db")
	base, stop := startServer(t, path, false)
	create(t, base, 2)
	join(base, "first", "Finch").check(t, 201, "seated")
	join(base, "second", "Fern").check(t, 201, "seated")
	queued := join(base, "third", "River")
	queued.check(t, 201, "waitlisted")
	join(base, "fourth", "Hazel").check(t, 201, "waitlisted")
	join(base, "fifth", "Lynx").check(t, 201, "waitlisted")
	skipped := post(base, cancelPath(4), "skip", `{}`).check(t, 200, "cancelled")
	if skipped.Promoted != nil {
		t.Fatal("cancelling a waiter promoted someone")
	}
	cancel := post(base, cancelPath(2), "release", `{}`)
	d := cancel.check(t, 200, "cancelled")
	if d.Promoted == nil || d.Ticket == nil || *d.Promoted != (ticket{3, "River"}) || *d.Ticket != (ticket{2, "Fern"}) {
		t.Fatalf("wrong cancellation: %s", cancel.body)
	}
	stop()
	base, _ = startServer(t, path, false)
	for _, pair := range [][2]response{
		{queued, join(base, "third", " River ")},
		{cancel, post(base, cancelPath(2), "release", `{}`)},
	} {
		a, b := pair[0], pair[1]
		if b.err != nil || b.code != a.code || b.replayed != "true" || !bytes.Equal(b.body, a.body) {
			t.Fatalf("receipt did not survive restart: %+v, %+v", a, b)
		}
	}
	post(base, cancelPath(2), "another-release", `{}`).check(t, 404, "ticket_not_found")
	s := board(t, base)[0]
	if !slices.Equal(s.Seated, []ticket{{1, "Finch"}, {3, "River"}}) || !slices.Equal(s.Waiting, []ticket{{5, "Lynx"}}) {
		t.Fatalf("unexpected roster: %+v", s)
	}
	join(base, "back", "Fern").check(t, 201, "waitlisted")
	s = board(t, base)[0]
	if !slices.Equal(s.Waiting, []ticket{{5, "Lynx"}, {6, "Fern"}}) {
		t.Fatalf("lost FIFO order: %+v", s)
	}
}

func TestKeyScopeAndSessionIsolation(t *testing.T) {
	base, _ := startServer(t, filepath.Join(t.TempDir(), "scope.db"), false)
	create(t, base, 1)
	post(base, createPath, "create", `{"capacity":1,"title":"Recursion workshop"}`).check(t, 201, "created")
	post(base, createPath, "create", `{"capacity":2,"title":"Recursion workshop"}`).check(t, 409, "key_conflict")
	post(base, createPath, "other", `{"title":"Graphs","capacity":2}`).check(t, 201, "created")
	join(base, "a", "Blue").check(t, 201, "seated")
	join(base, "a", "Orange").check(t, 409, "key_conflict")
	join(base, "duplicate", "bLUE").check(t, 409, "already_joined")
	post(base, cancelPath(1), "a", `{}`).check(t, 409, "key_conflict")
	second := createPath + "/2/tickets"
	post(base, second, "a", `{"alias":"Blue"}`).check(t, 409, "key_conflict")
	other := post(base, second, "b", `{"alias":"Blue"}`).check(t, 201, "seated")
	if other.Ticket == nil || other.Ticket.Alias != "Blue" || other.Ticket.ID <= 1 {
		t.Fatal("missing new ticket")
	}
	post(base, second+"/1/cancel", "wrong-place", `{}`).check(t, 404, "ticket_not_found")
	post(base, cancelPath(1), "leave", `{}`).check(t, 200, "cancelled")
	join(base, "duplicate", "bLUE").check(t, 409, "already_joined")
	if s := board(t, base); len(s) != 2 || len(s[1].Seated) != 0 || !slices.Equal(s[0].Seated, []ticket{*other.Ticket}) {
		t.Fatalf("unexpected board: %+v", s)
	}
}

func simultaneous(n int, request func(int) response) []response {
	ready := make(chan struct{})
	results := make([]response, n)
	var group, entered sync.WaitGroup
	entered.Add(n)
	for i := range n {
		group.Go(func() {
			entered.Done()
			<-ready
			results[i] = request(i)
		})
	}
	entered.Wait()
	close(ready)
	group.Wait()
	return results
}

func TestConcurrentLastSeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	a, _ := startServer(t, path, false)
	b, _ := startServer(t, path, false)
	create(t, a, 1)
	const n = 32
	results := simultaneous(n, func(i int) response {
		name := fmt.Sprintf("Guest-%02d", i)
		return join([]string{a, b}[i%2], name, name)
	})
	queue := make([]ticket, n)
	for i, r := range results {
		var d decision
		if err := json.Unmarshal(r.body, &d); err != nil || d.Ticket == nil || d.Ticket.ID < 1 || d.Ticket.ID > n {
			t.Fatalf("request %d failed: %d %s (%v)", i, r.code, r.body, r.err)
		}
		status := "waitlisted"
		if d.Ticket.ID == 1 {
			status = "seated"
		}
		r.check(t, 201, status)
		if d.Ticket.Alias != fmt.Sprintf("Guest-%02d", i) {
			t.Fatalf("wrong alias: %s", r.body)
		}
		queue[d.Ticket.ID-1] = *d.Ticket
	}
	s := board(t, b)[0]
	if !slices.Equal(s.Seated, queue[:1]) || !slices.Equal(s.Waiting, queue[1:]) {
		t.Fatalf("unexpected queue: %+v", s)
	}
	released := simultaneous(n, func(i int) response {
		return post([]string{a, b}[i%2], cancelPath(1), fmt.Sprintf("leave-%d", i), `{}`)
	})
	promotions := 0
	for _, r := range released {
		if r.code == 404 {
			r.check(t, 404, "ticket_not_found")
			continue
		}
		d := r.check(t, 200, "cancelled")
		if d.Promoted == nil || *d.Promoted != queue[1] {
			t.Fatalf("wrong promotion: %s", r.body)
		}
		promotions++
	}
	s = board(t, a)[0]
	if promotions != 1 || !slices.Equal(s.Seated, queue[1:2]) || !slices.Equal(s.Waiting, queue[2:]) {
		t.Fatalf("%d promotions, queue: %+v", promotions, s)
	}
	t.Logf("%d clients, two HTTP servers, one seat. Exactly one promotion after %d competing cancellations.", n, n)
}

func TestConcurrentRetriesAndDuplicateAliases(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.db")
	a, _ := startServer(t, path, false)
	b, _ := startServer(t, path, false)
	create(t, a, 2)
	const n = 16
	results := simultaneous(n, func(i int) response { return join([]string{a, b}[i%2], "retry", "Pine") })
	original := 0
	for _, r := range results {
		r.check(t, 201, "seated")
		if r.replayed == "false" {
			original++
		} else if r.replayed != "true" {
			t.Fatal("missing replay header")
		}
		if !bytes.Equal(r.body, results[0].body) {
			t.Fatalf("different receipts: %s, %s", r.body, results[0].body)
		}
	}
	if original != 1 {
		t.Fatalf("got %d first writes", original)
	}
	results = simultaneous(n, func(i int) response { return join([]string{a, b}[i%2], fmt.Sprintf("oak-%d", i), "Oak") })
	successes := 0
	for _, r := range results {
		if r.code == 409 {
			r.check(t, 409, "already_joined")
			continue
		}
		r.check(t, 201, "seated")
		successes++
	}
	s := board(t, b)[0]
	if successes != 1 || len(s.Waiting) != 0 || !slices.Equal(s.Seated, []ticket{{1, "Pine"}, {2, "Oak"}}) {
		t.Fatalf("unexpected aliases: %+v", s)
	}
}

func TestValidationDoesNotSpendKey(t *testing.T) {
	base, _ := startServer(t, filepath.Join(t.TempDir(), "invalid.db"), false)
	for _, body := range []string{
		`null`, `{}`, `{"title":"","capacity":1}`, `{"title":"    ","capacity":1}`, `{"title":"A","capacity":0}`,
		`{"title":"A","capacity":101}`, `{"title":"A","capacity":1.5}`, `{"title":"A","capacity":1,"extra":1}`,
		`{"title":"A","capacity":1}{}`, `{"title":"A\u0000","capacity":1}`,
		`{"title":"` + strings.Repeat("X", 81) + `","capacity":1}`,
	} {
		post(base, createPath, "create", body).check(t, 400, "invalid_request")
	}
	if len(board(t, base)) != 0 {
		t.Fatal("invalid input created a session")
	}
	create(t, base, 1)
	for _, alias := range []string{"", "-Bad", "First Last", strings.Repeat("x", 25)} {
		join(base, "valid", alias).check(t, 400, "invalid_request")
	}
	join(base, "", "Owl").check(t, 400, "invalid_request")
	join(base, "bad key", "Owl").check(t, 400, "invalid_request")
	post(base, createPath+"/2/tickets", "gone", `{"alias":"Owl"}`).check(t, 404, "session_not_found")
	post(base, createPath+"/0/tickets", "badid", `{"alias":"Owl"}`).check(t, 400, "invalid_request")
	join(base, "valid", "Owl").check(t, 201, "seated")
	post(base, cancelPath(1), "invalid", `{"alias":"Owl"}`).check(t, 400, "invalid_request")
	if s := board(t, base)[0]; len(s.Seated) != 1 {
		t.Fatal("bad cancellation removed a ticket")
	}
}

func TestAmbiguousBodyDoesNotReserveSeats(t *testing.T) {
	base, _ := startServer(t, filepath.Join(t.TempDir(), "ambiguous.db"), false)
	for _, body := range []string{
		`{"title":"Graphs","capacity":1,"capacity":25}`,
		`{"title":"Graphs","capacity":1,"CAPACITY":25}`,
		`{"title":"Graphs","capacity":1,"capacity":null}`,
		`{"title":"Graphs","capacity":1`,
	} {
		post(base, createPath, "create", body).check(t, 400, "invalid_request")
	}
	create(t, base, 1)
	post(base, joinPath, "join", `{"alias":"Ash","alias":"Elm"}`).check(t, 400, "invalid_request")
	join(base, "join", "Elm").check(t, 201, "seated")
}

func TestFailedReceiptPreservesTheOldQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "full.db")
	base, _ := startServer(t, path, true)
	db, err := openDB(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TRIGGER fail_receipt BEFORE INSERT ON receipts
        BEGIN SELECT RAISE(FAIL, 'simulated write failure'); END`); err != nil {
		t.Fatal(err)
	}
	post(base, cancelPath(1), "release", `{}`).check(t, 500, "internal_error")
	before := board(t, base)[0]
	if before.Seated[0].Alias != "Finch" || before.Waiting[0].Alias != "Indigo" {
		t.Fatal("a failed receipt moved a ticket")
	}
	if _, err := db.Exec("DROP TRIGGER fail_receipt"); err != nil {
		t.Fatal(err)
	}
	d := post(base, cancelPath(1), "release", `{}`).check(t, 200, "cancelled")
	if d.Promoted == nil || d.Promoted.Alias != "Indigo" {
		t.Fatalf("expected a promotion: %+v", d)
	}
	reopened, _ := startServer(t, path, true)
	after := board(t, reopened)
	if len(after) != 1 || len(after[0].Waiting) != 1 || after[0].Seated[2].Alias != "Indigo" {
		t.Fatalf("demo flag reset state: %+v", after)
	}
}

func TestStaleCancellationCannotTakeANewSeat(t *testing.T) {
	base, _ := startServer(t, filepath.Join(t.TempDir(), "stale.db"), false)
	create(t, base, 1)
	join(base, "first", "Oak").check(t, 201, "seated")
	post(base, cancelPath(1), "leave", `{}`).check(t, 200, "cancelled")
	next := join(base, "again", "Oak").check(t, 201, "seated")
	if next.Ticket == nil || next.Ticket.ID <= 1 {
		t.Fatal("ticket number was reused")
	}
	post(base, cancelPath(1), "stale", `{}`).check(t, 404, "ticket_not_found")
	if s := board(t, base)[0]; !slices.Equal(s.Seated, []ticket{*next.Ticket}) {
		t.Fatalf("lost new seat: %+v", s)
	}
}

func TestConcurrentFirstStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fresh.db")
	const writers = 8
	results := make(chan error, writers)
	var ready sync.WaitGroup
	ready.Add(writers)
	for range writers {
		go func() {
			ready.Done()
			ready.Wait()
			db, err := openDB(path, true)
			if err == nil {
				err = db.Close()
			}
			results <- err
		}()
	}
	for range writers {
		if err := <-results; err != nil {
			t.Errorf("cannot open shared desk: %s", err)
		}
	}
	base, _ := startServer(t, path, false)
	s := board(t, base)
	if len(s) != 1 || len(s[0].Seated) != 3 || len(s[0].Waiting) != 2 {
		t.Fatalf("expected a single complete demo: %+v", s)
	}
}
