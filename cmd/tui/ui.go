package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"mangahub/internal/models"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

var libraryStatusOptions = []string{"reading", "plan-to-read", "completed", "dropped"}

type TUI struct {
	app            *tview.Application
	client         *APIClient
	tcpAddr        string
	udpAddr        string
	wsURL          string
	udpListener    *UDPListener
	udpMu          sync.Mutex
	udpSubscribed  bool
	udpSubscribing bool
	udpGen         uint64
	tcpConn        net.Conn
	tcpMu          sync.Mutex
	tcpGen         uint64
	chatClient     *WSChatClient
	chatInput      *tview.InputField
	chatMu         sync.Mutex
	chatView       *tview.TextView
	chatLines      []string
	wsConnected    bool
	wsRoom         string
	alertsView     *tview.TextView
	alertsControls *tview.Form
	alertLines     []string
	rootPages      *tview.Pages
	contentPages   *tview.Pages
	authStatusBar  *tview.TextView
	mainStatusBar  *tview.TextView
	navBar         *tview.TextView
	libraryTable   *tview.Table
	catalogTable   *tview.Table
	catalogDetail  *tview.TextView
	statusView     *tview.TextView
	catalogItems   []models.Manga
	selectedManga  *models.Manga
	catalogQuery   string
	username       string
	tcpConnected   bool
}

func NewTUI(client *APIClient, tcpAddr, udpAddr, wsURL string) *TUI {
	ui := &TUI{
		app:           tview.NewApplication(),
		client:        client,
		tcpAddr:       tcpAddr,
		udpAddr:       udpAddr,
		wsURL:         wsURL,
		rootPages:     tview.NewPages(),
		contentPages:  tview.NewPages(),
		authStatusBar: tview.NewTextView().SetDynamicColors(true),
		mainStatusBar: tview.NewTextView().SetDynamicColors(true),
		navBar:        tview.NewTextView().SetDynamicColors(true),
		libraryTable:  tview.NewTable().SetBorders(true).SetSelectable(true, false),
		catalogTable:  tview.NewTable().SetBorders(true).SetSelectable(true, false),
		catalogDetail: tview.NewTextView().SetDynamicColors(true).SetWordWrap(true),
		chatView:      tview.NewTextView().SetDynamicColors(true).SetScrollable(true).SetWordWrap(true),
		statusView:    tview.NewTextView().SetDynamicColors(true),
	}
	ui.setupUI()
	return ui
}

func (ui *TUI) Run() error {
	defer ui.stopTCPSync()
	defer ui.stopWSChat()
	defer ui.stopUDPNotify()
	return ui.app.SetRoot(ui.rootPages, true).EnableMouse(true).Run()
}

func (ui *TUI) setStatus(msg string) {
	ui.app.QueueUpdateDraw(func() {
		ui.mainStatusBar.SetText(" " + msg)
	})
}

func (ui *TUI) setAuthStatus(msg string) {
	ui.app.QueueUpdateDraw(func() {
		ui.authStatusBar.SetText(" " + msg)
	})
}

