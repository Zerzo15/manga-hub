package udp

import (
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func sendDatagram(t *testing.T, conn *net.UDPConn, payload string) {
	t.Helper()
	if _, err := conn.Write([]byte(payload)); err != nil {
		t.Fatal(err)
	}
}

func TestSubscribeRequiresValidToken(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	srv.SetAuthenticator(func(token string) bool { return token == "good" })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	raddr, _ := net.ResolveUDPAddr("udp", srv.Addr())
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	sendDatagram(t, conn, `{"type":"subscribe"}`)
	sendDatagram(t, conn, `{"type":"subscribe","token":"bad"}`)
	time.Sleep(400 * time.Millisecond)
	if n := srv.SubscriberCount(); n != 0 {
		t.Fatalf("unauthenticated subscribe accepted, count=%d", n)
	}

	sendDatagram(t, conn, `{"type":"subscribe","token":"good"}`)
	deadline := time.Now().Add(2 * time.Second)
	for srv.SubscriberCount() != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := srv.SubscriberCount(); n != 1 {
		t.Fatalf("expected 1 subscriber, got %d", n)
	}
}

func TestMalformedAndUnreachableSubscribersDoNotCrashServer(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	raddr, _ := net.ResolveUDPAddr("udp", srv.Addr())
	conn, _ := net.DialUDP("udp", nil, raddr)
	sendDatagram(t, conn, "not json")
	sendDatagram(t, conn, `{"type":"subscribe"}`)
	time.Sleep(300 * time.Millisecond)
	conn.Close() // receiver disappears

	for i := 0; i < 3; i++ {
		if err := srv.BroadcastNewChapter("1", int32(10+i)); err != nil {
			t.Fatalf("broadcast failed: %v", err)
		}
	}
}

func TestFailedResubscribeDropsOldRegistration(t *testing.T) {
	var valid atomic.Bool
	valid.Store(true)
	srv := NewServer("127.0.0.1:0")
	srv.SetAuthenticator(func(string) bool { return valid.Load() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()

	raddr, _ := net.ResolveUDPAddr("udp", srv.Addr())
	conn, _ := net.DialUDP("udp", nil, raddr)
	defer conn.Close()

	sendDatagram(t, conn, `{"type":"subscribe","token":"t"}`)
	deadline := time.Now().Add(2 * time.Second)
	for srv.SubscriberCount() != 1 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if srv.SubscriberCount() != 1 {
		t.Fatal("expected subscription")
	}

	valid.Store(false) // token expires
	sendDatagram(t, conn, `{"type":"subscribe","token":"t"}`)
	deadline = time.Now().Add(2 * time.Second)
	for srv.SubscriberCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if n := srv.SubscriberCount(); n != 0 {
		t.Fatalf("stale subscription kept after failed re-subscribe, count=%d", n)
	}
}
