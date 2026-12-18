package main

import (
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"

	"mangahub/internal/udp"
)

const defaultUDPResubscribeInterval = 30 * time.Second

// UDPListener subscribes to the UDP alert server and turns datagrams into events.
type UDPListener struct {
	conn                *net.UDPConn
	events              chan udp.ReleaseEvent
	done                chan struct{}
	resubscribeInterval time.Duration
	subscribeMsg        string
	writeMu             sync.Mutex
	closeOnce           sync.Once
}

// NewUDPListener dials the server, sends the subscribe datagram and starts reading.
func NewUDPListener(serverAddr string) (*UDPListener, error) {
	return NewUDPListenerWithInterval(serverAddr, defaultUDPResubscribeInterval)
}

// NewUDPListenerAuth is like NewUDPListener but sends the JWT with every subscribe datagram.
func NewUDPListenerAuth(serverAddr, token string) (*UDPListener, error) {
	return newUDPListener(serverAddr, token, defaultUDPResubscribeInterval)
}

// NewUDPListenerWithInterval dials the server and re-subscribes on the given interval.
func NewUDPListenerWithInterval(serverAddr string, interval time.Duration) (*UDPListener, error) {
	return newUDPListener(serverAddr, "", interval)
}

func newUDPListener(serverAddr, token string, interval time.Duration) (*UDPListener, error) {
	if interval <= 0 {
		interval = defaultUDPResubscribeInterval
	}

	raddr, err := net.ResolveUDPAddr("udp", serverAddr)
	if err != nil {
		return nil, fmt.Errorf("resolve UDP address: %w", err)
	}

	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return nil, fmt.Errorf("dial UDP server: %w", err)
	}

	l := &UDPListener{
		conn:                conn,
		events:              make(chan udp.ReleaseEvent, 16),
		done:                make(chan struct{}),
		resubscribeInterval: interval,
		subscribeMsg:        `{"type":"subscribe"}`,
	}
	if token != "" {
		if b, err := json.Marshal(map[string]string{"type": "subscribe", "token": token}); err == nil {
			l.subscribeMsg = string(b)
		}
	}

	if err := l.sendControl(l.subscribeMsg); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("send subscribe: %w", err)
	}

	go l.readLoop()
	go l.resubscribeLoop()
	return l, nil
}

func (l *UDPListener) sendControl(payload string) error {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()
	_ = l.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, err := l.conn.Write([]byte(payload))
	return err
}

func (l *UDPListener) resubscribeLoop() {
	ticker := time.NewTicker(l.resubscribeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
			if err := l.sendControl(l.subscribeMsg); err != nil {
				select {
				case <-l.done:
					return
				default:
				}
			}
		}
	}
}

// Events returns the channel of chapter release alerts.
func (l *UDPListener) Events() <-chan udp.ReleaseEvent {
	return l.events
}

// Close sends unsubscribe and stops the reader.
func (l *UDPListener) Close() error {
	var closeErr error
	l.closeOnce.Do(func() {
		close(l.done)
		_ = l.sendControl(`{"type":"unsubscribe"}`)
		closeErr = l.conn.Close()
	})
	return closeErr
}

func (l *UDPListener) readLoop() {
	defer close(l.events)
	buf := make([]byte, 2048)

	for {
		select {
		case <-l.done:
			return
		default:
		}

		_ = l.conn.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, err := l.conn.Read(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return
		}
		if n == 0 {
			continue
		}

		var ev udp.ReleaseEvent
		if err := json.Unmarshal(buf[:n], &ev); err != nil {
			continue
		}
		if ev.Type != "new_chapter" {
			continue
		}

		select {
		case l.events <- ev:
		case <-l.done:
			return
		}
	}
}