func (ui *TUI) setupUI() {
	ui.authStatusBar.SetText(" Welcome to MangaHub - Please log in or register")
	ui.mainStatusBar.SetText(" Not connected")

	var usernameInput, passwordInput string
	authForm := tview.NewForm().
		AddInputField("Username", "", 24, nil, func(t string) { usernameInput = strings.TrimSpace(t) }).
		AddPasswordField("Password", "", 24, '*', func(t string) { passwordInput = t }).
		AddButton("Login", func() {
			if usernameInput == "" || passwordInput == "" {
				ui.authStatusBar.SetText(" [red]Username and password are required")
				return
			}
			ui.authStatusBar.SetText(" [yellow]Logging in...")
			go func(u, p string) {
				if err := ui.client.Login(u, p); err != nil {
					ui.setAuthStatus("[red]Login failed: " + err.Error())
					return
				}
				ui.onAuthSuccess(u)
			}(usernameInput, passwordInput)
		}).
		AddButton("Register", func() {
			if usernameInput == "" || passwordInput == "" {
				ui.authStatusBar.SetText(" [red]Username and password are required")
				return
			}
			ui.authStatusBar.SetText(" [yellow]Registering...")
			go func(u, p string) {
				if err := ui.client.Register(u, p); err != nil {
					ui.setAuthStatus("[red]Register failed: " + err.Error())
					return
				}
				ui.onAuthSuccess(u)
			}(usernameInput, passwordInput)
		}).
		AddButton("Quit", func() { ui.app.Stop() })
	authForm.SetBorder(true).SetTitle(" MangaHub Authentication ")

	authContainer := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(authForm, 0, 1, true).
		AddItem(ui.authStatusBar, 1, 0, false)

	ui.navBar.SetText(" [yellow][1][-] My Library  [yellow][2][-] Catalog  [yellow][3][-] Chat  [yellow][4][-] Alerts  [yellow][5][-] Status  [yellow][q][-] Quit")
	ui.navBar.SetBorder(true).SetTitle(" MangaHub ")

	ui.contentPages.AddPage("library", ui.buildLibraryScreen(), true, true)
	ui.contentPages.AddPage("catalog", ui.buildCatalogScreen(), true, false)
	ui.contentPages.AddPage("chat", ui.buildChatScreen(), true, false)
	ui.contentPages.AddPage("notifications", ui.buildNotificationsScreen(), true, false)
	ui.contentPages.AddPage("status", ui.buildStatusScreen(), true, false)

	mainLayout := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(ui.navBar, 3, 0, false).
		AddItem(ui.contentPages, 0, 1, true).
		AddItem(ui.mainStatusBar, 1, 0, false)

	mainLayout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if _, isInput := ui.app.GetFocus().(*tview.InputField); isInput {
			return event
		}
		switch event.Rune() {
		case '1':
			ui.contentPages.SwitchToPage("library")
			ui.app.SetFocus(ui.libraryTable)
			go ui.refreshLibrary()
		case '2':
			ui.contentPages.SwitchToPage("catalog")
			ui.app.SetFocus(ui.catalogTable)
			go ui.refreshCatalog(ui.catalogQuery)
		case '3':
			ui.contentPages.SwitchToPage("chat")
			ui.focusChatInput()
			ui.ensureWSChatConnected()
		case '4':
			ui.contentPages.SwitchToPage("notifications")
			ui.app.SetFocus(ui.alertsControls)
		case '5':
			ui.contentPages.SwitchToPage("status")
			ui.app.SetFocus(ui.statusView)
		case 'q', 'Q':
			ui.app.Stop()
		}
		return event
	})

	ui.rootPages.AddPage("auth", authContainer, true, true)
	ui.rootPages.AddPage("main", mainLayout, true, false)
}

func (ui *TUI) onAuthSuccess(username string) {
	ui.username = username
	ui.app.QueueUpdateDraw(func() {
		ui.rootPages.SwitchToPage("main")
		ui.renderStatusText()
		ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Logged in as %s", username))
	})
	go ui.refreshLibrary()
	go ui.startTCPSync()
	go ui.startUDPNotify()
}

