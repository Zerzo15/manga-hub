package udp

import (
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

func dialListener(t *testing.T, serverAddr string) (*net.UDPConn, *net.UDPAddr) {
	t.Helper()
	raddr, err := net.ResolveUDPAddr("udp", serverAddr)
	if err != nil {
		t.Fatalf("resolve server addr: %v", err)
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen client udp: %v", err)
	}
	laddr, err := net.ResolveUDPAddr("udp", conn.LocalAddr().String())
	if err != nil {
		_ = conn.Close()
		t.Fatalf("resolve local addr: %v", err)
	}
	if _, err := conn.WriteToUDP([]byte(`{"type":"subscribe"}`), raddr); err != nil {
		_ = conn.Close()
		t.Fatalf("send subscribe: %v", err)
	}
	return conn, laddr
}

func TestStartRepeatedAndStopRepeatedConcurrent(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	if err := srv.Start(); err != nil {
		t.Fatalf("first Start failed: %v", err)
	}
	if err := srv.Start(); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("expected ErrAlreadyStarted on repeated Start, got %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = srv.Stop()
		}()
	}
	wg.Wait()

	if err := srv.Stop(); err != nil {
		t.Fatalf("post-concurrent Stop failed: %v", err)
	}
	if err := srv.Start(); !errors.Is(err, ErrServerStopped) {
		t.Fatalf("expected ErrServerStopped after Stop, got %v", err)
	}
}

func TestStopWithoutStartAndBroadcastWhenNotRunning(t *testing.T) {
	srv := NewServer("127.0.0.1:0")

	if err := srv.Stop(); err != nil {
		t.Fatalf("Stop before Start failed: %v", err)
	}
	if err := srv.Start(); !errors.Is(err, ErrServerStopped) {
		t.Fatalf("expected ErrServerStopped, got %v", err)
	}
	if err := srv.BroadcastNewChapter("1", 2); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning, got %v", err)
	}
}

func TestConcurrentStartBindsOnlyOneSocket(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	defer func() { _ = srv.Stop() }()

	var wg sync.WaitGroup
	var mu sync.Mutex
	started, already := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := srv.Start()
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				started++
			case errors.Is(err, ErrAlreadyStarted):
				already++
			default:
				t.Errorf("unexpected Start error: %v", err)
			}
		}()
	}
	wg.Wait()

	if started != 1 || already != 7 {
		t.Fatalf("expected 1 success and 7 ErrAlreadyStarted, got %d success and %d already", started, already)
	}
}

func TestSubscriberIsolationAndUnsubscribe(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	if err := srv.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = srv.Stop() }()

	subConn, _ := dialListener(t, srv.Addr())
	defer subConn.Close()

	unsubConn, _ := dialListener(t, srv.Addr())
	defer unsubConn.Close()

	// Non-subscriber listener that never subscribed
	otherConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatalf("listen otherConn: %v", err)
	}
	defer otherConn.Close()

	// Wait briefly for server readLoop to process subscribe packets
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if srv.SubscriberCount() == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if srv.SubscriberCount() != 2 {
		t.Fatalf("expected 2 subscribers, got %d", srv.SubscriberCount())
	}

	// Unsubscribe unsubConn
	raddr, _ := net.ResolveUDPAddr("udp", srv.Addr())
	_, _ = unsubConn.WriteToUDP([]byte(`{"type":"unsubscribe"}`), raddr)
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if srv.SubscriberCount() == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if srv.SubscriberCount() != 1 {
		t.Fatalf("expected 1 subscriber after unsubscribe, got %d", srv.SubscriberCount())
	}

	if err := srv.BroadcastNewChapter("12", 26); err != nil {
		t.Fatalf("BroadcastNewChapter failed: %v", err)
	}

	// subConn receives event
	_ = subConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	buf := make([]byte, 1024)
	n, _, err := subConn.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("expected subConn to receive broadcast: %v", err)
	}
	var ev ReleaseEvent
	if err := json.Unmarshal(buf[:n], &ev); err != nil {
		t.Fatalf("unmarshal event: %v", err)
	}
	if ev.Type != "new_chapter" || ev.MangaID != "12" || ev.Chapter != 26 {
		t.Fatalf("unexpected event: %+v", ev)
	}

	// unsubConn and otherConn must not receive event
	_ = unsubConn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, _, err := unsubConn.ReadFromUDP(buf); err == nil {
		t.Fatal("expected unsubscribed listener not to receive broadcast")
	}

	_ = otherConn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, _, err := otherConn.ReadFromUDP(buf); err == nil {
		t.Fatal("expected non-subscribed listener not to receive broadcast")
	}
}

func TestMalformedDatagramsAndClosedReceiverAndConcurrency(t *testing.T) {
	srv := NewServer("127.0.0.1:0")
	if err := srv.Start(); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() { _ = srv.Stop() }()

	raddr, _ := net.ResolveUDPAddr("udp", srv.Addr())
	sender, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()

	// Send malformed JSON and unknown control types
	_, _ = sender.WriteToUDP([]byte(`not-json`), raddr)
	_, _ = sender.WriteToUDP([]byte(`{"type":"unknown"}`), raddr)

	// Register a receiver and close its socket immediately to simulate failed/unreachable receiver
	deadConn, _ := dialListener(t, srv.Addr())
	time.Sleep(50 * time.Millisecond)
	_ = deadConn.Close()

	// Register a healthy receiver
	goodConn, _ := dialListener(t, srv.Addr())
	defer goodConn.Close()
	time.Sleep(50 * time.Millisecond)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(ch int32) {
			defer wg.Done()
			_, _ = sender.WriteToUDP([]byte(`{"type":"subscribe"}`), raddr)
			_ = srv.BroadcastNewChapter("5", ch)
		}(int32(i + 1))
	}
	wg.Wait()

	_ = goodConn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
	buf := make([]byte, 1024)
	if n, _, err := goodConn.ReadFromUDP(buf); err != nil || n == 0 {
		t.Fatalf("expected healthy receiver to still receive datagrams, err=%v", err)
	}
}
