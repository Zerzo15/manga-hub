package tcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"mangahub/internal/auth"
)

const (
	authDeadline = 30 * time.Second
	maxAuthLine  = 4 * 1024

	defaultPingInterval = 30 * time.Second
	defaultIdleTimeout  = 90 * time.Second
)

var (
	ErrServerAlreadyStarted = errors.New("TCP server already started")
	ErrServerClosed         = errors.New("TCP server is closed")
	ErrAuthLineTooLong      = errors.New("TCP authentication line is too long")
	ErrAuthMissingNewLine   = errors.New("TCP authentication message must end with newline")
)

type Client struct {
	conn      net.Conn
	writeMu   sync.Mutex
	sessionID string
}

type Server struct {
	listenAddr   string
	ln           net.Listener
	quitch       chan struct{}
	wg           sync.WaitGroup
	mu           sync.RWMutex
	clients      map[int64]map[*Client]bool //allow one user to have multiple connection
	pendingConns map[net.Conn]struct{}
	jwtService   *auth.JWTService

	pingInterval time.Duration
	idleTimeout  time.Duration

	started     bool
	lifeCycleMu sync.Mutex
	stopOnce    sync.Once
}

type AuthMessage struct {
	Type      string `json:"type"`
	Token     string `json:"token"`
	SessionID string `json:"session_id,omitempty"`
}

type ProgressEvent struct {
	Type           string `json:"type"`
	MangaID        int64  `json:"manga_id"`
	Status         string `json:"status,omitempty"`
	CurrentChapter int    `json:"chapter"`
	Version        int    `json:"version"`
}

// take the port number as the parameter (ex ":9090")
func NewServer(listenAddr string, jwtService *auth.JWTService) *Server {
	return &Server{
		listenAddr:   listenAddr,
		quitch:       make(chan struct{}),
		clients:      map[int64]map[*Client]bool{},
		pendingConns: map[net.Conn]struct{}{},
		jwtService:   jwtService,
		pingInterval: defaultPingInterval,
		idleTimeout:  defaultIdleTimeout,
	}
}

// SetHeartbeat changes the application ping interval and the idle timeout.
// The server pings every interval; a session that sends nothing (not even a pong)
// for idle is closed. Call it before Start.
func (s *Server) SetHeartbeat(ping, idle time.Duration) {
	s.pingInterval = ping
	s.idleTimeout = idle
}

// ClientCount returns the number of live authenticated sessions of a user.
func (s *Server) ClientCount(userID int64) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.clients[userID])
}

func (s *Server) isStopped() bool {
	select {
	case <-s.quitch:
		return true
	default:
		return false
	}
}

func (s *Server) Stop() error {
	s.stopOnce.Do(func() {
		s.started = false
		close(s.quitch)

		s.mu.RLock()
		ln := s.ln
		s.mu.RUnlock()

		if ln != nil {
			_ = ln.Close()
		}

		s.closeAllClient()
	})

	s.wg.Wait()
	return nil
}

func (s *Server) closeAllClient() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.pendingConns))
	for conn := range s.pendingConns {
		conns = append(conns, conn)
		delete(s.pendingConns, conn)
	}
	for userID, clients := range s.clients {
		for client := range clients {
			conns = append(conns, client.conn)
			delete(clients, client)
		}

		delete(s.clients, userID)
	}
	s.mu.Unlock()

	for _, conn := range conns {
		_ = conn.Close()
	}
}

func (s *Server) Start() error {
	s.lifeCycleMu.Lock()

	if s.isStopped() {
		s.lifeCycleMu.Unlock()
		return ErrServerClosed
	}

	if s.started {
		s.lifeCycleMu.Unlock()
		return ErrServerAlreadyStarted
	}

	ln, err := net.Listen("tcp", s.listenAddr)
	if err != nil {
		s.lifeCycleMu.Unlock()
		return err
	}

	s.mu.Lock()
	if s.isStopped() {
		s.mu.Unlock()
		ln.Close()
		return ErrServerClosed
	}
	s.ln = ln
	s.started = true
	s.mu.Unlock()

	s.lifeCycleMu.Unlock()

	fmt.Println("TCP server listening on:", s.listenAddr)
	s.wg.Add(1)
	go s.acceptLoop()

	//wait for the quitch channel
	<-s.quitch

	return nil
}

// handling connection
func (s *Server) acceptLoop() {
	defer s.wg.Done()

	for {
		s.mu.RLock()
		ln := s.ln
		s.mu.RUnlock()

		if ln == nil {
			return
		}

		conn, err := ln.Accept()
		if err != nil {
			if s.isStopped() {
				return
			}
			fmt.Println("accept error:", err)
			continue
		}

		fmt.Println("new connection to the server:", conn.RemoteAddr())

		s.wg.Add(1)
		go s.readLoop(conn)
	}
}

func (s *Server) trackPendingConn(conn net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.isStopped() {
		return false
	}
	s.pendingConns[conn] = struct{}{}
	return true
}

