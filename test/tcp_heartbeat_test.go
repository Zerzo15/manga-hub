package test

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
	"time"

	"mangahub/internal/auth"
	"mangahub/internal/tcp"
)

func waitForClients(t *testing.T, srv *tcp.Server, userID int64, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if srv.ClientCount(userID) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d TCP sessions for user %d, got %d", want, userID, srv.ClientCount(userID))
}

func TestTCPHubRemovesDisconnectedClients(t *testing.T) {
	srv, jwtSvc, addr := startTestTCPServer(t)
	token, _ := jwtSvc.GenerateToken(7, "charlie")

	c1, _ := connectAndAuthTCP(t, addr, token, "c1")
	c2, _ := connectAndAuthTCP(t, addr, token, "c2")
	waitForClients(t, srv, 7, 2)

	_ = c1.Close()
	waitForClients(t, srv, 7, 1)
	_ = c2.Close()
	waitForClients(t, srv, 7, 0)
}

func TestTCPHeartbeatKeepsLiveSessionsAndDropsSilentOnes(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-heartbeat")
	jwtSvc, err := auth.NewJWTService()
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srv := tcp.NewServer(addr, jwtSvc)
	srv.SetHeartbeat(100*time.Millisecond, 500*time.Millisecond)
	go func() { _ = srv.Start() }()
	t.Cleanup(func() { _ = srv.Stop() })
	for i := 0; i < 100; i++ {
		if c, err := net.DialTimeout("tcp", addr, 50*time.Millisecond); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	token, _ := jwtSvc.GenerateToken(9, "dana")
	live, liveScan := connectAndAuthTCP(t, addr, token, "live")
	defer live.Close()
	silent, _ := connectAndAuthTCP(t, addr, token, "silent")
	defer silent.Close()
	waitForClients(t, srv, 9, 2)

	// "live" behaves like the TUI: it answers every ping with a pong.
	pings := make(chan struct{}, 64)
	go func() {
		for liveScan.Scan() {
			var m struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(liveScan.Bytes(), &m) == nil && m.Type == "ping" {
				pings <- struct{}{}
				_, _ = live.Write([]byte(`{"type":"pong"}` + "\n"))
			}
		}
	}()

	select {
	case <-pings:
	case <-time.After(2 * time.Second):
		t.Fatal("server never sent an application ping")
	}

	// "silent" never answers, so the idle timeout must remove it; "live" must survive it.
	waitForClients(t, srv, 9, 1)
	time.Sleep(700 * time.Millisecond) // longer than the idle timeout
	if got := srv.ClientCount(9); got != 1 {
		t.Fatalf("live session should stay connected, sessions=%d", got)
	}

	_ = silent.SetReadDeadline(time.Now().Add(time.Second))
	r := bufio.NewReader(silent)
	for { // drain pings until the server closes the socket
		if _, err := r.ReadString('\n'); err != nil {
			break
		}
	}
}
