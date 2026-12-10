package test

import (
	"bufio"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"

	"mangahub/internal/auth"
	"mangahub/internal/tcp"
)

func startTestTCPServer(t *testing.T) (*tcp.Server, *auth.JWTService, string) {
	t.Helper()
	t.Setenv("JWT_SECRET", "test-secret-for-tcp-hub")
	jwtSvc, err := auth.NewJWTService()
	if err != nil {
		t.Fatalf("NewJWTService failed: %v", err)
	}

	// Find a free local port first, then start the server on it.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to reserve port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srv := tcp.NewServer(addr, jwtSvc)
	go func() {
		_ = srv.Start()
	}()

	// Wait briefly for the server to start accepting connections.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	t.Cleanup(func() {
		_ = srv.Stop()
	})
	return srv, jwtSvc, addr
}

func connectAndAuthTCP(t *testing.T, addr, token, sessionID string) (net.Conn, *bufio.Scanner) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial %s failed: %v", addr, err)
	}

	payload, err := json.Marshal(tcp.AuthMessage{
		Type:      "auth",
		Token:     token,
		SessionID: sessionID,
	})
	if err != nil {
		_ = conn.Close()
		t.Fatalf("marshal auth failed: %v", err)
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		_ = conn.Close()
		t.Fatalf("write auth failed: %v", err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		_ = conn.Close()
		t.Fatalf("expected auth response, got err=%v", scanner.Err())
	}

	var resp map[string]string
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		_ = conn.Close()
		t.Fatalf("unmarshal auth_ok failed: %v", err)
	}
	if resp["type"] != "auth_ok" {
		_ = conn.Close()
		t.Fatalf("expected auth_ok, got %v", resp)
	}
	_ = conn.SetReadDeadline(time.Time{})
	return conn, scanner
}

func TestTCPHubAuthRejection(t *testing.T) {
	_, _, addr := startTestTCPServer(t)

	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer conn.Close()

	_, _ = conn.Write([]byte(`{"type":"auth","token":"invalid.jwt.token"}` + "\n"))
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))

	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		t.Fatalf("expected error response, got err=%v", scanner.Err())
	}
	var resp map[string]string
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal error failed: %v", err)
	}
	if resp["type"] != "error" {
		t.Fatalf("expected error response type, got %q", resp["type"])
	}
}

func TestTCPHubSessionExclusionAndUserIsolation(t *testing.T) {
	srv, jwtSvc, addr := startTestTCPServer(t)

	tokenUser1, err := jwtSvc.GenerateToken(1, "alice")
	if err != nil {
		t.Fatalf("GenerateToken user1 failed: %v", err)
	}
	tokenUser2, err := jwtSvc.GenerateToken(2, "bob")
	if err != nil {
		t.Fatalf("GenerateToken user2 failed: %v", err)
	}

	connA, scanA := connectAndAuthTCP(t, addr, tokenUser1, "session-a")
	defer connA.Close()

	connB, scanB := connectAndAuthTCP(t, addr, tokenUser1, "session-b")
	defer connB.Close()

	connUser2, scanUser2 := connectAndAuthTCP(t, addr, tokenUser2, "session-user2")
	defer connUser2.Close()

	// Broadcast progress from user 1's session-a.
	srv.BroadcastProgress(1, 42, 10, 2, "session-a")

	// Session B (same user, different session) must receive the event.
	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	if !scanB.Scan() {
		t.Fatalf("session-b did not receive progress event: %v", scanB.Err())
	}
	var ev tcp.ProgressEvent
	if err := json.Unmarshal(scanB.Bytes(), &ev); err != nil {
		t.Fatalf("unmarshal progress event failed: %v", err)
	}
	if ev.Type != "progress_updated" || ev.MangaID != 42 || ev.CurrentChapter != 10 || ev.Version != 2 {
		t.Fatalf("unexpected progress event: %+v", ev)
	}

	// Session A (originating session) must NOT receive the event.
	_ = connA.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if scanA.Scan() {
		t.Fatalf("session-a should not receive its own progress event, got: %s", scanA.Text())
	}

	// User 2 must NOT receive User 1's event.
	_ = connUser2.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if scanUser2.Scan() {
		t.Fatalf("user 2 should not receive user 1's event, got: %s", scanUser2.Text())
	}
}

func TestTCPHubDisconnectAndConcurrency(t *testing.T) {
	srv, jwtSvc, addr := startTestTCPServer(t)

	token, err := jwtSvc.GenerateToken(7, "charlie")
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	conn1, _ := connectAndAuthTCP(t, addr, token, "c1")
	conn2, scan2 := connectAndAuthTCP(t, addr, token, "c2")
	defer conn2.Close()

	// Close conn1 abruptly; broadcasting should still succeed for conn2.
	_ = conn1.Close()

	var wg sync.WaitGroup
	for i := 1; i <= 5; i++ {
		wg.Add(1)
		go func(chap int) {
			defer wg.Done()
			srv.BroadcastProgress(7, 1, chap, chap, "c-other")
		}(i)
	}
	wg.Wait()

	_ = conn2.SetReadDeadline(time.Now().Add(2 * time.Second))
	received := 0
	for received < 5 && scan2.Scan() {
		received++
	}
	if received != 5 {
		t.Fatalf("expected 5 events on surviving client, got %d (err=%v)", received, scan2.Err())
	}
}