func (s *Server) untrackPendingConn(conn net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pendingConns, conn)
}

func (s *Server) addClient(userID int64, client *Client) bool {
	s.mu.Lock() //prevent goroutine to modify shared data at the same time
	//useful when multiple user is trying to access
	defer s.mu.Unlock()

	delete(s.pendingConns, client.conn)
	if s.isStopped() {
		return false
	}

	if s.clients[userID] == nil {
		s.clients[userID] = make(map[*Client]bool)
	}
	s.clients[userID][client] = true
	return true
}

func (s *Server) removeClient(userID int64, client *Client) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if conns, ok := s.clients[userID]; ok {
		delete(conns, client)
		if len(conns) == 0 {
			delete(s.clients, userID)
		}
	}
}

func (s *Server) readBoundedLine(r *bufio.Reader, max int) ([]byte, error) {
	var line []byte

	for {
		part, err := r.ReadSlice('\n')
		line = append(line, part...)

		if len(line) > max {
			return nil, ErrAuthLineTooLong
		}

		if err == nil {
			return line, nil
		}

		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}

		if errors.Is(err, io.EOF) {
			return nil, ErrAuthMissingNewLine
		}

		return nil, err
	}
}

func (s *Server) readLoop(conn net.Conn) {
	defer s.wg.Done()

	client := &Client{
		conn: conn,
	}

	defer conn.Close()

	if !s.trackPendingConn(conn) {
		return
	}
	defer s.untrackPendingConn(conn)

	reader := bufio.NewReaderSize(conn, maxAuthLine)

	// Give the client 30 seconds to send the authentication message.
	if err := conn.SetReadDeadline(time.Now().Add(authDeadline)); err != nil {
		return
	}

	line, err := s.readBoundedLine(reader, maxAuthLine)
	if err != nil {
		_ = client.WriteMessage([]byte(`{"type":"error","message":"invalid authentication framing"}` + "\n"))
		return
	}

	var auth AuthMessage
	if err := json.Unmarshal(line, &auth); err != nil || auth.Type != "auth" {
		_ = client.WriteMessage([]byte(`{"type":"error","message":"required auth"}` + "\n"))
		return
	}

	userID, err := s.validateJWT(auth.Token)
	if err != nil {
		_ = client.WriteMessage([]byte(`{"type":"error","message":"invalid token"}` + "\n"))
		return
	}

	//authentication is sucess
	//TCP keepalive lets the OS detect half-open peers
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
	}
	//remove the previous timer so the connection stay open
	if err := conn.SetReadDeadline(time.Time{}); err != nil {
		return
	}

	client.sessionID = auth.SessionID

	if !s.addClient(userID, client) {
		return
	}
	defer s.removeClient(userID, client)

	if err := client.WriteMessage([]byte(`{"type":"auth_ok"}` + "\n")); err != nil {
		return
	}

	pingDone := make(chan struct{})
	defer close(pingDone)
	go s.pingLoop(client, pingDone)

	for {
		// Any received line (e.g. a pong) proves the peer is alive and renews the deadline.
		_ = conn.SetReadDeadline(time.Now().Add(s.idleTimeout))
		_, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
	}
}

// pingLoop sends an application-level ping so idle-but-dead peers are noticed.
func (s *Server) pingLoop(client *Client, done <-chan struct{}) {
	ticker := time.NewTicker(s.pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-s.quitch:
			return
		case <-ticker.C:
			if err := client.WriteMessage([]byte(`{"type":"ping"}` + "\n")); err != nil {
				_ = client.conn.Close()
				return
			}
		}
	}
}

// guarantee one go routine write to one connection at a time
func (c *Client) WriteMessage(payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if err := c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}

	_, err := c.conn.Write(payload)
	return err
}

func (s *Server) BroadcastProgress(userID, mangaID int64, chap, version int, excludeSessionID string) {
	payload, err := json.Marshal(ProgressEvent{
		Type:           "progress_updated",
		MangaID:        mangaID,
		CurrentChapter: chap,
		Version:        version,
	})
	if err != nil {
		return
	}

	payload = append(payload, '\n')

	s.mu.RLock()

	userClients, ok := s.clients[userID]
	if !ok {
		s.mu.RUnlock()
		return
	}
	clients := make([]*Client, 0, len(userClients))

	for client := range userClients {
		if excludeSessionID != "" && client.sessionID == excludeSessionID {
			continue
		}
		clients = append(clients, client)
	}

	s.mu.RUnlock()

	for _, client := range clients {
		if err := client.WriteMessage(payload); err != nil {
			_ = client.conn.Close()
			s.removeClient(userID, client)
		}
	}
}

func (s *Server) validateJWT(tokenString string) (int64, error) {
	claims, err := s.jwtService.ValidateToken(tokenString)
	if err != nil {
		return 0, err
	}
	return claims.UserID, nil
}