func (ui *TUI) buildLibraryScreen() tview.Primitive {
	ui.libraryTable.SetBorder(true).SetTitle(" My Library ")
	ui.renderLibraryHeaders()

	var mangaIDStr, statusStr, chapStr string
	statusStr = libraryStatusOptions[0]

	actionForm := tview.NewForm().
		AddInputField("Manga ID", "", 12, nil, func(t string) { mangaIDStr = strings.TrimSpace(t) }).
		AddDropDown("Status", libraryStatusOptions, 0, func(option string, _ int) { statusStr = option }).
		AddInputField("Chapter", "", 12, nil, func(t string) { chapStr = strings.TrimSpace(t) }).
		AddButton("Add Manga", func() {
			mID, err := strconv.ParseInt(mangaIDStr, 10, 64)
			if err != nil || mID <= 0 {
				ui.mainStatusBar.SetText(" [red]Enter a valid numeric Manga ID")
				return
			}
			go func() {
				if _, err := ui.client.AddToLibrary(mID, statusStr); err != nil {
					ui.setStatus("[red]" + err.Error())
					return
				}
				ui.setStatus(fmt.Sprintf("[green]Added Manga #%d (%s)", mID, statusStr))
				ui.refreshLibrary()
			}()
		}).
		AddButton("Update Chapter", func() {
			mID, err := strconv.ParseInt(mangaIDStr, 10, 64)
			if err != nil || mID <= 0 {
				ui.mainStatusBar.SetText(" [red]Enter a valid numeric Manga ID")
				return
			}
			chap, err := strconv.Atoi(chapStr)
			if err != nil || chap < 0 {
				ui.mainStatusBar.SetText(" [red]Enter a valid non-negative Chapter")
				return
			}
			go func() {
				if _, err := ui.client.UpdateProgress(mID, chap); err != nil {
					ui.setStatus("[red]" + err.Error())
					return
				}
				ui.setStatus(fmt.Sprintf("[green]Updated Manga #%d to Chapter %d", mID, chap))
				ui.refreshLibrary()
			}()
		}).
		AddButton("Delete Manga", func() {
			mID, err := strconv.ParseInt(mangaIDStr, 10, 64)
			if err != nil || mID <= 0 {
				ui.mainStatusBar.SetText(" [red]Enter a valid numeric Manga ID")
				return
			}
			go func() {
				if err := ui.client.DeleteManga(mID); err != nil {
					ui.setStatus("[red]" + err.Error())
					return
				}
				ui.setStatus(fmt.Sprintf("[green]Removed Manga #%d from library", mID))
				ui.refreshLibrary()
			}()
		}).
		AddButton("Refresh", func() { go ui.refreshLibrary() })
	actionForm.SetBorder(true).SetTitle(" Manage Library ")

	return tview.NewFlex().
		AddItem(ui.libraryTable, 0, 2, false).
		AddItem(actionForm, 0, 1, true)
}

func (ui *TUI) buildCatalogScreen() tview.Primitive {
	ui.catalogTable.SetBorder(true).SetTitle(" Manga Catalog ")
	ui.renderCatalogHeaders()

	ui.catalogDetail.SetBorder(true).SetTitle(" Manga Details ")
	ui.catalogDetail.SetText("\n Select a manga to view details.\n\n Tip: Press [yellow]F2[-] to switch focus between Search, Table, and Actions.")

	searchInput := tview.NewInputField().
		SetLabel("Search").
		SetFieldWidth(28).
		SetChangedFunc(func(t string) {
			ui.catalogQuery = strings.TrimSpace(t)
		})

	searchForm := tview.NewForm().
		SetHorizontal(true).
		AddFormItem(searchInput).
		AddButton("Search", func() {
			ui.setStatus("[yellow]Searching catalog...")
			go ui.refreshCatalog(ui.catalogQuery)
		}).
		AddButton("Show All", func() {
			searchInput.SetText("")
			ui.catalogQuery = ""
			ui.setStatus("[yellow]Loading full catalog...")
			go ui.refreshCatalog("")
		})
	searchForm.SetBorder(true).SetTitle(" Search Catalog (Title / Author / Genre) ")

	selectedStatus := libraryStatusOptions[0]
	catalogActionForm := tview.NewForm().
		AddDropDown("Status", libraryStatusOptions, 0, func(option string, _ int) {
			selectedStatus = option
		}).
		AddButton("Add to Library", func() {
			if ui.selectedManga == nil {
				ui.mainStatusBar.SetText(" [red]Select a manga from the catalog first")
				return
			}
			m := *ui.selectedManga
			status := selectedStatus
			go func() {
				if _, err := ui.client.AddToLibrary(m.ID, status); err != nil {
					ui.setStatus("[red]" + err.Error())
					return
				}
				ui.setStatus(fmt.Sprintf("[green]Added \"%s\" (#%d) to library (%s)", m.Title, m.ID, status))
			}()
		}).
		AddButton("Fetch Details", func() {
			if ui.selectedManga == nil {
				ui.mainStatusBar.SetText(" [red]Select a manga from the catalog first")
				return
			}
			id := ui.selectedManga.ID
			go ui.fetchMangaDetails(id)
		}).
		AddButton("Refresh", func() {
			go ui.refreshCatalog(ui.catalogQuery)
		})
	catalogActionForm.SetBorder(true).SetTitle(" Catalog Actions ")

	ui.catalogTable.SetSelectionChangedFunc(func(row, _ int) {
		idx := row - 1
		if idx < 0 || idx >= len(ui.catalogItems) {
			return
		}
		ui.selectedManga = &ui.catalogItems[idx]
		ui.catalogDetail.SetText(formatMangaDetail(ui.catalogItems[idx]))
	})

	ui.catalogTable.SetSelectedFunc(func(row, _ int) {
		idx := row - 1
		if idx < 0 || idx >= len(ui.catalogItems) {
			return
		}
		id := ui.catalogItems[idx].ID
		go ui.fetchMangaDetails(id)
	})

	leftPane := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(searchForm, 5, 0, true).
		AddItem(ui.catalogTable, 0, 1, false)

	rightPane := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(ui.catalogDetail, 0, 1, false).
		AddItem(catalogActionForm, 11, 0, false)

	catalogLayout := tview.NewFlex().
		AddItem(leftPane, 0, 2, true).
		AddItem(rightPane, 0, 1, false)

	focusOrder := []tview.Primitive{searchForm, ui.catalogTable, catalogActionForm}
	catalogLayout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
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

	return catalogLayout
}

