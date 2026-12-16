package main

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"mangahub/internal/auth"
	"mangahub/internal/handler"
	"mangahub/internal/ws"

	"github.com/gin-gonic/gin"
)

func TestBuildWSURL(t *testing.T) {
	got, err := buildWSURL("http://localhost:8080", "", "tok123", "general")
	if err != nil {
		t.Fatalf("buildWSURL failed: %v", err)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse URL: %v", err)
	}
	if u.Scheme != "ws" || u.Host != "localhost:8080" || u.Path != "/ws" {
		t.Fatalf("unexpected URL parts: %s", got)
	}
	if u.Query().Get("token") != "tok123" || u.Query().Get("room") != "general" {
		t.Fatalf("unexpected query params: %s", u.RawQuery)
	}

	httpsGot, err := buildWSURL("https://example.com/api", "", "t", "releases")
	if err != nil {
		t.Fatalf("buildWSURL https failed: %v", err)
	}
	u2, _ := url.Parse(httpsGot)
	if u2.Scheme != "wss" || u2.Path != "/api/ws" {
		t.Fatalf("unexpected https conversion: %s", httpsGot)
	}

	overrideGot, err := buildWSURL("http://localhost:8080", "ws://127.0.0.1:9999/ws", "tok+1 &2=3", "offtopic")
	if err != nil {
		t.Fatalf("buildWSURL override failed: %v", err)
	}
	u3, _ := url.Parse(overrideGot)
	if u3.Scheme != "ws" || u3.Host != "127.0.0.1:9999" || u3.Path != "/ws" || u3.Query().Get("room") != "offtopic" {
		t.Fatalf("unexpected override URL: %s", overrideGot)
	}
	if u3.Query().Get("token") != "tok+1 &2=3" || !strings.Contains(u3.RawQuery, "%2B") || !strings.Contains(u3.RawQuery, "%26") {
		t.Fatalf("expected encoded special characters in token query, got %s", u3.RawQuery)
	}
}

func waitWSCount(t *testing.T, srv *ws.Server, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.ClientCount() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d WS clients, got %d", want, srv.ClientCount())
}

func nextWSEvent(t *testing.T, c *WSChatClient) wsChatInbound {
	t.Helper()
	select {
	case ev, ok := <-c.Events():
		if !ok {
			t.Fatal("WS events channel closed unexpectedly")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WS event")
		return wsChatInbound{}
	}
}

func TestWSChatClientRoomIsolationAndDisconnect(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-for-tui-ws-chat")
	jwtSvc, err := auth.NewJWTService()
	if err != nil {
		t.Fatalf("NewJWTService: %v", err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	wsServer := ws.NewServer()
	wsServer.Start()
	defer wsServer.Stop()
	wsHandler := handler.NewWSHandler(wsServer, jwtSvc)
	r.GET("/ws", wsHandler.HandleUpgrade)

	srv := httptest.NewServer(r)
	defer srv.Close()

	tokAlice, err := jwtSvc.GenerateToken(1, "alice")
	if err != nil {
		t.Fatalf("token alice: %v", err)
	}
	tokBob, err := jwtSvc.GenerateToken(2, "bob")
	if err != nil {
		t.Fatalf("token bob: %v", err)
	}
	tokCharlie, err := jwtSvc.GenerateToken(3, "charlie")
	if err != nil {
		t.Fatalf("token charlie: %v", err)
	}

	urlAlice, _ := buildWSURL(srv.URL, "", tokAlice, "general")
	urlBob, _ := buildWSURL(srv.URL, "", tokBob, "general")
	urlCharlie, _ := buildWSURL(srv.URL, "", tokCharlie, "releases")

	alice, err := DialWSChat(urlAlice)
	if err != nil {
		t.Fatalf("dial alice: %v", err)
	}
	defer alice.Close()

	bob, err := DialWSChat(urlBob)
	if err != nil {
		t.Fatalf("dial bob: %v", err)
	}
	defer bob.Close()

	charlie, err := DialWSChat(urlCharlie)
	if err != nil {
		t.Fatalf("dial charlie: %v", err)
	}
	defer charlie.Close()

	if ev := nextWSEvent(t, alice); ev.Type != "welcome" || ev.Room != "general" {
		t.Fatalf("alice expected welcome, got %+v", ev)
	}
	if ev := nextWSEvent(t, bob); ev.Type != "welcome" || ev.Room != "general" {
		t.Fatalf("bob expected welcome, got %+v", ev)
	}
	if ev := nextWSEvent(t, charlie); ev.Type != "welcome" || ev.Room != "releases" {
		t.Fatalf("charlie expected welcome, got %+v", ev)
	}

	if err := alice.SendChat("general", "hello general"); err != nil {
		t.Fatalf("alice SendChat: %v", err)
	}

	if ev := nextWSEvent(t, bob); ev.Type != "chat" || ev.User != "alice" || ev.Text != "hello general" {
		t.Fatalf("bob expected alice chat, got %+v", ev)
	}

	select {
	case ev := <-charlie.Events():
		t.Fatalf("charlie in releases should not receive general chat: %+v", ev)
	case <-time.After(350 * time.Millisecond):
	}

	_ = alice.Close()
	_ = bob.Close()
	_ = charlie.Close()
	waitWSCount(t, wsServer, 0)
}
