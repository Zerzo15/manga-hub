package ws

import (
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const (
	// writeWait is the time allowed for one write to the socket.
	writeWait = 10 * time.Second
	// pongWait is the read deadline. A ping is sent before it expires.
	pongWait = 60 * time.Second
	// pingPeriod is how often the server sends a ping.
	pingPeriod = (pongWait * 9) / 10
	// maxMessageSize is the largest accepted client frame.
	maxMessageSize = 4 << 10
	// maxChatLength is the largest accepted chat text.
	maxChatLength = 2000
)

// inbound is the client to server message from the contract.
type inbound struct {
	Type string `json:"type"`
	Room string `json:"room"`
	Text string `json:"text"`
}

// outbound is the server to client event from the contract.
type outbound struct {
	Type    string `json:"type"`
	Room    string `json:"room,omitempty"`
	User    string `json:"user,omitempty"`
	Text    string `json:"text,omitempty"`
	Message string `json:"message,omitempty"`
	TS      string `json:"ts,omitempty"`
}

func mustJSON(v outbound) []byte {
	payload, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return payload
}

func errorPayload(message string) []byte {
	return mustJSON(outbound{Type: "error", Message: message})
}

// connection joins one socket to one hub client.
// Only the write pump writes to the socket, so messages never interleave.
type connection struct {
	server *Server
	client *Client
	conn   *websocket.Conn
}

// ServeConnection joins a user to a room and starts handling the socket.
func (s *Server) ServeConnection(conn *websocket.Conn, userID int64, username, room string) error {
	client := NewClient(userID, username)
	if err := s.Join(client, room); err != nil {
		return err
	}

	link := &connection{server: s, client: client, conn: conn}
	go link.writePump()
	link.send(outbound{
		Type:    "welcome",
		Room:    room,
		User:    username,
		Message: "joined room",
	})
	go link.readPump()
	return nil
}

// send queues one event for the write pump.
func (c *connection) send(event outbound) {
	payload := mustJSON(event)
	if payload == nil {
		return
	}
	c.client.TrySend(payload)
}

// readPump reads client frames until the socket fails, then cleans up.
func (c *connection) readPump() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("ws: read pump panic user=%d: %v", c.client.UserID, r)
		}
	}()
	defer func() {
		c.server.Leave(c.client)
		c.client.Drop()
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(maxMessageSize)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				log.Printf("ws: user=%d read error: %v", c.client.UserID, err)
			}
			return
		}

		var msg inbound
		if err := json.Unmarshal(raw, &msg); err != nil {
			c.send(outbound{Type: "error", Message: "invalid JSON message"})
			continue
		}

		if msg.Type != "chat" {
			c.send(outbound{Type: "error", Message: "unsupported message type"})
			continue
		}

		text := strings.TrimSpace(msg.Text)
		if text == "" {
			c.send(outbound{Type: "error", Message: "text is required"})
			continue
		}
		if len(text) > maxChatLength {
			c.send(outbound{Type: "error", Message: "text is too long"})
			continue
		}

		// Membership decides the room. A client cannot reach another room by
		// putting a different room name in its own message.
		if msg.Room != "" && msg.Room != c.client.Room {
			c.send(outbound{Type: "error", Message: "you are not a member of room " + msg.Room})
			continue
		}

		c.server.Broadcast(c.client.Room, mustJSON(outbound{
			Type: "chat",
			Room: c.client.Room,
			User: c.client.Username,
			Text: text,
			TS:   time.Now().UTC().Format(time.RFC3339),
		}))
	}
}

// writePump is the only writer to the socket. It stops when the client is
// dropped, and closes the socket so the read pump also stops.
func (c *connection) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		_ = c.conn.Close()
	}()

	for {
		select {
		case payload := <-c.client.Send:
			if err := c.conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
				c.client.Drop()
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, payload); err != nil {
				c.client.Drop()
				return
			}

		case <-c.client.Done():
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			_ = c.conn.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			return

		case <-ticker.C:
			if err := c.conn.SetWriteDeadline(time.Now().Add(writeWait)); err != nil {
				c.client.Drop()
				return
			}
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				c.client.Drop()
				return
			}
		}
	}
}
