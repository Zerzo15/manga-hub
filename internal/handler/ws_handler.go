package handler

import (
	"net/http"
	"strings"
	"time"

	"mangahub/internal/auth"
	"mangahub/internal/ws"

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

type WebSocketHandler struct {
	server *ws.Server
}

func NewWebSocketHandler(server *ws.Server) *WebSocketHandler {
	return &WebSocketHandler{server: server}
}

// RegisterRoutes adds GET /ws to the router.
func (s *WebSocketHandler) RegisterRoutes(r gin.IRouter, jwtService *auth.JWTService) {
	r.GET("/ws", s.handleUpgrade(jwtService))
}

func (s *WebSocketHandler) handleUpgrade(jwtService *auth.JWTService) gin.HandlerFunc {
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
			room = ws.DefaultRoom
		}
		if !ws.IsAllowedRoom(room) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "unknown room"})
			return
		}

		socket, err := upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			// The upgrader already wrote the HTTP error.
			return
		}

		if err := s.server.ServeConnection(socket, claims.UserID, claims.Username, room); err != nil {
			_ = socket.SetWriteDeadline(time.Now().Add(time.Second))
			_ = socket.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "Server unavailable"))
			_ = socket.Close()
		}
	}
}