func (ui *TUI) renderCatalogHeaders() {
	headers := []string{"ID", "Title", "Author", "Genres", "Status", "Chapters"}
	for col, h := range headers {
		expansion := 1
		if col == 1 {
			expansion = 2
		}
		ui.catalogTable.SetCell(0, col, tview.NewTableCell(h).
			SetTextColor(tcell.ColorYellow).
			SetSelectable(false).
			SetExpansion(expansion))
	}
}

func (ui *TUI) refreshCatalog(query string) {
	items, err := ui.client.SearchManga(query)
	ui.app.QueueUpdateDraw(func() {
		ui.applyCatalogSearchResults(items, err)
	})
}

func (ui *TUI) applyCatalogSearchResults(items []models.Manga, err error) {
	if err != nil {
		ui.mainStatusBar.SetText(" [red]Catalog error: " + err.Error())
		return
	}
	ui.catalogItems = items
	ui.catalogTable.Clear()
	ui.renderCatalogHeaders()

	for row, m := range items {
		values := []string{
			strconv.FormatInt(m.ID, 10),
			m.Title,
			m.Author,
			m.Genres,
			m.Status,
			strconv.Itoa(m.TotalChapters),
		}
		for col, value := range values {
			expansion := 1
			maxWidth := 22
			if col == 0 || col == 4 || col == 5 {
				maxWidth = 12
			}
			if col == 1 {
				expansion = 2
				maxWidth = 32
			}
			ui.catalogTable.SetCell(row+1, col, tview.NewTableCell(tview.Escape(value)).
				SetExpansion(expansion).
				SetMaxWidth(maxWidth))
		}
	}

	if len(items) == 0 {
		ui.selectedManga = nil
		ui.catalogDetail.SetText("\n No manga found matching your query.")
		ui.mainStatusBar.SetText(" [yellow]No catalog results found")
		return
	}

	ui.selectedManga = &ui.catalogItems[0]
	ui.catalogTable.Select(1, 0)
	ui.catalogDetail.SetText(formatMangaDetail(ui.catalogItems[0]))
	ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Loaded %d manga from catalog", len(items)))
}

func (ui *TUI) fetchMangaDetails(id int64) {
	manga, err := ui.client.GetManga(id)
	ui.app.QueueUpdateDraw(func() {
		if err != nil {
			ui.mainStatusBar.SetText(" [red]Catalog detail error: " + err.Error())
			return
		}
		var updated *models.Manga
		for i := range ui.catalogItems {
			if ui.catalogItems[i].ID == manga.ID {
				ui.catalogItems[i] = manga
				updated = &ui.catalogItems[i]
				break
			}
		}
		if updated != nil {
			ui.selectedManga = updated
		} else {
			ui.selectedManga = &manga
		}
		ui.catalogDetail.SetText(formatMangaDetail(manga))
		ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Loaded details for \"%s\" (#%d)", manga.Title, manga.ID))
	})
}

func formatMangaDetail(m models.Manga) string {
	genres := m.Genres
	if genres == "" {
		genres = "-"
	}
	desc := m.Description
	if desc == "" {
		desc = "No description available."
	}
	return fmt.Sprintf(
		"\n [yellow]ID:[-]       %d\n [yellow]Title:[-]    %s\n [yellow]Author:[-]   %s\n [yellow]Genres:[-]   %s\n [yellow]Status:[-]   %s\n [yellow]Chapters:[-] %d\n\n [yellow]Description:[-]\n %s",
		m.ID,
		tview.Escape(m.Title),
		tview.Escape(m.Author),
		tview.Escape(genres),
		tview.Escape(m.Status),
		m.TotalChapters,
		tview.Escape(desc),
	)
}

