# MangaHub

MangaHub is a Go learning project with a terminal user interface. It has three programs:

| Program | What it does |
| --- | --- |
| `cmd/catalog` | gRPC Catalog Service. Owns `catalog.db`, the manga list and the chapter updates. |
| `cmd/backend` | Gin REST API, JWT auth, TCP progress sync, UDP chapter alerts, WebSocket chat. |
| `cmd/tui` | Terminal client that talks to the backend, the TCP server, the UDP server and `/ws`. |

## Requirements

- Go 1.26.10 or newer. The dependencies (gin-contrib/sse, grpc, x/crypto, ...) need Go 1.26,
  so the `go` line in `go.mod` cannot be lowered to the course's 1.25 without downgrading them.
  A Go 1.25 toolchain downloads 1.26.10 automatically when `GOTOOLCHAIN=auto` (the default).
- Windows (PowerShell), macOS or Linux. The TUI needs a terminal that supports colors.
- No external database. SQLite files are created on first start.

## Configuration

Copy `.env.example` to `.env` and change the values you need:

```
cp .env.example .env          # macOS / Linux
Copy-Item .env.example .env   # Windows PowerShell
```

Then set a real `JWT_SECRET` in `.env`.

**WebSocket origin check (`MANGAHUB_ALLOW_ANY_ORIGIN`):** Defaults to `false`, which uses
Gorilla’s same-origin protection. Setting it to `true` disables that check and is intended only
for local browser/demo testing.

**Important:** `cmd/backend` and `cmd/catalog` load `.env` through godotenv (real environment
variables win over `.env`). `cmd/tui` reads the process environment only, so export its values
in your shell:

```
export CATALOG_GRPC_ADDR=localhost:9092
export MANGAHUB_BACKEND_URL=http://localhost:8080
export MANGAHUB_TCP_ADDR=localhost:9090
export MANGAHUB_UDP_ADDR=localhost:9091
```

## Ports

| Component | Port | Purpose |
| --- | --- | --- |
| Gin HTTP and WebSocket | 8080 | REST API and the `/ws` upgrade |
| TCP | 9090 | Reading progress sync between sessions of the same user |
| UDP | 9091 | New chapter notifications |
| gRPC Catalog Service | 9092 | Backend to catalog communication |

## Start order

Start the catalog first for a normal run. The backend does not need it at startup (the gRPC
client connects lazily). With the catalog down, catalog requests return `503` until it is back.

```
# terminal 1 - catalog service
go run ./cmd/catalog

# terminal 2 - backend (reads .env; JWT_SECRET is required)
go run ./cmd/backend

# terminal 3 - TUI
go run ./cmd/tui
```

The catalog prints `gRPC Catalog Service listening on <addr>` using the configured
`CATALOG_GRPC_ADDR` (default `:9092`). The backend prints `Started GIN on :8080`. Check the
backend with `curl localhost:8080/api/health`.

The TUI starts on a login screen. Use `Register` for a new account, or `Login` for an old one.

Keys inside the TUI: `1` library, `2` catalog, `3` chat, `4` alerts, `5` status, `Ctrl+Q` quit
(plain `q` is ignored on purpose, so it can be typed in text fields).

## Admin release and demo accounts

`POST /api/admin/manga/:id/release` is limited to the usernames in `ADMIN_USERS`
(comma separated, default `admin`). Other users get `403`. At startup the backend creates
each admin account that does not exist, using `ADMIN_PASSWORD`, and registration of those
names is refused (`409`), so nobody can claim `admin` through open registration. Set
`ADMIN_PASSWORD` in `.env` (the backend warns if it is missing). Log in as `admin` and call:

```
curl -X POST localhost:8080/api/admin/manga/1/release -H "Authorization: Bearer <token>" -H "Content-Type: application/json" -d "{\"total_chapters\":1200}"
```

Demo accounts: `admin` (seeded, password from `ADMIN_PASSWORD`). Other users such as
`alice` and `bob` are created through the TUI Register screen. No other accounts are shipped.

