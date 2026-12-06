package udp

import (
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"
)

type ReleaseEvent struct {
	Type    string `json:"type"`
	MangaID string `json:"manga_id"`
	Chapter int32  `json:"chapter"`
}

type controlMessage struct {
	Type string `json:"type"` // e.g., "subscribe" or "unsubscribe"
}

type Server struct {
	listenAddr  string
	conn        *net.UDPConn
	mu          sync.RWMutex
	subscribers map[string]*net.UDPAddr
	quitch      chan struct{}
	wg          sync.WaitGroup
}

func NewServer(listenAddr string) *Server {
	return &Server{
		listenAddr:  listenAddr,
		subscribers: make(map[string]*net.UDPAddr),
		quitch:      make(chan struct{}),
	}
}

func (s *Server) Subscribe(addr *net.UDPAddr) {
	if addr == nil {
		return
	}
	copyAddr := *addr
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subscribers[copyAddr.String()] = &copyAddr
}

func (s *Server) Unsubscribe(addr *net.UDPAddr) {
	if addr == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.subscribers, addr.String())
}

func (s *Server) SubscriberCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.subscribers)
}

func (s *Server) Start() error {
	udpAddr, err := net.ResolveUDPAddr("udp", s.listenAddr)
	if err != nil {
		return err
	}

	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.conn = conn
	s.mu.Unlock()

	s.wg.Add(1)
	go s.readLoop(conn)
	return nil
}

func (s *Server) Stop() error {
	select {
	case <-s.quitch:
	default:
		close(s.quitch)
	}

	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()

	if conn != nil {
		_ = conn.Close()
	}
	s.wg.Wait()
	return nil
}

func (s *Server) readLoop(conn *net.UDPConn) {
	defer s.wg.Done()
	buf := make([]byte, 2048)

	for {
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, remoteAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-s.quitch:
				return
			default:
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}

		var msg controlMessage
		if err := json.Unmarshal(buf[:n], &msg); err != nil {
			continue
		}

		switch msg.Type {
		case "subscribe":
			s.Subscribe(remoteAddr)
		case "unsubscribe":
			s.Unsubscribe(remoteAddr)
		}
	}
}

func (s *Server) BroadcastNewChapter(mangaID string, chapter int32) error {
	payload, err := json.Marshal(ReleaseEvent{
		Type:    "new_chapter",
		MangaID: mangaID,
		Chapter: chapter,
	})
	if err != nil {
		return err
	}

	s.mu.RLock()
	conn := s.conn
	targets := make([]*net.UDPAddr, 0, len(s.subscribers))
	for _, addr := range s.subscribers {
		cp := *addr
		targets = append(targets, &cp)
	}
	s.mu.RUnlock()

	if conn == nil {
		return fmt.Errorf("UDP server is not started")
	}

	for _, addr := range targets {
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.WriteToUDP(payload, addr); err != nil {
			// Unreachable/closed receiver: log/skip without crashing and prune stale target
			s.Unsubscribe(addr)
		}
	}
	return nil
}
