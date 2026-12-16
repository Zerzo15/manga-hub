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

// WSHandler handles WebSocket upgrade requests and binds sessions to ws.Server.
type WSHandler struct {
	server     *ws.Server
	jwtService *auth.JWTService
	upgrader   websocket.Upgrader
}

// NewWSHandler creates a WSHandler backed by the given ws.Server and JWTService.
// When allowAnyOrigin is true, WebSocket upgrades accept requests from any Origin.
// Otherwise, gorilla/websocket's default same-origin check is used.
func NewWSHandler(server *ws.Server, jwtService *auth.JWTService, allowAnyOrigin bool) *WSHandler {
	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
	}
	if allowAnyOrigin {
		upgrader.CheckOrigin = func(r *http.Request) bool {
			return true
		}
	}

	return &WSHandler{
		server:     server,
		jwtService: jwtService,
		upgrader:   upgrader,
	}
}

// HandleUpgrade authenticates the query token, validates the room, upgrades to
// WebSocket, and starts the client read/write pumps.
func (h *WSHandler) HandleUpgrade(c *gin.Context) {
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing token"})
		return
	}

	claims, err := h.jwtService.ValidateToken(token)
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

	socket, err := h.upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		// The upgrader already wrote the HTTP error.
		return
	}

	client := ws.NewClient(claims.UserID, claims.Username)
	link := ws.NewConnection(h.server, client, socket)

	if err := h.server.Join(client, room); err != nil {
		_ = socket.SetWriteDeadline(time.Now().Add(ws.WriteWait))
		_ = socket.WriteMessage(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "server unavailable"))
		_ = socket.Close()
		return
	}

	go link.WritePump()
	link.Send(ws.Outbound{
		Type:    "welcome",
		Room:    room,
		User:    claims.Username,
		Message: "joined room",
	})
	go link.ReadPump()
}
