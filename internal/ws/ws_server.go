// Package ws implements the authenticated WebSocket discussion rooms.
//
// The Server keeps room membership. One goroutine (Run) owns the maps, and every
// change is a channel command with an ack, so callers always see the result
// before they continue. No map is shared with the network code.
package ws

import (
	"errors"
	"log"
	"sync"
	"time"
)

const (
	// DefaultRoom is used when the client does not ask for a room.
	DefaultRoom = "general"

	// SendBuffer is the maximum number of messages queued for one client.
	// A client with a full queue is dropped so it cannot block a broadcast.
	SendBuffer = 32
)

var (
	// ErrUnknownRoom is returned when the room is not in the allowed list.
	ErrUnknownRoom = errors.New("unknown room")
	// ErrServerClosed is returned when the Server has stopped.
	ErrServerClosed = errors.New("Server is closed")
)

// allowedRooms is the fixed room list from docs/contracts-ws-udp.md.
var allowedRooms = map[string]bool{
	"general":  true,
	"releases": true,
	"offtopic": true,
}

// IsAllowedRoom reports whether the room name is part of the contract.
func IsAllowedRoom(room string) bool { return allowedRooms[room] }

// Client is one WebSocket session inside one room. It holds no network code,
// so the Server stays testable without sockets.
type Client struct {
	UserID   int64
	Username string
	Room     string
	Send     chan []byte

	done      chan struct{}
	closeOnce sync.Once
}

// NewClient creates a client with an empty send queue. Call Join to place it
// in a room.
func NewClient(userID int64, username string) *Client {
	return &Client{
		UserID:   userID,
		Username: username,
		Send:     make(chan []byte, SendBuffer),
		done:     make(chan struct{}),
	}
}

// Done is closed when the client is dropped. The write pump uses it to stop.
func (c *Client) Done() <-chan struct{} { return c.done }

// Drop closes the done channel. It is safe to call more than once.
func (c *Client) Drop() { c.closeOnce.Do(func() { close(c.done) }) }

// TrySend queues one message without blocking.
// It returns false when the client is dropped or its queue is full.
func (c *Client) TrySend(payload []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}

	select {
	case c.Send <- payload:
		return true
	default:
		return false
	}
}

type joinCmd struct {
	client *Client
	room   string
	ack    chan error
}

type leaveCmd struct {
	client *Client
	ack    chan struct{}
}

type castCmd struct {
	room    string
	payload []byte
	ack     chan struct{}
}

type countCmd struct {
	room  string
	reply chan int
}

// Server owns the room membership. Start it with Start or Run before use.
type Server struct {
	join  chan joinCmd
	leave chan leaveCmd
	cast  chan castCmd
	count chan countCmd
	quit  chan struct{}
	done  chan struct{}
	once  sync.Once
}

// NewServer creates a Server that is not running yet.
func NewServer() *Server {
	return &Server{
		join:  make(chan joinCmd),
		leave: make(chan leaveCmd),
		cast:  make(chan castCmd),
		count: make(chan countCmd),
		quit:  make(chan struct{}),
		done:  make(chan struct{}),
	}
}

// Start runs the Server in a new goroutine.
func (h *Server) Start() { go h.Run() }

// Done is closed after the Server stopped and all clients were dropped.
func (h *Server) Done() <-chan struct{} { return h.done }

// Stop asks the Server to drop every client and exit.
func (h *Server) Stop() {
	h.once.Do(func() { close(h.quit) })
	<-h.done
}

