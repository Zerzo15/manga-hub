# Dev 2 — 10-Day Work Plan (Nguyên)

Lane: catalog database, gRPC Catalog Service, UDP notification network side, WebSocket discussion.
Lane owner for backend REST, JWT, library, TCP sync, TUI navigation: Quang.

Status: Day 1, Day 2 and Day 3 are done. See section 8 for what each day produced.

Rule for all 10 days: do not edit Quang's files. When a feature needs his file, write a small function
he can call, or send him a patch. List it under "Handoff".

---

## 1. What is already done (checked in the repo)

Your branch: `feat/udp-notify`. Build passes. `go test ./...` passes.

| Item | State | Where |
| --- | --- | --- |
| `catalog.proto` and generated stubs | Done | `proto/catalog.proto`, `catalog.pb.go`, `catalog_grpc.pb.go` |
| Catalog schema, legacy column migration | Done | `internal/repo/catalog_repo.go` |
| Seed data, 30 manga, 10+ genres, seed only when empty | Done | `internal/repo/catalog_repo.go` |
| Separate catalog process on port 9092, graceful stop | Done | `cmd/catalog/main.go` |
| gRPC errors: InvalidArgument, NotFound, Internal | Done | `internal/catalog/catalog_server.go` |
| gRPC tests (seed count, isolation of errors, update) | Done | `internal/catalog/server_test.go` |
| UDP subscribe / unsubscribe registry | Done | `internal/udp/server.go` |
| UDP broadcast `new_chapter`, prune bad receiver | Done | `internal/udp/server.go` |

## 2. What is not done

1. **WebSocket has no code.** No `/ws` route, no Hub. The TUI chat page is a placeholder.
   `grep` finds only the placeholder text in `cmd/tui/ui.go:120`.
2. **UDP server is never started.** `cmd/backend/main.go` does not call `udp.NewServer`.
   It also has no release route. That route is Quang's job, but your server must be running.
3. **No UDP test file.** Your commit message says "and tests", but `internal/udp` has only `server.go`.
4. **No TUI UDP listener.** The notifications page is a placeholder.
5. **No WebSocket contract agreed** with Quang. The team plan makes this a hard rule before coding.
6. **No `.env.example`.** Ports and paths are hardcoded. This is shared work, not only yours.
7. **Working tree is dirty.** `internal/models/user.go` and `internal/udp/server.go` have changes
   that are not committed. Check them before you start Day 1. Do not mix them into a feature commit.

## 3. Critical path

WebSocket is the longest open item and it is fully in your lane. Start it on Day 2 and protect that
time. UDP needs only wiring and tests. If a day runs late, cut Day 8 or Day 9 detail, not Day 2–5.

---

## 4. The 10 days

### Day 1 — Agree the contracts (half day) and clean the branch (half day)

Task: write one short contract page and get Quang's OK on it before any WebSocket code.

Include:
- WebSocket: path `/ws`, token sent as `?token=<jwt>` (browser and TUI cannot set a header on upgrade),
  query `room`, server rejects missing or invalid token with HTTP 401 before upgrade,
  message format `{"type":"chat","room":"general","text":"..."}`,
  server event format `{"type":"chat","room":"general","user":"alice","text":"...","ts":"..."}`,
  errors `{"type":"error","message":"..."}`, room names limited to `general`, `releases`, `offtopic`.
- UDP: listen port 9091, subscribe message `{"type":"subscribe"}`, unsubscribe `{"type":"unsubscribe"}`,
  notification `{"type":"new_chapter","manga_id":"12","chapter":26}`. Confirm the field types.
- Release route owner: Quang writes `POST /api/admin/manga/:id/release`. You write the UDP call he uses.

Output: `docs/contracts-ws-udp.md`, approved by Quang in chat or PR comment.

Done check: Quang replies "agreed" on the room list, the message JSON, and the token method.

Also: commit or stash your open changes. Remove `.DS_Store` files from the tree.

Handoff: ask Quang for one line in `cmd/backend/main.go`:
`ws.RegisterRoutes(r, jwtService)` and `udpServer.Start()`. Agree the exact names now.

