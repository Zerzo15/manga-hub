# MangaHub — WebSocket and UDP contract (dev 2 → dev 1)

Status: waiting for Quang's OK. Agree before merge.
Owner of this contract: Nguyên (dev 2). Endpoints on the backend side: Quang (dev 1).

## 1. WebSocket discussion

| Item | Value |
| --- | --- |
| Path | `GET /ws` |
| Token | `?token=<jwt>` in the query string. The TUI and a browser cannot set a header on upgrade. |
| Room | `?room=general` (optional, default `general`) |
| Auth failure | HTTP 401 with `{"error":"missing token"}` or `{"error":"invalid or expired token"}`. No upgrade. |
| Bad room | HTTP 400 with `{"error":"unknown room"}`. No upgrade. |

Allowed rooms: `general`, `releases`, `offtopic`. One room per connection.
To change room, close the connection and reconnect.

### Client → server message

```json
{"type":"chat","room":"general","text":"Chapter 26 is out!"}
```

- `type` must be `chat`. Other types get an error event.
- `text` is trimmed, must not be empty, maximum 2000 bytes.
- `room` is optional. If it is present and does not match the room of the connection,
  the server returns an error and does not relay the message.
  The server routes by membership, never by this field.
- Maximum frame size is 4 KiB.

### Server → client events

```json
{"type":"welcome","room":"general","user":"alice","message":"joined room"}
{"type":"chat","room":"general","user":"alice","text":"Chapter 26 is out!","ts":"2026-12-09T10:15:04Z"}
{"type":"error","message":"text is required"}
```

`ts` is RFC 3339 in UTC. The `user` field comes from the JWT, not from the client.

### Connection rules

- Ping every 54 seconds, read deadline 60 seconds. A dead client is removed.
- Each client has a queue of 32 messages. When the queue is full, the server closes that
  client and drops it. A slow client never blocks a broadcast.
- On close, disconnect, or error, the server removes the client from the room.

## 2. UDP chapter notifications

| Item | Value |
| --- | --- |
| Port | 9091 (UDP), set by `MANGAHUB_UDP_ADDR` |
| Encoding | one JSON object per datagram, no newline |
| Client address | the server uses the source address of the datagram. No address in the payload. |

### Client → server

```json
{"type":"subscribe","token":"<jwt>"}
{"type":"unsubscribe"}
```

`subscribe` must carry the user's JWT. The backend ignores a subscribe with a missing, bad or
expired token, and a failed re-subscribe also removes the address's older registration.
Re-send `subscribe` every 30 seconds. UDP has no session and the registry is in memory.

### Server → client

```json
{"type":"new_chapter","manga_id":"12","chapter":26}
```

`manga_id` is a string, `chapter` is a number. This matches the team working plan.
Unreachable or closed receivers are removed from the registry and never stop the server.

Release order: gRPC `UpdateChapters` first, UDP broadcast second. No UDP alert if the gRPC
call fails.

## 3. Handoff to dev 1 (one line each, in `cmd/backend/main.go`)

```go
// after jwtService is ready
wsHub := ws.NewHub()
wsHub.Start()
wsHub.RegisterRoutes(r, jwtService)   // adds GET /ws to Gin
defer wsHub.Stop()
```

```go
// after the DB is ready, next to the TCP server
udpAddr := os.Getenv("MANGAHUB_UDP_ADDR") // default ":9091"
udpServer := udp.NewServer(udpAddr)
if err := udpServer.Start(); err != nil { ... }
defer udpServer.Stop()
```

`POST /api/admin/manga/:id/release` is Quang's route. It needs a JWT whose username is in
`ADMIN_USERS` (otherwise 403). It calls gRPC, then
`udpServer.BroadcastNewChapter(id, chapter)` only when gRPC returned no error.

## 4. Dependency

`github.com/gorilla/websocket` v1.5.3 was added to `go.mod`. This is a shared file.
It is the only change to `go.mod` from the WebSocket work.
