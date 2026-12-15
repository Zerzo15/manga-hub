package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/gorilla/websocket"
	"github.com/rivo/tview"
)

var wsChatRooms = []string{"general", "releases", "offtopic"}

type wsChatOutbound struct {
	Type string `json:"type"`
	Room string `json:"room,omitempty"`
	Text string `json:"text"`
}

type wsChatInbound struct {
	Type    string `json:"type"`
	Room    string `json:"room,omitempty"`
	User    string `json:"user,omitempty"`
	Text    string `json:"text,omitempty"`
	Message string `json:"message,omitempty"`
	TS      string `json:"ts,omitempty"`
}

// WSChatClient manages a single WebSocket discussion room connection.
type WSChatClient struct {
	conn      *websocket.Conn
	events    chan wsChatInbound
	done      chan struct{}
	writeMu   sync.Mutex
	closeOnce sync.Once
}

// buildWSURL constructs the WebSocket endpoint URL from backendURL or an explicit override.
func buildWSURL(backendURL, wsOverride, token, room string) (string, error) {
	rawBase := strings.TrimSpace(wsOverride)
	if rawBase == "" {
		rawBase = strings.TrimSpace(backendURL)
	}
	if rawBase == "" {
		return "", errors.New("backend URL is required")
	}

	u, err := url.Parse(rawBase)
	if err != nil {
		return "", fmt.Errorf("parse websocket URL: %w", err)
	}

	switch strings.ToLower(u.Scheme) {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}

	if wsOverride == "" || u.Path == "" || u.Path == "/" {
		u.Path = strings.TrimRight(u.Path, "/") + "/ws"
	}

	q := u.Query()
	if strings.TrimSpace(token) != "" {
		q.Set("token", strings.TrimSpace(token))
	}
	if strings.TrimSpace(room) != "" {
		q.Set("room", strings.TrimSpace(room))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// DialWSChat connects to the WebSocket server and starts the background reader.
func DialWSChat(wsURL string) (*WSChatClient, error) {
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, resp, err := dialer.Dial(wsURL, nil)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("websocket dial failed (HTTP %d): %w", resp.StatusCode, err)
		}
		return nil, fmt.Errorf("websocket dial failed: %w", err)
	}

	c := &WSChatClient{
		conn:   conn,
		events: make(chan wsChatInbound, 32),
		done:   make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// Events returns the stream of inbound WebSocket frames.
func (c *WSChatClient) Events() <-chan wsChatInbound {
	return c.events
}

// Done is closed when the WebSocket connection stops.
func (c *WSChatClient) Done() <-chan struct{} {
	return c.done
}

// SendChat sends a chat message to the active room.
func (c *WSChatClient) SendChat(room, text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return errors.New("message text is required")
	}

	select {
	case <-c.done:
		return errors.New("websocket is disconnected")
	default:
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if err := c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	return c.conn.WriteJSON(wsChatOutbound{
		Type: "chat",
		Room: room,
		Text: trimmed,
	})
}

// Close terminates the WebSocket connection cleanly.
func (c *WSChatClient) Close() error {
	var closeErr error
	c.closeOnce.Do(func() {
		close(c.done)
		c.writeMu.Lock()
		_ = c.conn.SetWriteDeadline(time.Now().Add(time.Second))
		_ = c.conn.WriteMessage(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		)
		c.writeMu.Unlock()
		closeErr = c.conn.Close()
	})
	return closeErr
}

func (c *WSChatClient) readLoop() {
	defer close(c.events)
	defer func() { _ = c.Close() }()

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			return
		}

		var ev wsChatInbound
		if err := json.Unmarshal(raw, &ev); err != nil {
			continue
		}

		select {
		case c.events <- ev:
		case <-c.done:
			return
		}
	}
}

func (ui *TUI) buildChatScreen() tview.Primitive {
	ui.chatView.SetBorder(true).SetTitle(" Discussion - Disconnected ")
	ui.chatView.SetText("\n Select a room and press Join, or switch to Chat [3] to connect.")

	selectedRoom := wsChatRooms[0]
	roomForm := tview.NewForm().
		SetHorizontal(true).
		AddDropDown("Room", wsChatRooms, 0, func(option string, _ int) {
			selectedRoom = option
		}).
		AddButton("Join / Switch", func() {
			ui.chatMu.Lock()
			ui.wsManualDisconnect = false
			ui.chatMu.Unlock()
			room := selectedRoom
			go ui.connectWSChat(room)
		}).
		AddButton("Disconnect", func() {
			ui.chatMu.Lock()
			ui.wsManualDisconnect = true
			ui.chatMu.Unlock()
			hadClient, room := ui.closeWSChatClient()
			if !hadClient {
				ui.setStatusDirect("[yellow]Already disconnected from chat")
				return
			}
			if room != "" {
				ui.chatView.SetTitle(fmt.Sprintf(" Discussion #%s - Disconnected ", room))
			} else {
				ui.chatView.SetTitle(" Discussion - Disconnected ")
			}
			ui.renderStatusText()
			ui.appendChatLineDirect("[yellow]* Disconnected from discussion room (press Join / Switch to reconnect)[-]")
			ui.setStatusDirect("[yellow]Disconnected from chat")
		})
	roomForm.SetBorder(true).SetTitle(" Discussion Room (F2 switches focus) ")

	var msgText string
	msgInput := tview.NewInputField().
		SetLabel("Message ").
		SetFieldWidth(48).
		SetChangedFunc(func(t string) {
			msgText = t
		})

	sendMsg := func() {
		text := strings.TrimSpace(msgText)
		if text == "" {
			return
		}
		ui.chatMu.Lock()
		client := ui.chatClient
		room := ui.wsRoom
		ui.chatMu.Unlock()

		if client == nil {
			ui.setStatusDirect("[red]Not connected to a chat room — press Join first")
			return
		}
		msgInput.SetText("")
		msgText = ""
		go func() {
			if err := client.SendChat(room, text); err != nil {
				ui.setStatus("[red]Chat send failed: " + err.Error())
			}
		}()
	}

	// The form overwrites SetDoneFunc, so Enter is caught here instead.
	msgInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEnter {
			sendMsg()
			return nil
		}
		return event
	})
	ui.chatInput = msgInput

	msgForm := tview.NewForm().
		SetHorizontal(true).
		AddFormItem(msgInput).
		AddButton("Send", sendMsg)
	msgForm.SetBorder(true)

	chatLayout := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(roomForm, 5, 0, false).
		AddItem(ui.chatView, 0, 1, false).
		AddItem(msgForm, 5, 0, true)

	focusOrder := []tview.Primitive{msgForm, roomForm, ui.chatView}
	chatLayout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyF2 {
			nextIdx := 0
			for i, p := range focusOrder {
				if p.HasFocus() {
					nextIdx = (i + 1) % len(focusOrder)
					break
				}
			}
			ui.app.SetFocus(focusOrder[nextIdx])
			return nil
		}
		return event
	})

	return chatLayout
}