### Day 2 — WebSocket Hub core (no HTTP yet)

Task: build the room Hub as a pure Go package with tests. No network, no Gin.

Files: new `internal/ws/hub.go`, new `internal/ws/hub_test.go`.
- `Hub` with `mu`, `rooms map[string]map[*Client]bool`, `register chan *Client`,
  `unregister chan *Client`, `broadcast chan roomMessage`.
- One `run()` goroutine owns all maps. No other goroutine touches them. This is the safe design
  the plan asks for.
- `Join(room)`, `Leave(room)`, `Broadcast(room, payload)` send to the channels only.
- A client can be in one room at a time. A message for room A must never reach room B.

Done check: `go test ./internal/ws -run Hub -race` passes, with a test that joins A, B and C in two
rooms and shows the third client gets nothing.

Decision to make on Day 2: use `github.com/gorilla/websocket` or write the handshake by hand.
Gorilla is safer and faster. It edits `go.mod`, which is a shared file, so add it in its own small
commit and tell Quang before you push. Do not write frames by hand unless your lecturer requires it.

### Day 3 — Authenticated upgrade at `/ws`

Task: connect HTTP to the Hub with JWT check.

Files: new `internal/ws/handler.go`, `internal/ws/client.go`, `internal/ws/handler_test.go`.
- `RegisterRoutes(r *gin.Engine, jwtService *auth.JWTService)` adds `GET /ws`. One function, so Quang
  adds one line and never edits your code.
- Read `token` from the query. Validate with `jwtService.ValidateToken`. On failure: 401, no upgrade.
- Check the room name against the allowed list. On bad room: 400.
- After upgrade: one read pump, one write pump per client. Write pump is the only writer to the socket.
- Read pump: unregister the client in `defer`. One panic in a client must not stop the server
  (recover in the pump, log it).

Done check: `wscat` or a Go test connects with a real token and gets `{"type":"welcome",...}`.
A request with no token gets 401. A request with a bad room gets 400.

Handoff: send Quang the exact import and one-line call. He merges it into `cmd/backend/main.go`.

### Day 4 — Room isolation and membership enforcement

Task: prove isolation, and close the hole the plan warns about.

Files: `internal/ws/handler_test.go`, `internal/ws/hub_test.go`.
- Test with two real WebSocket clients in `general`: both get the message.
- Test with a third client in `releases`: it gets nothing.
- Test that a client in `general` cannot receive `releases` messages by sending `"room":"releases"`
  in its own JSON. The server must route by membership, not by the client's field.
- Test that a client cannot join two rooms at once, or that joining a new room leaves the old one.

Done check: `go test ./internal/ws -race` passes with all four cases. Save the test output for the report.

Handoff: none. This day only touches your package.

### Day 5 — Disconnect cleanup and failure isolation

Task: make sure a dead client never crashes or blocks the backend.

Files: `internal/ws/client.go`, `internal/ws/hub_test.go`, `internal/ws/handler_test.go`.
- Abrupt close (client drops the TCP connection): hub removes it, room count returns to 0,
  room map is deleted when empty.
- Slow client: give the send buffer a cap (for example 32 messages). When it is full, close that
  client and drop it. Never block `Broadcast`.
- Ping/pong with a read deadline so half-open connections are cleaned.
- Broadcast while one client is gone: the other clients still get the message, no panic.
- Write a log line on register, unregister, and drop, with the room name.

Done check: test that starts 3 clients, kills one mid-broadcast, and still delivers to the other two.
`go test ./internal/ws -race` passes. Then start `cmd/backend` and kill a `wscat` session:
the backend log shows the cleanup and the process stays up.

Handoff: report the observed counts to Quang for his end-to-end test list.

### Day 6 — UDP tests that do not exist yet

Task: write the missing test file for the UDP server.

Files: new `internal/udp/server_test.go`.
- Subscribe one socket on `127.0.0.1:0`, send `BroadcastNewChapter("12", 26)`, read the datagram,
  decode it, assert `type`, `manga_id`, `chapter`.
- A second, unsubscribed socket gets nothing.
- Unsubscribe stops delivery.
- A receiver that closed its socket does not crash the server, and the subscriber is pruned
  (`SubscriberCount()` drops).