func (ui *TUI) renderLibraryHeaders() {
	headers := []string{"Manga ID", "Status", "Current Chapter", "Sync Version"}
	for col, h := range headers {
		ui.libraryTable.SetCell(0, col, tview.NewTableCell(h).
			SetTextColor(tcell.ColorYellow).
			SetSelectable(false).
			SetExpansion(1))
	}
}

func (ui *TUI) refreshLibrary() {
	items, err := ui.client.GetLibrary()
	ui.app.QueueUpdateDraw(func() {
		if err != nil {
			ui.mainStatusBar.SetText(" [red]Library error: " + err.Error())
			return
		}
		ui.libraryTable.Clear()
		ui.renderLibraryHeaders()
		for row, item := range items {
			values := []string{
				strconv.FormatInt(item.MangaID, 10),
				item.Status,
				strconv.Itoa(item.CurrentChapter),
				strconv.Itoa(item.Version),
			}
			for col, value := range values {
				ui.libraryTable.SetCell(row+1, col, tview.NewTableCell(value).SetExpansion(1))
			}
		}
	})
}

func (ui *TUI) buildNotificationsScreen() tview.Primitive {
	ui.alertsView = tview.NewTextView().SetDynamicColors(true).SetScrollable(true)
	ui.alertsView.SetBorder(true).SetTitle(" Chapter Alerts - Unsubscribed ")
	ui.alertsView.SetText("\n Waiting for chapter release alerts...")

	ui.alertsControls = tview.NewForm().
		SetHorizontal(true).
		AddButton("Subscribe", func() {
			go ui.startUDPNotify()
		}).
		AddButton("Unsubscribe", func() {
			ui.unsubscribeUDPNotify()
		}).
		AddButton("Clear", func() {
			ui.alertLines = nil
			ui.alertsView.SetText("\n Waiting for chapter release alerts...")
		})
	ui.alertsControls.SetBorder(true).SetTitle(" UDP Alert Controls (F2 switches focus) ")

	layout := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(ui.alertsControls, 5, 0, true).
		AddItem(ui.alertsView, 0, 1, false)

	layout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyF2 {
			if ui.alertsControls.HasFocus() {
				ui.app.SetFocus(ui.alertsView)
			} else {
				ui.app.SetFocus(ui.alertsControls)
			}
			return nil
		}
		return event
	})

	return layout
}

func (ui *TUI) startUDPNotify() {
	ui.udpMu.Lock()
	if ui.udpListener != nil || ui.udpSubscribing {
		ui.udpMu.Unlock()
		ui.setStatus("[green]UDP alerts already subscribed on " + ui.udpAddr)
		return
	}
	ui.udpSubscribing = true
	ui.udpGen++
	gen := ui.udpGen
	ui.udpMu.Unlock()

	listener, err := NewUDPListener(ui.udpAddr)
	if err != nil {
		ui.udpMu.Lock()
		if ui.udpGen == gen {
			ui.udpSubscribing = false
		}
		ui.udpMu.Unlock()
		ui.setStatus("[red]UDP alerts unavailable: " + err.Error())
		return
	}

	ui.udpMu.Lock()
	if ui.udpGen != gen {
		ui.udpSubscribing = false
		ui.udpMu.Unlock()
		_ = listener.Close()
		return
	}
	ui.udpListener = listener
	ui.udpSubscribed = true
	ui.udpSubscribing = false
	ui.udpMu.Unlock()

	ui.app.QueueUpdateDraw(func() {
		ui.udpMu.Lock()
		active := ui.udpGen == gen && ui.udpListener == listener
		ui.udpMu.Unlock()
		if !active {
			return
		}
		ui.alertsView.SetTitle(fmt.Sprintf(" Chapter Alerts - Subscribed (%s) ", ui.udpAddr))
		ui.renderStatusText()
		ui.mainStatusBar.SetText(" [green]UDP alerts subscribed on " + ui.udpAddr)
	})

	for ev := range listener.Events() {
		line := fmt.Sprintf("[yellow]%s[-] New chapter: Manga #%s chapter %d",
			time.Now().Format("15:04:05"), tview.Escape(ev.MangaID), ev.Chapter)
		ui.app.QueueUpdateDraw(func() {
			ui.alertLines = append(ui.alertLines, line)
			ui.alertsView.SetText(strings.Join(ui.alertLines, "\n"))
			ui.alertsView.ScrollToEnd()
			ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Chapter alert: Manga #%s chapter %d", ev.MangaID, ev.Chapter))
		})
	}

	ui.udpMu.Lock()
	isCurrent := ui.udpGen == gen && ui.udpListener == listener
	if isCurrent {
		ui.udpListener = nil
		ui.udpSubscribed = false
	}
	ui.udpMu.Unlock()

	if isCurrent {
		ui.app.QueueUpdateDraw(func() {
			ui.alertsView.SetTitle(" Chapter Alerts - Unsubscribed ")
			ui.renderStatusText()
		})
	}
}

