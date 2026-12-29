# SeatRelay

[Open the live demo](https://fuarthur.github.io/seatrelay/)

SeatRelay gives the next available office hours seat to the first person waiting. Each reservation has a receipt. If the reply gets lost, the same request can retrieve its receipt without issuing another ticket.

## Try a lost reply

1. Open the [browser demo](https://fuarthur.github.io/seatrelay/) and select **Simulate a lost reply**. The desk saves a request for Clover, then discards the response.
2. Open **Inspect request**. Check the request ID and Clover’s ticket in the roster.
3. Select **Retry the same request**. Two attempts produce one ticket. The request ID stays the same.
4. Release Finch’s seat and confirm with **Cancel ticket**. Indigo moves up. Select **Replay receipt** to compare Clover’s original decision with the current waitlist position.

The demo runs [SQLite in WebAssembly](https://github.com/sql-js/sql.js) in this tab. It sends no queue data to a server. Each tab has its own in-memory database. Reload or select **Reset demo** to start over. Use fictional aliases.

The browser demonstration simulates the missing response. The [Go service](queue.go) handles concurrent HTTP clients and keeps the board on disk. Both implementations use [the same SQL](sql/).

<details>
<summary>See the sample queue</summary>

![The graph clinic has three seats filled. Indigo is next, with Reed waiting behind.](docs/preview.png)

</details>

## Run the Go server

Install Go 1.25 or newer and a C compiler for the SQLite driver. On macOS, the Xcode Command Line Tools supply the compiler. The Go binary includes the browser interface.

```sh
go run . -demo
```

1. Open [the local desk](http://127.0.0.1:8047). The sample clinic has three occupied seats. Indigo and Reed are waiting.
2. Select **Release seat** beside Finch. Confirm with **Cancel ticket**. Indigo takes the seat and Reed moves to the front.
3. Join as Clover. Try the same alias in another tab. The desk keeps one active ticket for Clover.
4. Stop the server and run the same command again. The updated roster survives the restart.

The demo populates an empty database once. Use `go run . -db practice.db` for a separate board without sample tickets. If the default port is busy, pass `-port 0` and open the address the server prints.

Use fictional aliases. This prototype listens on IPv4 loopback. Anyone with local access can manage all tickets. The app has no sign-in, identity checks or automatic data expiry. The default file, `seatrelay.db`, contains the roster and request history, including cancelled aliases.

## Check the queue rules

```sh
go mod verify
go vet ./...
go test -race -count=1 ./...
go test -race -v -run '^TestConcurrentLastSeat$' -count=5 .
```

The last test starts two HTTP servers with separate connections to one database. It sends 32 concurrent joins for one seat. It checks the full order of the other 31 tickets, then sends 32 cancellation requests for the same ticket. Only one cancellation can promote a waiter. The counts describe a local correctness test.

Other tests cover duplicate aliases, a locked writer, lost receipts, overlapping starts, and retries across restarts. One test forces SQLite to reject a receipt and checks that the roster stays unchanged.

## Build and test the browser demo

Use Node.js 22 or newer. Build from the repository root.

```sh
npm --prefix checks ci --ignore-scripts
npm --prefix checks run build
python3 -m http.server 8000 --bind 127.0.0.1 --directory dist
```

Open [the browser demo on this machine](http://127.0.0.1:8000/). The static build includes the [sql.js license](site/sql.js-LICENSE.txt), loader, and WebAssembly binary. Serve the files over HTTP or HTTPS. The [build script](checks/build.cjs) selects the [browser database](site/database.mjs) in place of the [HTTP client](web/transport.js) and bundles the SQL statements.

The full test suite requires Chromium, Go, and the native SQLite build tools. Run these checks after building.

```sh
cd checks
npx playwright install chromium
npm test
```

- [Server UI](checks/desk.test.cjs) runs two Go processes against one database. It drops an HTTP response after the booking commits and verifies that the retry creates no extra ticket.
- [Parity](checks/parity.test.cjs) sends the same 23 requests to both implementations and checks the status, decision, replay flag, and entire roster after each. It also forces a WebAssembly receipt write to fail and checks that the roster rolls back.
- [Static site](checks/site.test.cjs) serves the build under `/seatrelay/` and exercises it in two tabs with the network disconnected after loading. It checks handoffs, replay after rejoining, session switching, reset, and recovery from a failed WebAssembly download. The browser tests also check for overflow and run selected axe accessibility rules.

## How the queue works

SQLite assigns increasing ticket IDs. The first `capacity` active tickets in each session own seats. The rest wait in ticket order. Simultaneous arrivals take their order from the database transaction, so wall-clock timestamps cannot tie. IDs can have gaps. Rejoining creates a new ticket at the back.

[The Go service](queue.go) starts an immediate transaction before reading the roster or checking a request key. On cancellation it identifies the first waiter and removes the old ticket. It stores the decision in the same transaction. A single query returns the current board. The server never stores a second count of available seats.

SQLite serializes writers across the database. Reads return the full board, and visible tabs check for updates every five seconds. This design fits small local sessions. A large shared deployment would need access control, a retention policy, and a different plan for serving many readers.

## HTTP API

Use `GET /api/sessions` to read the current roster. Each session has `id`, `title`, `capacity`, `seated`, and `waiting`. Each ticket has `id` and `alias`. The server lists newer sessions first.

For each action, send `Content-Type: application/json` and one `Idempotency-Key`. Use a fresh key for each new intent. The request body must be one UTF-8 JSON object of at most 4 KiB.

| POST path | Example body | Successful outcome |
| --- | --- | --- |
| `/api/sessions` | `{"title":"Graphs","capacity":2}` | 201 `created` with a session ID |
| `/api/sessions/1/tickets` | `{"alias":"Clover"}` | 201 `seated` or `waitlisted` with a ticket |
| `/api/sessions/1/tickets/2/cancel` | `{}` | 200 `cancelled` with the withdrawn ticket and any promoted ticket |

The numbers in these paths are examples. Use the IDs the server returns. Titles take 1 to 80 characters. Capacity is an integer between 1 and 100. An alias starts with an English letter and accepts up to 24 letters, digits, underscores or hyphens. Alias uniqueness ignores case within a session.

### Retry a request

Run this twice on the sample board to read the same receipt. The second response includes `Idempotency-Replayed: true`.

```sh
curl -i http://127.0.0.1:8047/api/sessions/1/tickets \
  -H 'Content-Type: application/json' \
  -H 'Idempotency-Key: join-lark-01' \
  -d '{"alias":"Lark"}'
```

Keys apply to the whole database and match `[A-Za-z0-9._:-]{1,96}`. The server compares the action, IDs and parsed values after trimming the title or alias. A repeated request returns its original decision, even after a promotion. Read the board for current status. The browser retains a pending key until it receives a decision or you reload the page.

| Response | What to do |
| --- | --- |
| 400, 413 or 415 | Correct the input. Validation failures leave the key available. |
| 404 `session_not_found` or `ticket_not_found` | Read the current board. A new intent needs a new key. |
| 409 `already_joined` | Look up the existing alias. A new intent needs a new key. |
| 409 `key_conflict` | This key belongs to another request. The original receipt stays intact. |
| 503 `busy` | Wait for the indicated retry delay and send the same request and key. |
| Lost response or 500 | Check the local service, then retry with the same key. |

## Publish the demo

Run the **Publish SeatRelay demo** workflow on a tested `main` commit. The build publishes only the static files in `dist/` and the link preview image. A push runs the checks without replacing the live site.