- A bad JSON datagram is ignored; the loop stays alive.
- `Stop()` returns and the read loop ends.

Done check: `go test ./internal/udp -race -v` passes. This closes item 3 of section 2.

Handoff: give Quang the command so he can add it to the report test table.

### Day 7 — Wire UDP into the backend and support the release route

Task: get your UDP server running inside `cmd/backend` and ready for Quang's release route.

Files: your snippet goes to Quang; you do not edit `cmd/backend/main.go` yourself.
- Send Quang a short patch: create the server with `udp.NewServer(":9091")` (address from env
  `MANGAHUB_UDP_ADDR`), call `Start()`, and add `udpServer` to the handler that serves the release route.
- Write the handler body he needs as a small function in your package if he agrees, for example
  `udp.ReleaseNotifier` that calls gRPC `UpdateChapters`, then `BroadcastNewChapter` only when the
  update succeeded. Flow: gRPC first, UDP second, never the other way round.
- Review his PR: route must be admin-only or clearly marked demo-only, must return 404 when the manga
  is missing, and must not send a notification when gRPC fails.

Done check: with both programs up, `curl -X POST localhost:8080/api/admin/manga/12/release`
reaches a `nc -ul 9091` listener and prints the JSON. Record the exact output.

Handoff: Quang merges the patch. You do not resolve the merge in `cmd/backend/main.go`.

### Day 8 — UDP client for the TUI (network side only)

Task: build the listener the TUI will use, as your own package, no TUI edits.

Files: new `internal/udp/client.go`, new `internal/udp/client_test.go`.
- `Client` dials `MANGAHUB_UDP_ADDR`, sends `{"type":"subscribe"}`, re-sends subscribe every 30 seconds
  (UDP has no session), and unsubscribes on `Close()`.
- `Listen(onEvent func(ReleaseEvent))` reads datagrams on a goroutine and calls the callback.
  The callback must not touch tview. The TUI will wrap it in `app.QueueUpdateDraw`.
- Ignore malformed datagrams. Stop cleanly on `Close()`.

Done check: a test starts the server, starts the client, calls `BroadcastNewChapter`, and the callback
fires within one second. `go test ./internal/udp -race` passes.

Handoff: send Quang a 6-line example of how his notifications page calls `Client.Listen` and then
`QueueUpdateDraw` to show the popup. He owns the widget code.

### Day 9 — TUI discussion screen in your own new file

Task: add `cmd/tui/chat.go` only. Do not edit `cmd/tui/ui.go`.

Files: new `cmd/tui/chat.go`, plus one registration line from Quang in `ui.go`.
- `buildChatScreen(client *APIClient, wsURL string) tview.Primitive`: a room dropdown (three agreed
  rooms), a message list, an input field, a status line.
- Dial `/ws?token=...&room=...` with the stored JWT. On room change, close and reconnect.
- Send on Enter. Show received messages with the user name.
- All widget writes go through `app.QueueUpdateDraw`. The network goroutine never touches widgets.
- Show the connection state in the screen title: connecting, connected, disconnected.

Done check: two TUI sessions, same room: a message typed in one appears in the other.
One session in `releases`: it shows nothing. Kill the backend: the screen says disconnected and the
TUI does not freeze.

Handoff: Quang replaces the chat placeholder with your builder and adds the key binding.

### Day 10 — Verification evidence, docs, and PRs

Task: turn all of it into merge-ready proof.

- Run `go fmt ./...`, `go test ./... -race`, `go build ./cmd/catalog ./cmd/backend ./cmd/tui`.
- Record real output for your items: search and details, missing manga, catalog stopped (503),
  UDP subscribe and release, UDP isolation, WS room isolation, WS disconnect cleanup.
- Write `README` sections for: how to start `cmd/catalog` alone, the WS protocol, the UDP protocol,
  and the ports. Do not rewrite Quang's backend sections.
- Add `.env.example` with `CATALOG_GRPC_ADDR`, `MANGAHUB_BACKEND_URL`, `MANGAHUB_TCP_ADDR`,
  `MANGAHUB_UDP_ADDR`. Agree with Quang before you change hardcoded addresses in his files.
