# MangaHub

MangaHub is a Go learning project with a terminal user interface. It has three programs:

| Program | What it does |
| --- | --- |
| `cmd/catalog` | gRPC Catalog Service. Owns `catalog.db`, the manga list and the chapter updates. |
| `cmd/backend` | Gin REST API, JWT auth, TCP progress sync, UDP chapter alerts, WebSocket chat. |
| `cmd/tui` | Terminal client that talks to the backend, the TCP server, the UDP server and `/ws`. |

## Requirements

- Go 1.27.1 or newer (see `go.mod`).
- macOS or Linux shell. The TUI needs a terminal that supports colors.
- No external database. SQLite files are created on first start.

## Configuration

Copy `.env.example` to `.env` and change the values you need:

```
cp .env.example .env
```

Then set a real `JWT_SECRET` in `.env`.

**Important:** only `cmd/backend` reads `.env`, through godotenv. `cmd/catalog` and `cmd/tui`
read the process environment only. For those two, export the values in your shell:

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

Start the catalog first. The backend connects to it at startup, so it must be up.

```
# terminal 1 - catalog service
JWT_SECRET=devtestsecret go run ./cmd/catalog

# terminal 2 - backend
JWT_SECRET=devtestsecret go run ./cmd/backend

# terminal 3 - TUI
go run ./cmd/tui
```

The catalog prints `gRPC Catalog Service listening on :9092`. The backend prints
`Starting Gin on :8080`. Check the backend with `curl localhost:8080/api/health`.

The TUI starts on a login screen. Use `Register` for a new account, or `Login` for an old one.

Keys inside the TUI: `1` library, `2` catalog, `3` chat, `4` alerts, `5` status, `q` quit.

## Run the catalog service alone

The catalog does not need the backend or a JWT.

```
go run ./cmd/catalog
```

On the first run it creates `./internal/database/catalog.db`, makes the schema, and seeds
30 manga. Later runs keep the existing data. Stop it with `Ctrl+C`. It shuts down gracefully.

To check the service without a client:

```
go test ./internal/catalog -v
```

## WebSocket chat protocol

| Item | Value |
| --- | --- |
| Path | `GET /ws` |
| Token | `?token=<jwt>`. The TUI and a browser cannot set a header on upgrade. |
| Room | `?room=general`. Optional. Default `general`. |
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
{"type":"subscribe"}
{"type":"unsubscribe"}
```

Server to client:

```
{"type":"new_chapter","manga_id":"12","chapter":26}
```

`manga_id` is a string. `chapter` is a number. Re-send `subscribe` every 30 seconds, because
UDP has no session and the registry lives in memory.

A release goes in one order: gRPC `UpdateChapters` first, UDP broadcast second. No alert is
sent when the gRPC call fails.

## Tests and build

```
gofmt -l ./cmd ./internal
go build ./...
go vet ./...
go test ./...
go test -race ./internal/ws ./internal/udp ./internal/handler
```

## Known limits

- The catalog database path is fixed at `./internal/database/catalog.db`.
- `.env` is read by `cmd/backend` only. Export variables for the other two programs.
- `/ws` uses plain `ws://`. There is no TLS in this project.
- The TUI chat keeps the last 200 lines in memory. There is no history on the server.