// focusChatInput gives the keyboard to the message field.
func (ui *TUI) focusChatInput() {
	if ui.chatInput != nil {
		ui.app.SetFocus(ui.chatInput)
	}
}

func (ui *TUI) ensureWSChatConnected() {
	ui.chatMu.Lock()
	alreadyConnected := ui.chatClient != nil
	manualDisconnect := ui.wsManualDisconnect
	room := ui.wsRoom
	ui.chatMu.Unlock()
	if alreadyConnected || manualDisconnect {
		return
	}
	if room == "" {
		room = wsChatRooms[0]
	}
	go ui.connectWSChat(room)
}

func (ui *TUI) connectWSChat(room string) {
	if room == "" {
		room = wsChatRooms[0]
	}
	ui.stopWSChat()

	wsTarget, err := buildWSURL(ui.client.BaseURL, ui.wsURL, ui.client.Token, room)
	if err != nil {
		ui.setStatus("[red]WebSocket URL error: " + err.Error())
		return
	}

	ui.setStatus(fmt.Sprintf("[yellow]Connecting to room #%s...", room))
	client, err := DialWSChat(wsTarget)
	if err != nil {
		ui.setStatus("[red]Chat connect failed: " + err.Error())
		ui.appendChatLine(fmt.Sprintf("[red]Connection error: %s[-]", tview.Escape(err.Error())))
		return
	}

	ui.chatMu.Lock()
	ui.chatClient = client
	ui.wsRoom = room
	ui.wsConnected = true
	ui.chatMu.Unlock()

	ui.queueUpdateDraw(func() {
		ui.chatView.SetTitle(fmt.Sprintf(" Discussion #%s - Connected ", room))
		ui.renderStatusText()
		ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Connected to chat room #%s", room))
	})

	for ev := range client.Events() {
		switch ev.Type {
		case "welcome":
			ui.appendChatLine(fmt.Sprintf("[green]* Joined #%s as %s[-]", tview.Escape(ev.Room), tview.Escape(ev.User)))
		case "chat":
			ts := formatChatTimestamp(ev.TS)
			ui.appendChatLine(fmt.Sprintf("[gray]%s[-] [yellow]%s[-]: %s", ts, tview.Escape(ev.User), tview.Escape(ev.Text)))
		case "error":
			ui.appendChatLine(fmt.Sprintf("[red]! %s[-]", tview.Escape(ev.Message)))
		}
	}

	ui.chatMu.Lock()
	isCurrent := ui.chatClient == client
	if isCurrent {
		ui.chatClient = nil
		ui.wsConnected = false
	}
	ui.chatMu.Unlock()

	if isCurrent {
		ui.queueUpdateDraw(func() {
			ui.chatView.SetTitle(fmt.Sprintf(" Discussion #%s - Disconnected ", room))
			ui.renderStatusText()
			ui.mainStatusBar.SetText(fmt.Sprintf(" [yellow]Disconnected from chat room #%s", room))
		})
		ui.appendChatLine(fmt.Sprintf("[yellow]* Disconnected from #%s[-]", tview.Escape(room)))
	}
}

func (ui *TUI) closeWSChatClient() (bool, string) {
	ui.chatMu.Lock()
	client := ui.chatClient
	room := ui.wsRoom
	ui.chatClient = nil
	ui.wsConnected = false
	ui.chatMu.Unlock()

	if client == nil {
		return false, room
	}
	_ = client.Close()
	return true, room
}

func (ui *TUI) stopWSChat() {
	hadClient, room := ui.closeWSChatClient()
	if hadClient {
		ui.queueUpdateDraw(func() {
			if room != "" {
				ui.chatView.SetTitle(fmt.Sprintf(" Discussion #%s - Disconnected ", room))
			} else {
				ui.chatView.SetTitle(" Discussion - Disconnected ")
			}
			ui.renderStatusText()
		})
	}
}

func (ui *TUI) appendChatLineDirect(line string) {
	ui.chatLines = append(ui.chatLines, line)
	if len(ui.chatLines) > 200 {
		ui.chatLines = ui.chatLines[len(ui.chatLines)-200:]
	}
	ui.chatView.SetText(strings.Join(ui.chatLines, "\n"))
	ui.chatView.ScrollToEnd()
}

func (ui *TUI) appendChatLine(line string) {
	ui.queueUpdateDraw(func() {
		ui.appendChatLineDirect(line)
	})
}

func formatChatTimestamp(raw string) string {
	if raw == "" {
		return time.Now().Format("15:04:05")
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	return parsed.Local().Format("15:04:05")
}