func (ui *TUI) unsubscribeUDPNotify() {
	ui.stopUDPNotify()
	ui.app.QueueUpdateDraw(func() {
		ui.alertsView.SetTitle(" Chapter Alerts - Unsubscribed ")
		ui.renderStatusText()
		ui.mainStatusBar.SetText(" [yellow]UDP alerts unsubscribed")
	})
}

func (ui *TUI) stopUDPNotify() {
	ui.udpMu.Lock()
	ui.udpGen++
	ui.udpSubscribing = false
	ui.udpSubscribed = false
	listener := ui.udpListener
	ui.udpListener = nil
	ui.udpMu.Unlock()

	if listener != nil {
		_ = listener.Close()
	}
}

func (ui *TUI) buildStatusScreen() tview.Primitive {
	ui.statusView.SetBorder(true).SetTitle(" System Status ")
	ui.renderStatusText()

	helpView := tview.NewTextView().SetDynamicColors(true).SetWordWrap(true)
	helpView.SetBorder(true).SetTitle(" Keyboard Shortcuts & Help ")
	helpView.SetText(
		"\n [yellow][1][-] My Library   View library, add manga, update chapter progress (TCP sync)\n" +
			" [yellow][2][-] Catalog      Search manga (gRPC), view details, add to library\n" +
			" [yellow][3][-] Chat         Join WebSocket rooms (general, releases, offtopic)\n" +
			" [yellow][4][-] Alerts       Subscribe/unsubscribe UDP chapter release notifications\n" +
			" [yellow][5][-] Status       View live protocol connections and reconnect TCP\n" +
			" [yellow][F2][-]             Cycle focus inside Catalog and Chat screens\n" +
			" [yellow][Enter][-]          Select manga / Send chat message\n" +
			" [yellow][q][-]              Quit MangaHub",
	)

	actions := tview.NewForm().
		SetHorizontal(true).
		AddButton("Reconnect TCP", func() {
			ui.stopTCPSync()
			go ui.startTCPSync()
		}).
		AddButton("Refresh Status", func() {
			ui.renderStatusText()
		})
	actions.SetBorder(true).SetTitle(" Connection Actions ")

	return tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(ui.statusView, 10, 0, false).
		AddItem(actions, 5, 0, true).
		AddItem(helpView, 0, 1, false)
}

func (ui *TUI) renderStatusText() {
	tcpState := "[red]Disconnected[-]"
	if ui.tcpConnected {
		tcpState = "[green]Connected[-]"
	}

	ui.udpMu.Lock()
	udpSub := ui.udpSubscribed
	ui.udpMu.Unlock()
	udpState := "[yellow]Unsubscribed[-]"
	if udpSub {
		udpState = "[green]Subscribed[-]"
	}

	ui.chatMu.Lock()
	wsConn := ui.wsConnected
	wsRoom := ui.wsRoom
	ui.chatMu.Unlock()
	wsState := "[yellow]Disconnected[-]"
	if wsConn {
		wsState = fmt.Sprintf("[green]Connected (#%s)[-]", wsRoom)
	}

	user := ui.username
	if user == "" {
		user = "-"
	}
	ui.statusView.SetText(fmt.Sprintf(
		"\n [yellow]Backend API:[-]     %s\n [yellow]User:[-]            %s\n [yellow]Session ID:[-]      %s\n [yellow]TCP Sync:[-]        %s (%s)\n [yellow]UDP Alerts:[-]      %s (%s)\n [yellow]WebSocket Chat:[-]  %s",
		ui.client.BaseURL,
		user,
		ui.client.SessionID,
		tcpState,
		ui.tcpAddr,
		udpState,
		ui.udpAddr,
		wsState,
	))
}

