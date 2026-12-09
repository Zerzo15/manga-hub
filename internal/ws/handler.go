package ws

import (
	"net/http"
	"strings"
	"time"

	"mangahub/internal/auth"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// upgrader turns a Gin request into a WebSocket connection.
// The token in the query string is the authentication, so the origin check
// only serves local demo clients (TUI and a browser page on localhost).
var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	CheckOrigin:     func(r *http.Request) bool { return true },
}

// RegisterRoutes adds GET /ws to the router.
// Dev 1 adds one line in cmd/backend/main.go; no other backend file changes.
func (h *Hub) RegisterRoutes(r gin.IRouter, jwtService *auth.JWTService) {
	r.GET("/ws", h.handleUpgrade(jwtService))
}

func (h *Hub) handleUpgrade(jwtService *auth.JWTService) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := strings.TrimSpace(c.Query("token"))
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing token"})
			return
		}

		claims, err := jwtService.ValidateToken(token)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
			return
		}

		room := strings.TrimSpace(c.Query("room"))
		if room == "" {
			room = DefaultRoom
		}
		if !IsAllowedRoom(room) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "unknown room"})
			return
		}

		socket, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			// The upgrader already wrote the HTTP error.
			return
		}

		client := NewClient(claims.UserID, claims.Username)
		link := &connection{hub: h, client: client, conn: socket}

		if err := h.Join(client, room); err != nil {
			_ = socket.SetWriteDeadline(time.Now().Add(writeWait))
			_ = socket.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "hub unavailable"))
			_ = socket.Close()
			return
		}

		go link.writePump()
		link.send(outbound{
			Type:    "welcome",
			Room:    room,
			User:    claims.Username,
			Message: "joined room",
		})
		go link.readPump()
	}
}
