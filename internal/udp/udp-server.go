package udp

import (
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"
)

var (
	// ErrAlreadyStarted is returned when Start is called on a running server.
	ErrAlreadyStarted = errors.New("UDP server is already started")
	// ErrServerStopped is returned when Start is called after Stop.
	ErrServerStopped = errors.New("UDP server is stopped")
	// ErrNotRunning is returned when a broadcast is sent before Start or after Stop.
	ErrNotRunning = errors.New("UDP server is not running")
)

type ReleaseEvent struct {
	Type    string `json:"type"`
	MangaID string `json:"manga_id"`
	Chapter int32  `json:"chapter"`
}

type controlMessage struct {
	Type  string `json:"type"`
	Token string `json:"token,omitempty"`
}

// Authenticator reports whether a subscribe token belongs to a logged-in user.
type Authenticator func(token string) bool

type Server struct {
	listenAddr  string
	mu          sync.RWMutex
	conn        *net.UDPConn
	subscribers map[string]*net.UDPAddr
	authn       Authenticator
	started     bool
	stopped     bool
	quitch      chan struct{}
	stopOnce    sync.Once
	wg          sync.WaitGroup
}

func NewServer(listenAddr string) *Server {
	return &Server{
		listenAddr:  listenAddr,
		subscribers: make(map[string]*net.UDPAddr),
		quitch:      make(chan struct{}),
	}
}

func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.conn != nil {
		return s.conn.LocalAddr().String()
	}
	return s.listenAddr
}

// SetAuthenticator makes subscribe datagrams require a valid token.
// When it is nil, anyone may subscribe (used by unit tests).
func (s *Server) SetAuthenticator(a Authenticator) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.authn = a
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
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return ErrServerStopped
	}
	if s.started && s.conn != nil {
		s.mu.Unlock()
		return ErrAlreadyStarted
	}

	udpAddr, err := net.ResolveUDPAddr("udp", s.listenAddr)
	if err != nil {
		s.mu.Unlock()
		return err
	}

	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		s.mu.Unlock()
		return err
	}

	s.conn = conn
	s.started = true
	s.wg.Add(1)
	s.mu.Unlock()

	go s.readLoop(conn)
	return nil
}

func (s *Server) Stop() error {
	var closeErr error
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.stopped = true
		conn := s.conn
		close(s.quitch)
		s.mu.Unlock()

		if conn != nil {
			closeErr = conn.Close()
		}
		s.wg.Wait()
	})
	return closeErr
}

func (s *Server) readLoop(conn *net.UDPConn) {
	defer s.wg.Done()
	buf := make([]byte, 2048)

	for {
		_ = conn.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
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

		if n <= 0 || remoteAddr == nil {
			continue
		}

		var msg controlMessage
		if err := json.Unmarshal(buf[:n], &msg); err != nil {
			// Ignore malformed datagrams safely
			continue
		}

		switch msg.Type {
		case "subscribe":
			s.mu.RLock()
			authn := s.authn
			s.mu.RUnlock()
			if authn != nil && !authn(msg.Token) {
				// A failed (e.g. expired) subscribe also drops any older registration.
				s.Unsubscribe(remoteAddr)
				continue
			}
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
	started := s.started && !s.stopped
	targets := make([]*net.UDPAddr, 0, len(s.subscribers))
	for _, addr := range s.subscribers {
		cp := *addr
		targets = append(targets, &cp)
	}
	s.mu.RUnlock()

	if !started || conn == nil {
		return ErrNotRunning
	}

	for _, addr := range targets {
		_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
		if _, err := conn.WriteToUDP(payload, addr); err != nil {
			s.Unsubscribe(addr)
		}
	}
	return nil
}