## Run the catalog service alone

The catalog does not need the backend or a JWT.

```
go run ./cmd/catalog
```

On the first run it creates `./internal/database/catalog.db` (override this location with
`CATALOG_DB_PATH`), makes the schema, and seeds 30 manga. Later runs keep the existing data.
Stop it with `Ctrl+C`. It shuts down gracefully.

To check the service without a client:

```
go test ./internal/catalog -v
```

## TCP progress sync protocol

`PUT /api/library/:mangaId/progress` requires `current_chapter` and accepts an optional `status`
(`reading`, `plan-to-read`, `completed`, `dropped`); when `status` is omitted or empty, the
existing status is kept.

One JSON object per line. The first line from the client is `{"type":"auth","token":"<jwt>","session_id":"..."}`;
the server answers `auth_ok`. After that the server sends `progress_updated` events only to
other sessions of the same user. Heartbeat: the server sends `{"type":"ping"}` every 30 seconds,
the TUI answers `{"type":"pong"}`, and a session silent for 90 seconds is closed and removed
(OS TCP keepalive is also on).

## WebSocket chat protocol

| Item | Value |
| --- | --- |
| Path | `GET /ws` |
| Token | `?token=<jwt>`. The TUI and a browser cannot set a header on upgrade. |
| Room | `?room=general`. Optional. Default `general`. |
| Origin check | `MANGAHUB_ALLOW_ANY_ORIGIN` (default `false`: Gorilla same-origin protection; `true` is only for local browser/demo testing). |
| Auth failure | HTTP 401 before upgrade. |
| Bad room | HTTP 400 before upgrade. |

Allowed rooms: `general`, `releases`, `offtopic`. One room per connection. To change room,
close the connection and join again.

Client to server:

```
{"type":"chat","room":"general","text":"Chapter 26 is out!"}
```

Server to client:

```
{"type":"welcome","room":"general","user":"alice","message":"joined room"}
{"type":"chat","room":"general","user":"alice","text":"Chapter 26 is out!","ts":"2026-12-09T10:15:04Z"}
{"type":"error","message":"text is required"}
```

Rules:
- The server routes by room membership. The `room` field in a client message never moves a client.
- `user` comes from the JWT, never from the client.
- Text is trimmed, must not be empty, maximum 2000 bytes. Maximum frame size is 4 KiB.
- Ping every 54 seconds, read deadline 60 seconds.
- Each client has a 32 message queue. When it is full, the server drops that client and
  does not block the room.

## UDP chapter notification protocol

| Item | Value |
| --- | --- |
| Port | 9091, set by `MANGAHUB_UDP_ADDR` |
| Encoding | one JSON object per datagram, no newline |
| Client address | taken from the datagram source, not from the payload |

Client to server:

```
{"type":"subscribe","token":"<jwt>"}
{"type":"unsubscribe"}
```

Server to client:

```
{"type":"new_chapter","manga_id":"12","chapter":26}
```

The backend ignores a subscribe datagram without a valid JWT. `manga_id` is a string. `chapter` is a number. Re-send `subscribe` every 30 seconds, because
UDP has no session and the registry lives in memory.

A release goes in one order: gRPC `UpdateChapters` first, UDP broadcast second. No alert is
sent when the gRPC call fails.

## Tests and build

```
gofmt -l ./cmd ./internal ./proto ./test
go build ./...
go vet ./...
go test ./...
go test -race ./...
```

`-race` needs cgo (a C compiler). On Windows without one, run it in WSL or skip it and say so.

## Known limits

- Redis caching (optional F07) is not implemented.
- Admin is a username allowlist (`ADMIN_USERS`) with a seeded account, not a database role.
- The UDP subscriber list is in memory; the TUI re-subscribes every 30 seconds.
- `/ws` uses plain `ws://`. There is no TLS in this project.
- The TUI chat keeps the last 200 lines in memory. There is no history on the server.