- Update the report: your contribution list, one real defect you found and fixed
  (the `defer conn.Close()` inside `startTCPSync` freeze is Quang's; pick one from your own work,
  for example a WS slow-client block or the UDP subscriber leak).
- Open two small PRs, not one large PR: (a) catalog + gRPC (already done, keep as is),
  (b) WebSocket + UDP tests + TUI chat file. Each PR needs the 6 points from the team plan.

Done check: a clean checkout builds, all tests pass, and the demo path in your lane works from a
fresh terminal.

---

## 5. Daily time budget

| Day | Task | Rough time |
| --- | --- | --- |
| 1 | Contracts + branch cleanup | 3 h |
| 2 | Hub core + tests | 4 h |
| 3 | `/ws` upgrade + pumps | 6 h |
| 4 | Isolation tests | 3 h |
| 5 | Disconnect hardening | 4 h |
| 6 | UDP tests | 3 h |
| 7 | UDP wire-in + release support | 4 h |
| 8 | UDP client for TUI | 3 h |
| 9 | TUI chat file | 6 h |
| 10 | Evidence, docs, PRs | 5 h |

## 6. Do not touch

- `cmd/backend/main.go` routes and middleware, `internal/handler/*` except by reviewed patch.
- `internal/tcp/hub.go` (Quang's TCP).
- `internal/repo/lib_repo.go`, `internal/models/user.go`, `internal/models/library.go`.
- `cmd/tui/ui.go` navigation, `cmd/tui/client.go` REST calls.

If a merge conflict appears in a file on this list, stop and hand the file back to Quang.

## 7. Check before each PR

- [ ] Build passes.
- [ ] `go test -race` passes for changed packages.
- [ ] No code outside your lane changed.
- [ ] Contract in `docs/contracts-ws-udp.md` still matches the code.
- [ ] Test output saved as report evidence.
- [ ] PR says which integration step is still needed from Quang.

## 8. Done on Day 1 to Day 3

Day 1 — contract:
- `docs/contracts-ws-udp.md`. It holds the WebSocket and UDP contract and the exact one-line handoff for
  `cmd/backend/main.go`. It is waiting for Quang's OK.
- `github.com/gorilla/websocket` v1.5.3 added to `go.mod` (one line, direct).
- `.gitignore` now ignores `.DS_Store`. The existing `.DS_Store` files were removed.
- Your open changes in `internal/models/user.go` and `internal/udp/server.go` were left alone. They are
  still uncommitted. Commit or stash them before the next feature commit.

Day 2 — Hub (`internal/ws/hub.go`, `internal/ws/hub_test.go`):
- One `Run` goroutine owns `rooms` and `where`. `Join`, `Leave`, `Broadcast` and the counts are channel
  commands with an ack, so a caller sees the result before it continues.
- One room per client. A move takes the client out of the old room and keeps the socket alive.
- 32-message queue per client. A full queue drops that client and never blocks the others.
- 7 tests: join, isolation, move, unknown room, leave, slow client, stop.

Day 3 — upgrade (`internal/ws/handler.go`, `internal/ws/client.go`, `internal/ws/handler_test.go`):
- `hub.RegisterRoutes(gin.IRouter, *auth.JWTService)` adds `GET /ws`.
- Token from the query, 401 on missing or invalid token, 400 on an unknown room, default room `general`.
- One read pump and one write pump per socket. Only the write pump writes. Ping every 54 s.
- Routing uses membership, not the `room` field in the client message. A forged room gets an error event.
- 8 tests: 401, 401 bad token, 400 bad room, welcome, default room, same-room relay, bad messages,
  disconnect cleanup.

Check: `go build ./...` OK. `go test -race ./internal/ws` OK (15 tests). Catalog and auth tests still OK.

What moved early from Day 4: the forged-room check is in the read pump and has a test. Day 4 is now
only the two-client matrix with a third client in another room, plus the leave-on-room-change check.

Still open for Day 4 and later: the UDP test file, the backend wiring, the TUI chat screen.