// Run is the only goroutine that touches the room maps. It returns after Stop.
func (h *Server) Run() {
	rooms := make(map[string]map[*Client]bool)
	where := make(map[*Client]string)

	remove := func(c *Client) (string, bool) {
		room, ok := where[c]
		if !ok {
			return "", false
		}
		delete(where, c)
		if members, ok := rooms[room]; ok {
			delete(members, c)
			if len(members) == 0 {
				delete(rooms, room)
			}
		}
		return room, true
	}

	drop := func(c *Client) {
		if room, ok := remove(c); ok {
			log.Printf("ws: user=%d dropped room=%s", c.UserID, room)
		}
		c.Drop()
	}

	defer func() {
		for room, members := range rooms {
			for c := range members {
				c.Drop()
				log.Printf("ws: dropped user=%d room=%s (shutdown)", c.UserID, room)
			}
		}
		close(h.done)
	}()

	for {
		select {
		case <-h.quit:
			return

		case cmd := <-h.join:
			if !IsAllowedRoom(cmd.room) {
				cmd.ack <- ErrUnknownRoom
				continue
			}
			// A move takes the client out of the old room and keeps it alive.
			if old, ok := remove(cmd.client); ok && old != cmd.room {
				log.Printf("ws: user=%d left room=%s", cmd.client.UserID, old)
			}
			if rooms[cmd.room] == nil {
				rooms[cmd.room] = make(map[*Client]bool)
			}
			rooms[cmd.room][cmd.client] = true
			where[cmd.client] = cmd.room
			cmd.client.Room = cmd.room
			log.Printf("ws: user=%d joined room=%s (members=%d)", cmd.client.UserID, cmd.room, len(rooms[cmd.room]))
			cmd.ack <- nil

		case cmd := <-h.leave:
			if room, ok := remove(cmd.client); ok {
				log.Printf("ws: user=%d left room=%s", cmd.client.UserID, room)
			}
			cmd.client.Drop()
			close(cmd.ack)

		case cmd := <-h.cast:
			// Copy the members first, then send outside the loop over the map.
			slow := make([]*Client, 0)
			for c := range rooms[cmd.room] {
				if !c.TrySend(cmd.payload) {
					slow = append(slow, c)
				}
			}
			for _, c := range slow {
				log.Printf("ws: user=%d room=%s dropped (slow client)", c.UserID, cmd.room)
				drop(c)
			}
			close(cmd.ack)

		case cmd := <-h.count:
			if cmd.room == "" {
				cmd.reply <- len(where)
				continue
			}
			cmd.reply <- len(rooms[cmd.room])
		}
	}
}

// Join places the client in a room and blocks until the Server did it.
// When the client was in another room, it leaves that room first.
func (h *Server) Join(c *Client, room string) error {
	if c == nil {
		return ErrUnknownRoom
	}
	ack := make(chan error, 1)

	select {
	case h.join <- joinCmd{client: c, room: room, ack: ack}:
	case <-h.done:
		return ErrServerClosed
	}

	select {
	case err := <-ack:
		return err
	case <-h.done:
		return ErrServerClosed
	}
}

// Leave removes the client from its room. It is safe to call twice.
// Leave waits, so a caller can rely on the count after it returns.
func (h *Server) Leave(c *Client) {
	if c == nil {
		return
	}
	ack := make(chan struct{})

	select {
	case h.leave <- leaveCmd{client: c, ack: ack}:
	case <-h.done:
		return
	}

	select {
	case <-ack:
	case <-h.done:
	}
}

// Broadcast sends one payload to every member of the room. It never blocks on
// a slow client: a full queue means that client is dropped.
func (h *Server) Broadcast(room string, payload []byte) {
	if payload == nil {
		return
	}
	ack := make(chan struct{})

	select {
	case h.cast <- castCmd{room: room, payload: payload, ack: ack}:
	case <-h.done:
		return
	}

	select {
	case <-ack:
	case <-h.done:
	}
}

// RoomCount returns the number of clients in one room.
func (h *Server) RoomCount(room string) int {
	reply := make(chan int, 1)

	select {
	case h.count <- countCmd{room: room, reply: reply}:
	case <-h.done:
		return 0
	}

	select {
	case n := <-reply:
		return n
	case <-time.After(2 * time.Second):
		return 0
	}
}

// ClientCount returns the number of clients in every room.
func (h *Server) ClientCount() int { return h.RoomCount("") }
