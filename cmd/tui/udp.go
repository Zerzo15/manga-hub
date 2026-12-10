package main

import (
	"encoding/json"
	"fmt"
	"net"
	"sync"
	"time"

	"mangahub/internal/udp"
)

// UDPListener subscribes to the UDP alert server and turns datagrams into events.
type UDPListener struct {
	conn      *net.UDPConn
	events    chan udp.ReleaseEvent
	done      chan struct{}
	closeOnce sync.Once
}

// NewUDPListener dials the server, sends the subscribe datagram and starts reading.
func NewUDPListener(serverAddr string) (*UDPListener, error) {
	raddr, err := net.ResolveUDPAddr("udp", serverAddr)
	if err != nil {
		return nil, fmt.Errorf("resolve UDP address: %w", err)
	}

	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return nil, fmt.Errorf("dial UDP server: %w", err)
	}

	l := &UDPListener{
		conn:   conn,
		events: make(chan udp.ReleaseEvent, 16),
		done:   make(chan struct{}),
	}

	if _, err := conn.Write([]byte(`{"type":"subscribe"}`)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("send subscribe: %w", err)
	}

	go l.readLoop()
	return l, nil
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
		_, _ = l.conn.Write([]byte(`{"type":"unsubscribe"}`))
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