func (ui *TUI) isCurrentTCPGen(gen uint64) bool {
	ui.tcpMu.Lock()
	defer ui.tcpMu.Unlock()
	return ui.tcpGen == gen
}

func (ui *TUI) stopTCPSync() {
	ui.tcpMu.Lock()
	ui.tcpGen++
	conn := ui.tcpConn
	ui.tcpConn = nil
	ui.tcpMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (ui *TUI) startTCPSync() {
	ui.tcpMu.Lock()
	if ui.tcpConn != nil {
		ui.tcpMu.Unlock()
		return
	}
	ui.tcpGen++
	gen := ui.tcpGen
	ui.tcpMu.Unlock()

	conn, err := net.DialTimeout("tcp", ui.tcpAddr, 5*time.Second)
	if err != nil {
		if ui.isCurrentTCPGen(gen) {
			ui.setStatus("[red]TCP sync unavailable: " + err.Error())
		}
		return
	}
	ui.tcpMu.Lock()
	if ui.tcpGen != gen {
		ui.tcpMu.Unlock()
		_ = conn.Close()
		return
	}
	ui.tcpConn = conn
	ui.tcpMu.Unlock()
	defer func() {
		ui.tcpMu.Lock()
		if ui.tcpConn == conn {
			ui.tcpConn = nil
		}
		ui.tcpMu.Unlock()
		_ = conn.Close()
	}()

	authPayload, err := json.Marshal(map[string]string{
		"type":       "auth",
		"token":      ui.client.Token,
		"session_id": ui.client.SessionID,
	})
	if err != nil {
		if ui.isCurrentTCPGen(gen) {
			ui.setStatus("[red]TCP authentication failed")
		}
		return
	}
	if _, err := conn.Write(append(authPayload, '\n')); err != nil {
		if ui.isCurrentTCPGen(gen) {
			ui.setStatus("[red]TCP authentication failed: " + err.Error())
		}
		return
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return
	}

	scanner := bufio.NewScanner(conn)
	if !scanner.Scan() {
		if ui.isCurrentTCPGen(gen) {
			if err := scanner.Err(); err != nil {
				ui.setStatus("[red]TCP sync error: " + err.Error())
			} else {
				ui.setStatus("[red]TCP sync disconnected")
			}
		}
		return
	}
	var authResponse struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &authResponse); err != nil || authResponse.Type != "auth_ok" {
		if ui.isCurrentTCPGen(gen) {
			message := authResponse.Message
			if message == "" {
				message = "authentication rejected"
			}
			ui.setStatus("[red]TCP sync: " + message)
		}
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	ui.app.QueueUpdateDraw(func() {
		if !ui.isCurrentTCPGen(gen) {
			return
		}
		ui.tcpConnected = true
		ui.renderStatusText()
		ui.mainStatusBar.SetText(" [green]TCP sync connected")
	})

	var event struct {
		Type           string `json:"type"`
		MangaID        int64  `json:"manga_id"`
		CurrentChapter int    `json:"chapter"`
		Version        int    `json:"version"`
	}
	for scanner.Scan() {
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			continue
		}
		if event.Type == "progress_updated" {
			ui.setStatus(fmt.Sprintf("[green]Progress synced: Manga #%d Chapter %d (v%d)", event.MangaID, event.CurrentChapter, event.Version))
			ui.refreshLibrary()
		}
	}

	if !ui.isCurrentTCPGen(gen) {
		return
	}

	if err := scanner.Err(); err != nil {
		ui.setStatus("[red]TCP sync error: " + err.Error())
	}

	ui.app.QueueUpdateDraw(func() {
		if !ui.isCurrentTCPGen(gen) {
			return
		}
		ui.tcpConnected = false
		ui.renderStatusText()
		ui.mainStatusBar.SetText(" [yellow]TCP sync disconnected")
	})
}
