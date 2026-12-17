package main

import (
	"net"
	"testing"
	"time"

	"mangahub/internal/udp"
)

func waitUDPSubscribers(t *testing.T, srv *udp.Server, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if srv.SubscriberCount() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d UDP subscribers, got %d", want, srv.SubscriberCount())
}

func TestUDPListenerReceivesResubscribesAndUnsubscribes(t *testing.T) {
	srv := udp.NewServer("127.0.0.1:0")
	if err := srv.Start(); err != nil {
		t.Fatalf("start UDP server: %v", err)
	}
	defer srv.Stop()

	listener, err := NewUDPListenerWithInterval(srv.Addr(), 120*time.Millisecond)
	if err != nil {
		t.Fatalf("NewUDPListenerWithInterval: %v", err)
	}
	defer listener.Close()

	waitUDPSubscribers(t, srv, 1)

	if err := srv.BroadcastNewChapter("12", 26); err != nil {
		t.Fatalf("BroadcastNewChapter: %v", err)
	}

	select {
	case ev := <-listener.Events():
		if ev.Type != "new_chapter" || ev.MangaID != "12" || ev.Chapter != 26 {
			t.Fatalf("unexpected release event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UDP event")
	}

	// Simulate server losing its in-memory subscriber and verify keep-alive re-subscribes.
	localAddr, ok := listener.conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		t.Fatalf("expected *net.UDPAddr, got %T", listener.conn.LocalAddr())
	}
	srv.Unsubscribe(localAddr)
	time.Sleep(160 * time.Millisecond)
	waitUDPSubscribers(t, srv, 1)

	if err := srv.BroadcastNewChapter("12", 27); err != nil {
		t.Fatalf("BroadcastNewChapter after resubscribe: %v", err)
	}
	select {
	case ev := <-listener.Events():
		if ev.Type != "new_chapter" || ev.MangaID != "12" || ev.Chapter != 27 {
			t.Fatalf("unexpected release event after resubscribe: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for UDP event after resubscribe")
	}

	if err := listener.Close(); err != nil {
		t.Fatalf("listener.Close: %v", err)
	}
	waitUDPSubscribers(t, srv, 0)
}

// Covers the production wiring: the server requires a JWT and the TUI sends one.
func TestUDPListenerAuthSubscribesOnlyWithValidToken(t *testing.T) {
	srv := udp.NewServer("127.0.0.1:0")
	srv.SetAuthenticator(func(token string) bool { return token == "valid-jwt" })
	if err := srv.Start(); err != nil {
		t.Fatalf("start UDP server: %v", err)
	}
	defer srv.Stop()

	// The legacy constructors send a tokenless subscribe; the real backend ignores it.
	anon, err := NewUDPListenerWithInterval(srv.Addr(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer anon.Close()
	time.Sleep(300 * time.Millisecond)
	if n := srv.SubscriberCount(); n != 0 {
		t.Fatalf("tokenless listener must not subscribe, got %d", n)
	}

	authed, err := NewUDPListenerAuth(srv.Addr(), "valid-jwt")
	if err != nil {
		t.Fatal(err)
	}
	defer authed.Close()
	waitUDPSubscribers(t, srv, 1)

	if err := srv.BroadcastNewChapter("3", 9); err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-authed.Events():
		if ev.MangaID != "3" || ev.Chapter != 9 {
			t.Fatalf("unexpected event %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("authenticated listener got no event")
	}
}
