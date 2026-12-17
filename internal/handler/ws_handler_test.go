package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mangahub/internal/auth"
	"mangahub/internal/ws"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

type serverEvent struct {
	Type    string `json:"type"`
	Room    string `json:"room"`
	User    string `json:"user"`
	Text    string `json:"text"`
	Message string `json:"message"`
	TS      string `json:"ts"`
}

func newTestBackend(t *testing.T) (string, *auth.JWTService, *ws.Server) {
	t.Helper()

	t.Setenv("JWT_SECRET", "test-secret")
	jwtService, err := auth.NewJWTService()
	if err != nil {
		t.Fatalf("jwt service: %v", err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	wsServer := ws.NewServer()
	wsServer.Start()
	wsHandler := NewWSHandler(wsServer, jwtService, false)
	router.GET("/ws", wsHandler.HandleUpgrade)

	httpServer := httptest.NewServer(router)
	t.Cleanup(func() {
		httpServer.Close()
		wsServer.Stop()
	})

	return "ws" + strings.TrimPrefix(httpServer.URL, "http") + "/ws", jwtService, wsServer
}

func mustToken(t *testing.T, jwtService *auth.JWTService, userID int64, username string) string {
	t.Helper()
	token, err := jwtService.GenerateToken(userID, username)
	if err != nil {
		t.Fatalf("generate token: %v", err)
	}
	return token
}

func dial(t *testing.T, wsURL string) *websocket.Conn {
	t.Helper()
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("dial %s: %v (status %d)", wsURL, err, status)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readEvent(t *testing.T, conn *websocket.Conn) serverEvent {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var event serverEvent
	if err := conn.ReadJSON(&event); err != nil {
		t.Fatalf("read event: %v", err)
	}
	return event
}

func dialStatus(t *testing.T, wsURL string) int {
	t.Helper()
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if err == nil {
		_ = conn.Close()
		t.Fatal("handshake must fail")
	}
	if resp == nil {
		t.Fatalf("handshake failed without an HTTP response: %v", err)
	}
	return resp.StatusCode
}

func TestUpgradeRejectsMissingToken(t *testing.T) {
	base, _, _ := newTestBackend(t)
	if got := dialStatus(t, base+"?room=general"); got != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", got)
	}
}

func TestUpgradeRejectsInvalidToken(t *testing.T) {
	base, _, _ := newTestBackend(t)
	if got := dialStatus(t, base+"?token=not-a-jwt&room=general"); got != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", got)
	}
}

func TestUpgradeRejectsUnknownRoom(t *testing.T) {
	base, jwtService, _ := newTestBackend(t)
	token := mustToken(t, jwtService, 1, "alice")
	if got := dialStatus(t, base+"?token="+token+"&room=secret"); got != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", got)
	}
}

func TestUpgradeSendsWelcomeAndJoinsTheRoom(t *testing.T) {
	base, jwtService, wsServer := newTestBackend(t)
	token := mustToken(t, jwtService, 1, "alice")

	conn := dial(t, base+"?token="+token+"&room=releases")

	welcome := readEvent(t, conn)
	if welcome.Type != "welcome" {
		t.Fatalf("type = %q, want welcome", welcome.Type)
	}
	if welcome.Room != "releases" {
		t.Fatalf("room = %q, want releases", welcome.Room)
	}
	if welcome.User != "alice" {
		t.Fatalf("user = %q, want alice", welcome.User)
	}
	if got := wsServer.RoomCount("releases"); got != 1 {
		t.Fatalf("releases members = %d, want 1", got)
	}
}

func TestDefaultRoomIsGeneral(t *testing.T) {
	base, jwtService, wsServer := newTestBackend(t)
	token := mustToken(t, jwtService, 1, "alice")

	conn := dial(t, base+"?token="+token)
	if welcome := readEvent(t, conn); welcome.Room != ws.DefaultRoom {
		t.Fatalf("room = %q, want %q", welcome.Room, ws.DefaultRoom)
	}
	if got := wsServer.RoomCount(ws.DefaultRoom); got != 1 {
		t.Fatalf("general members = %d, want 1", got)
	}
}

func TestChatIsRelayedToTheSameRoom(t *testing.T) {
	base, jwtService, _ := newTestBackend(t)

	aliceConn := dial(t, base+"?token="+mustToken(t, jwtService, 1, "alice")+"&room=general")
	bobConn := dial(t, base+"?token="+mustToken(t, jwtService, 2, "bob")+"&room=general")
	readEvent(t, aliceConn)
	readEvent(t, bobConn)

	if err := aliceConn.WriteJSON(map[string]string{
		"type": "chat",
		"room": "general",
		"text": "Chapter 26 is out!",
	}); err != nil {
		t.Fatalf("write chat: %v", err)
	}

	for _, conn := range []*websocket.Conn{aliceConn, bobConn} {
		event := readEvent(t, conn)
		if event.Type != "chat" || event.Text != "Chapter 26 is out!" {
			t.Fatalf("event = %+v, want chat with the text", event)
		}
		if event.User != "alice" || event.Room != "general" || event.TS == "" {
			t.Fatalf("event = %+v, want alice, general and a timestamp", event)
		}
	}
}

func TestBadMessagesReturnErrorsAndKeepTheConnection(t *testing.T) {
	base, jwtService, wsServer := newTestBackend(t)
	conn := dial(t, base+"?token="+mustToken(t, jwtService, 1, "alice")+"&room=general")
	readEvent(t, conn)

	cases := []struct {
		name    string
		message string
		want    string
	}{
		{"unsupported type", `{"type":"join"}`, "unsupported message type"},
		{"empty text", `{"type":"chat","text":"   "}`, "text is required"},
		{"other room", `{"type":"chat","room":"releases","text":"hi"}`, "you are not a member of room releases"},
		{"invalid json", `{"type":`, "invalid JSON message"},
	}

	for _, tc := range cases {
		if err := conn.WriteMessage(websocket.TextMessage, []byte(tc.message)); err != nil {
			t.Fatalf("%s: write: %v", tc.name, err)
		}
		if event := readEvent(t, conn); event.Type != "error" || event.Message != tc.want {
			t.Fatalf("%s: got %+v, want error %q", tc.name, event, tc.want)
		}
	}

	// The connection must still work and must still be in its own room.
	if got := wsServer.RoomCount("releases"); got != 0 {
		t.Fatalf("releases members = %d, want 0", got)
	}
	if err := conn.WriteJSON(map[string]string{"type": "chat", "text": "still here"}); err != nil {
		t.Fatalf("write after errors: %v", err)
	}
	if event := readEvent(t, conn); event.Text != "still here" {
		t.Fatalf("got %+v, want the chat relay", event)
	}
}

func TestDisconnectRemovesTheClient(t *testing.T) {
	base, jwtService, wsServer := newTestBackend(t)
	conn := dial(t, base+"?token="+mustToken(t, jwtService, 1, "alice")+"&room=general")
	readEvent(t, conn)

	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if wsServer.RoomCount("general") == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("general members = %d, want 0 after the disconnect", wsServer.RoomCount("general"))
}
