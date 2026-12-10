package ws

import (
	"testing"
	"time"
)

func newRunningHub(t *testing.T) *Server {
	t.Helper()
	hub := NewHub()
	hub.Start()
	t.Cleanup(hub.Stop)
	return hub
}

func receive(t *testing.T, c *Client, want string) {
	t.Helper()
	select {
	case got := <-c.Send:
		if string(got) != want {
			t.Fatalf("user %d got %q, want %q", c.UserID, got, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("user %d did not receive %q", c.UserID, want)
	}
}

func expectNothing(t *testing.T, c *Client) {
	t.Helper()
	select {
	case got := <-c.Send:
		t.Fatalf("user %d must not receive anything, got %q", c.UserID, got)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestJoinPlacesClientsInRooms(t *testing.T) {
	hub := newRunningHub(t)

	a := NewClient(1, "alice")
	b := NewClient(2, "bob")
	c := NewClient(3, "carol")

	if err := hub.Join(a, "general"); err != nil {
		t.Fatalf("join alice: %v", err)
	}
	if err := hub.Join(b, "general"); err != nil {
		t.Fatalf("join bob: %v", err)
	}
	if err := hub.Join(c, "releases"); err != nil {
		t.Fatalf("join carol: %v", err)
	}

	if got := hub.RoomCount("general"); got != 2 {
		t.Fatalf("general members = %d, want 2", got)
	}
	if got := hub.RoomCount("releases"); got != 1 {
		t.Fatalf("releases members = %d, want 1", got)
	}
	if got := hub.ClientCount(); got != 3 {
		t.Fatalf("clients = %d, want 3", got)
	}
	if a.Room != "general" || c.Room != "releases" {
		t.Fatalf("room field not set: alice=%q carol=%q", a.Room, c.Room)
	}
}

func TestBroadcastStaysInsideOneRoom(t *testing.T) {
	hub := newRunningHub(t)

	a := NewClient(1, "alice")
	b := NewClient(2, "bob")
	c := NewClient(3, "carol")

	for _, c := range []struct {
		client *Client
		room   string
	}{{a, "general"}, {b, "general"}, {c, "releases"}} {
		if err := hub.Join(c.client, c.room); err != nil {
			t.Fatalf("join: %v", err)
		}
	}

	hub.Broadcast("general", []byte(`{"type":"chat","text":"hello"}`))

	receive(t, a, `{"type":"chat","text":"hello"}`)
	receive(t, b, `{"type":"chat","text":"hello"}`)
	expectNothing(t, c)
}

func TestJoinMovesClientToTheNewRoomOnly(t *testing.T) {
	hub := newRunningHub(t)
	a := NewClient(1, "alice")

	if err := hub.Join(a, "general"); err != nil {
		t.Fatalf("join general: %v", err)
	}
	if err := hub.Join(a, "releases"); err != nil {
		t.Fatalf("join releases: %v", err)
	}

	if got := hub.RoomCount("general"); got != 0 {
		t.Fatalf("general members = %d, want 0 after the move", got)
	}
	if got := hub.RoomCount("releases"); got != 1 {
		t.Fatalf("releases members = %d, want 1", got)
	}

	hub.Broadcast("general", []byte(`{"text":"old room"}`))
	expectNothing(t, a)

	hub.Broadcast("releases", []byte(`{"text":"new room"}`))
	receive(t, a, `{"text":"new room"}`)
}

func TestJoinRejectsUnknownRoom(t *testing.T) {
	hub := newRunningHub(t)
	if err := hub.Join(NewClient(1, "alice"), "secret"); err != ErrUnknownRoom {
		t.Fatalf("join unknown room: got %v, want ErrUnknownRoom", err)
	}
	if got := hub.ClientCount(); got != 0 {
		t.Fatalf("clients = %d, want 0", got)
	}
}

func TestLeaveRemovesClientAndEmptiesTheRoom(t *testing.T) {
	hub := newRunningHub(t)
	a := NewClient(1, "alice")

	if err := hub.Join(a, "general"); err != nil {
		t.Fatalf("join: %v", err)
	}
	hub.Leave(a)
	hub.Leave(a) // second call must not panic

	if got := hub.RoomCount("general"); got != 0 {
		t.Fatalf("general members = %d, want 0", got)
	}
	if got := hub.ClientCount(); got != 0 {
		t.Fatalf("clients = %d, want 0", got)
	}

	select {
	case <-a.Done():
	default:
		t.Fatal("left client must be marked done")
	}
}

func TestBroadcastDropsSlowClientAndKeepsTheOthers(t *testing.T) {
	hub := newRunningHub(t)

	slow := NewClient(1, "slow")
	fast := NewClient(2, "fast")
	if err := hub.Join(slow, "general"); err != nil {
		t.Fatalf("join slow: %v", err)
	}
	if err := hub.Join(fast, "general"); err != nil {
		t.Fatalf("join fast: %v", err)
	}

	// Fill the slow queue so the next message cannot be queued.
	for i := 0; i < SendBuffer; i++ {
		if !slow.TrySend([]byte("filler")) {
			t.Fatalf("queue must accept message %d", i)
		}
	}

	hub.Broadcast("general", []byte("last"))

	if got := hub.RoomCount("general"); got != 1 {
		t.Fatalf("general members = %d, want 1 after the drop", got)
	}
	select {
	case <-slow.Done():
	default:
		t.Fatal("slow client must be dropped")
	}
	receive(t, fast, "last")
}

func TestStopDropsEveryClient(t *testing.T) {
	hub := NewHub()
	hub.Start()

	a := NewClient(1, "alice")
	if err := hub.Join(a, "general"); err != nil {
		t.Fatalf("join: %v", err)
	}

	hub.Stop()

	select {
	case <-a.Done():
	default:
		t.Fatal("stop must drop the clients")
	}
	if err := hub.Join(NewClient(2, "bob"), "general"); err != ErrHubClosed {
		t.Fatalf("join after stop: got %v, want ErrHubClosed", err)
	}
}
