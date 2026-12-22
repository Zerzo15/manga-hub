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
	"sync/atomic"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

type TUI struct {
	app                  *tview.Application
	client               *APIClient
	tcpAddr              string
	udpAddr              string
	wsURL                string
	stopped              atomic.Bool
	tcpMu                sync.Mutex
	tcpConn              net.Conn
	udpListener          *UDPListener
	udpMu                sync.Mutex
	udpSubscribed        bool
	udpSubscribing       bool
	udpGen               uint64
	tcpGen               uint64
	chatClient           *WSChatClient
	chatInput            *tview.InputField
	chatMu               sync.Mutex
	chatView             *tview.TextView
	chatLines            []string
	wsConnected          bool
	wsManualDisconnect   bool
	wsRoom               string
	alertsView           *tview.TextView
	alertsControls       *tview.Form
	alertLines           []string
	rootPages            *tview.Pages
	contentPages         *tview.Pages
	authForm             *tview.Form
	usernameField        *tview.InputField
	passwordField        *tview.InputField
	authStatusBar        *tview.TextView
	mainStatusBar        *tview.TextView
	navBar               *tview.Flex
	navButtons           []*tview.Button
	libraryTable         *tview.Table
	catalogTable         *tview.Table
	catalogDetail        *tview.TextView
	librarySearchInput   *tview.InputField
	syncLibraryForm      func(row int)
	searchInput          *tview.InputField
	statusView           *tview.TextView
	libraryItems         []models.LibraryItem
	filteredLibraryItems []models.LibraryItem
	catalogItems         []models.Manga
	selectedManga        *models.Manga
	libraryQuery         string
	catalogQuery         string
	catalogSeq           atomic.Uint64
	detailSeq            atomic.Uint64
	username             string
	activeTab            string
	tcpConnected         bool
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
		navBar:        tview.NewFlex().SetDirection(tview.FlexColumn),
		libraryTable:  tview.NewTable().SetBorders(true).SetSelectable(true, false),
		catalogTable:  tview.NewTable().SetBorders(true).SetSelectable(true, false),
		catalogDetail: tview.NewTextView().SetDynamicColors(true).SetWordWrap(true),
		chatView:      tview.NewTextView().SetDynamicColors(true).SetScrollable(true).SetWordWrap(true),
		statusView:    tview.NewTextView().SetDynamicColors(true),
		activeTab:     "library",
	}
	ui.setupUI()
	return ui
}

func (ui *TUI) Run() error {
	ui.stopped.Store(false)
	defer func() {
		ui.stopped.Store(true)
		ui.closeWSChatClient()
		ui.stopTCPSync()
		ui.stopUDPNotify()
	}()
	return ui.app.SetRoot(ui.rootPages, true).EnableMouse(true).Run()
}

func (ui *TUI) queueUpdateDraw(fn func()) {
	if ui.stopped.Load() {
		return
	}
	ui.app.QueueUpdateDraw(fn)
}

func (ui *TUI) setStatusDirect(msg string) {
	ui.mainStatusBar.SetText(" " + msg)
}

func (ui *TUI) setStatus(msg string) {
	ui.queueUpdateDraw(func() {
		ui.mainStatusBar.SetText(" " + msg)
	})
}

func (ui *TUI) setAuthStatus(msg string) {
	ui.queueUpdateDraw(func() {
		ui.authStatusBar.SetText(" " + msg)
	})
}

func (ui *TUI) quit() {
	ui.stopped.Store(true)
	ui.app.Stop()
}

func (ui *TUI) setupUI() {
	ui.authStatusBar.SetText(" Welcome to MangaHub - Please log in or register")
	ui.mainStatusBar.SetText(" Not connected")

	ui.usernameField = tview.NewInputField().SetLabel("Username").SetFieldWidth(24)
	ui.passwordField = tview.NewInputField().SetLabel("Password").SetFieldWidth(24).SetMaskCharacter('*')

	ui.authForm = tview.NewForm().
		AddFormItem(ui.usernameField).
		AddFormItem(ui.passwordField).
		AddButton("Login", func() {
			u := strings.TrimSpace(ui.usernameField.GetText())
			p := ui.passwordField.GetText()
			if u == "" || p == "" {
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
			}(u, p)
		}).
		AddButton("Register", func() {
			u := strings.TrimSpace(ui.usernameField.GetText())
			p := ui.passwordField.GetText()
			if u == "" || p == "" {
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
			}(u, p)
		}).
		AddButton("Quit", func() { ui.quit() })
	ui.authForm.SetBorder(true).SetTitle(" MangaHub Authentication ")

	authContainer := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(ui.authForm, 0, 1, true).
		AddItem(ui.authStatusBar, 1, 0, false)

	ui.buildNavBar()

	ui.contentPages.AddPage("library", ui.buildLibraryScreen(), true, true)
	ui.contentPages.AddPage("catalog", ui.buildCatalogScreen(), true, false)
	ui.contentPages.AddPage("chat", ui.buildChatScreen(), true, false)
	ui.contentPages.AddPage("notifications", ui.buildNotificationsScreen(), true, false)
	ui.contentPages.AddPage("status", ui.buildStatusScreen(), true, false)

	mainLayout := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(ui.navBar, 3, 0, false).
		AddItem(ui.contentPages, 0, 1, true).
		AddItem(ui.mainStatusBar, 1, 0, false)

	ui.app.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyCtrlQ {
			ui.quit()
			return nil
		}
		return event
	})

	mainLayout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyF1 {
			ui.focusNavBar()
			return nil
		}
		if isTextInput(ui.app.GetFocus()) {
			return event
		}
		switch event.Rune() {
		case '1':
			ui.switchToLibrary()
			return nil
		case '2':
			ui.switchToCatalog()
			return nil
		case '3':
			ui.switchToChat()
			return nil
		case '4':
			ui.switchToAlerts()
			return nil
		case '5':
			ui.switchToStatus()
			return nil
		}
		return event
	})

	ui.rootPages.AddPage("auth", authContainer, true, true)
	ui.rootPages.AddPage("main", mainLayout, true, false)
}

func (ui *TUI) buildNavBar() {
	ui.navBar.SetBorder(true).SetTitle(" MangaHub  [F1] Nav  [Ctrl+Q] Exit ")
	ui.navButtons = nil

	addNavButton := func(label string, bg tcell.Color, handler func()) {
		btn := tview.NewButton(label).SetSelectedFunc(handler)
		if bg != tcell.ColorDefault {
			btn.SetStyle(tcell.StyleDefault.Background(bg).Foreground(tcell.ColorWhite))
		}
		ui.navButtons = append(ui.navButtons, btn)
		ui.navBar.AddItem(btn, len(label)+2, 0, false)
		ui.navBar.AddItem(nil, 1, 0, false)
	}

	addNavButton("1:Library", tcell.ColorDefault, ui.switchToLibrary)
	addNavButton("2:Catalog", tcell.ColorDefault, ui.switchToCatalog)
	addNavButton("3:Chat", tcell.ColorDefault, ui.switchToChat)
	addNavButton("4:Alerts", tcell.ColorDefault, ui.switchToAlerts)
	addNavButton("5:Status", tcell.ColorDefault, ui.switchToStatus)
	ui.navBar.AddItem(nil, 0, 1, false)
	addNavButton("Logout", tcell.ColorDarkBlue, ui.logout)

	quitBtn := tview.NewButton("Quit").SetSelectedFunc(ui.quit)
	quitBtn.SetStyle(tcell.StyleDefault.Background(tcell.ColorDarkRed).Foreground(tcell.ColorWhite))
	ui.navButtons = append(ui.navButtons, quitBtn)
	ui.navBar.AddItem(quitBtn, len("Quit")+2, 0, false)

	ui.navBar.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if len(ui.navButtons) == 0 {
			return event
		}
		currIdx := -1
		for i, btn := range ui.navButtons {
			if btn.HasFocus() {
				currIdx = i
				break
			}
		}
		if currIdx < 0 {
			return event
		}
		switch event.Key() {
		case tcell.KeyTab, tcell.KeyRight:
			ui.app.SetFocus(ui.navButtons[(currIdx+1)%len(ui.navButtons)])
			return nil
		case tcell.KeyBacktab, tcell.KeyLeft:
			ui.app.SetFocus(ui.navButtons[(currIdx-1+len(ui.navButtons))%len(ui.navButtons)])
			return nil
		case tcell.KeyEscape:
			ui.focusActiveTab()
			return nil
		}
		return event
	})
}

func (ui *TUI) focusNavBar() {
	if len(ui.navButtons) > 0 {
		ui.app.SetFocus(ui.navButtons[0])
	}
}

func (ui *TUI) focusActiveTab() {
	switch ui.activeTab {
	case "catalog":
		ui.app.SetFocus(ui.catalogTable)
	case "chat":
		ui.focusChatInput()
	case "notifications":
		ui.app.SetFocus(ui.alertsView)
	case "status":
		ui.app.SetFocus(ui.statusView)
	default:
		ui.app.SetFocus(ui.libraryTable)
	}
}

func (ui *TUI) switchToLibrary() {
	ui.activeTab = "library"
	ui.contentPages.SwitchToPage("library")
	ui.app.SetFocus(ui.libraryTable)
	go ui.refreshLibrary()
}

func (ui *TUI) switchToCatalog() {
	ui.activeTab = "catalog"
	ui.contentPages.SwitchToPage("catalog")
	ui.app.SetFocus(ui.catalogTable)
	go ui.refreshCatalog(ui.catalogQuery)
}

func (ui *TUI) switchToChat() {
	ui.activeTab = "chat"
	ui.contentPages.SwitchToPage("chat")
	ui.focusChatInput()
	ui.ensureWSChatConnected()
}

func (ui *TUI) switchToAlerts() {
	ui.activeTab = "notifications"
	ui.contentPages.SwitchToPage("notifications")
	ui.app.SetFocus(ui.alertsView)
}

func (ui *TUI) switchToStatus() {
	ui.activeTab = "status"
	ui.contentPages.SwitchToPage("status")
	ui.app.SetFocus(ui.statusView)
}

func (ui *TUI) logout() {
	ui.closeWSChatClient()
	ui.stopTCPSync()
	ui.stopUDPNotify()
	ui.client.ResetSession()

	ui.username = ""
	ui.tcpConnected = false
	ui.libraryItems = nil
	ui.filteredLibraryItems = nil
	ui.catalogItems = nil
	ui.selectedManga = nil
	ui.libraryQuery = ""
	ui.catalogQuery = ""
	ui.catalogSeq.Add(1)
	ui.detailSeq.Add(1)
	ui.activeTab = "library"

	ui.libraryTable.Clear()
	ui.renderLibraryHeaders()
	ui.catalogTable.Clear()
	ui.renderCatalogHeaders()
	ui.catalogDetail.SetText("\n Select a manga to view details.\n\n Tip: Press [yellow]F2[-] to switch focus between Search, Table, and Actions.")
	if ui.librarySearchInput != nil {
		ui.librarySearchInput.SetText("")
	}
	if ui.searchInput != nil {
		ui.searchInput.SetText("")
	}

	ui.chatMu.Lock()
	ui.chatLines = nil
	ui.wsRoom = ""
	ui.wsManualDisconnect = false
	ui.chatMu.Unlock()
	ui.chatView.SetTitle(" Discussion - Disconnected ")
	ui.chatView.SetText("\n Select a room and press Join, or switch to Chat [3] to connect.")

	ui.alertLines = nil
	if ui.alertsView != nil {
		ui.alertsView.SetTitle(" Chapter Alerts - Unsubscribed ")
		ui.alertsView.SetText("\n Waiting for chapter release alerts...")
	}

	ui.renderStatusText()
	if ui.passwordField != nil {
		ui.passwordField.SetText("")
	}
	ui.authStatusBar.SetText(" [yellow]Logged out. Please log in or register")
	ui.mainStatusBar.SetText(" Not connected")
	ui.contentPages.SwitchToPage("library")
	ui.rootPages.SwitchToPage("auth")
	ui.app.SetFocus(ui.authForm)
}

func (ui *TUI) onAuthSuccess(username string) {
	ui.queueUpdateDraw(func() {
		ui.username = username
		ui.activeTab = "library"
		ui.contentPages.SwitchToPage("library")
		ui.rootPages.SwitchToPage("main")
		ui.app.SetFocus(ui.libraryTable)
		ui.renderStatusText()
		ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Logged in as %s", username))
	})
	go ui.refreshLibrary()
	go ui.startTCPSync()
	go ui.startUDPNotify()
}

func isTextInput(p tview.Primitive) bool {
	switch p.(type) {
	case *tview.InputField, *tview.TextArea:
		return true
	default:
		return false
	}
}

func (ui *TUI) buildLibraryScreen() tview.Primitive {
	ui.libraryTable.SetBorder(true).SetTitle(" My Library ")
	ui.renderLibraryHeaders()

	librarySearchInput := tview.NewInputField().
		SetLabel("Search").
		SetFieldWidth(28).
		SetChangedFunc(func(t string) {
			ui.libraryQuery = strings.TrimSpace(t)
			ui.renderLibraryTable()
		})
	ui.librarySearchInput = librarySearchInput

	// The form overwrites SetDoneFunc, so Enter is caught here instead.
	librarySearchInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEnter {
			ui.libraryQuery = strings.TrimSpace(librarySearchInput.GetText())
			ui.renderLibraryTable()
			return nil
		}
		return event
	})

	librarySearchForm := tview.NewForm().
		SetHorizontal(true).
		AddFormItem(librarySearchInput).
		AddButton("Show All", func() {
			librarySearchInput.SetText("")
			ui.libraryQuery = ""
			ui.renderLibraryTable()
		})
	librarySearchForm.SetBorder(true).SetTitle(" Search Library (Title / ID) - [F2] Focus | [/] Search ")

	statusStr := models.LibraryStatuses[0]
	statusDirty := false
	chapDirty := false
	programmaticFormUpdate := false
	mangaIDField := tview.NewInputField().SetLabel("Manga ID").SetFieldWidth(12)
	mangaIDField.SetChangedFunc(func(_ string) {
		if !programmaticFormUpdate {
			statusDirty = false
			chapDirty = false
		}
	})
	statusDropDown := tview.NewDropDown().
		SetLabel("Status").
		SetOptions(models.LibraryStatuses, func(option string, _ int) {
			statusStr = option
			if !programmaticFormUpdate {
				statusDirty = true
			}
		})
	programmaticFormUpdate = true
	statusDropDown.SetCurrentOption(0)
	programmaticFormUpdate = false
	chapField := tview.NewInputField().SetLabel("Chapter").SetFieldWidth(12)
	chapField.SetChangedFunc(func(_ string) {
		if !programmaticFormUpdate {
			chapDirty = true
		}
	})

	actionForm := tview.NewForm().
		AddFormItem(mangaIDField).
		AddFormItem(statusDropDown).
		AddFormItem(chapField).
		AddButton("Add Manga", func() {
			mID, err := strconv.ParseInt(strings.TrimSpace(mangaIDField.GetText()), 10, 64)
			if err != nil || mID <= 0 {
				ui.mainStatusBar.SetText(" [red]Enter a valid numeric Manga ID")
				return
			}
			status := statusStr
			go func() {
				if _, err := ui.client.AddToLibrary(mID, status); err != nil {
					ui.setStatus("[red]" + err.Error())
					return
				}
				ui.setStatus(fmt.Sprintf("[green]Added Manga #%d (%s)", mID, status))
				ui.refreshLibrary()
			}()
		}).
		AddButton("Update Chapter", func() {
			mID, err := strconv.ParseInt(strings.TrimSpace(mangaIDField.GetText()), 10, 64)
			if err != nil || mID <= 0 {
				ui.mainStatusBar.SetText(" [red]Enter a valid numeric Manga ID")
				return
			}
			rawChap := strings.TrimSpace(chapField.GetText())
			existingItem, hasExisting := ui.findLibraryItem(mID)
			status := ""
			if statusDirty {
				status = statusStr
			}

			var chap int
			if rawChap == "" {
				if !hasExisting {
					ui.mainStatusBar.SetText(" [red]Enter a valid non-negative Chapter")
					return
				}
				if statusDirty {
					chap = existingItem.CurrentChapter
				} else {
					chap = existingItem.CurrentChapter + 1
				}
			} else {
				parsed, err := strconv.Atoi(rawChap)
				if err != nil || parsed < 0 {
					ui.mainStatusBar.SetText(" [red]Enter a valid non-negative Chapter")
					return
				}
				chap = parsed
				// Pressing Update Chapter with neither a new chapter nor a new status
				// increments the manga's current chapter by 1 instead of only bumping version.
				if !chapDirty && !statusDirty && hasExisting && chap == existingItem.CurrentChapter {
					chap = existingItem.CurrentChapter + 1
				}
			}
			go func() {
				updated, err := ui.client.UpdateProgress(mID, chap, status)
				if err != nil {
					ui.setStatus("[red]" + err.Error())
					return
				}
				ui.queueUpdateDraw(func() {
					if strings.TrimSpace(mangaIDField.GetText()) == strconv.FormatInt(mID, 10) &&
						strings.TrimSpace(chapField.GetText()) == rawChap {
						programmaticFormUpdate = true
						chapField.SetText(strconv.Itoa(chap))
						programmaticFormUpdate = false
						chapDirty = false
					}
					if updated.Status != "" {
						ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Updated Manga #%d to Chapter %d (%s)", mID, chap, updated.Status))
					} else {
						ui.mainStatusBar.SetText(fmt.Sprintf(" [green]Updated Manga #%d to Chapter %d", mID, chap))
					}
				})
				ui.refreshLibrary()
			}()
		}).
		AddButton("Delete Manga", func() {
			mID, err := strconv.ParseInt(strings.TrimSpace(mangaIDField.GetText()), 10, 64)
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
	actionForm.SetBorder(true).SetTitle(" Manage Library (F2 switches focus) ")

	populateFormFromRow := func(row int) bool {
		idx := row - 1
		if idx < 0 || idx >= len(ui.filteredLibraryItems) {
			return false
		}
		item := ui.filteredLibraryItems[idx]
		programmaticFormUpdate = true
		defer func() { programmaticFormUpdate = false }()
		mangaIDField.SetText(strconv.FormatInt(item.MangaID, 10))
		chapField.SetText(strconv.Itoa(item.CurrentChapter))
		for i, opt := range models.LibraryStatuses {
			if opt == item.Status {
				statusDropDown.SetCurrentOption(i)
				statusStr = opt
				break
			}
		}
		statusDirty = false
		chapDirty = false
		return true
	}

	ui.syncLibraryForm = func(row int) {
		if !actionForm.HasFocus() {
			populateFormFromRow(row)
		}
	}

	ui.libraryTable.SetSelectionChangedFunc(func(row, _ int) {
		populateFormFromRow(row)
	})

	ui.libraryTable.SetSelectedFunc(func(row, _ int) {
		if populateFormFromRow(row) {
			// Explicitly focus chapField (index 2) via actionForm so Tab navigation
			// stays wired and a previously used Button/DropDown does not swallow digits.
			actionForm.SetFocus(2)
			ui.app.SetFocus(actionForm)
		}
	})

	leftPane := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(librarySearchForm, 5, 0, false).
		AddItem(ui.libraryTable, 0, 1, true)

	libraryLayout := tview.NewFlex().
		AddItem(leftPane, 0, 2, true).
		AddItem(actionForm, 0, 1, false)

	focusOrder := []tview.Primitive{librarySearchForm, ui.libraryTable, actionForm}
	libraryLayout.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyF2 {
			nextIdx := 0
			for i, p := range focusOrder {
				if p.HasFocus() {
					nextIdx = (i + 1) % len(focusOrder)
					break
				}
			}
			switch nextIdx {
			case 0:
				librarySearchForm.SetFocus(0)
				ui.app.SetFocus(librarySearchForm)
			case 2:
				actionForm.SetFocus(0)
				ui.app.SetFocus(actionForm)
			default:
				ui.app.SetFocus(focusOrder[nextIdx])
			}
			return nil
		}
		if event.Rune() == '/' && !isTextInput(ui.app.GetFocus()) {
			librarySearchForm.SetFocus(0)
			ui.app.SetFocus(librarySearchForm)
			return nil
		}
		return event
	})

	return libraryLayout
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
	ui.searchInput = searchInput

	triggerSearch := func() {
		query := strings.TrimSpace(searchInput.GetText())
		ui.catalogQuery = query
		ui.setStatusDirect("[yellow]Searching catalog...")
		go ui.refreshCatalog(query)
	}

	// The form overwrites SetDoneFunc, so Enter is caught here instead.
	searchInput.SetInputCapture(func(event *tcell.EventKey) *tcell.EventKey {
		if event.Key() == tcell.KeyEnter {
			triggerSearch()
			return nil
		}
		return event
	})

	searchForm := tview.NewForm().
		SetHorizontal(true).
		AddFormItem(searchInput).
		AddButton("Search", triggerSearch).
		AddButton("Show All", func() {
			searchInput.SetText("")
			ui.catalogQuery = ""
			ui.setStatusDirect("[yellow]Loading full catalog...")
			go ui.refreshCatalog("")
		})
	searchForm.SetBorder(true).SetTitle(" Search Catalog (Title / Author / Genre) ")

	selectedStatus := models.LibraryStatuses[0]
	catalogActionForm := tview.NewForm().
		AddDropDown("Status", models.LibraryStatuses, 0, func(option string, _ int) {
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
	seq := ui.catalogSeq.Add(1)
	items, err := ui.client.SearchManga(query)
	ui.queueUpdateDraw(func() {
		if ui.catalogSeq.Load() != seq {
			return
		}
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
	seq := ui.detailSeq.Add(1)
	manga, err := ui.client.GetManga(id)
	ui.queueUpdateDraw(func() {
		if ui.detailSeq.Load() != seq {
			return
		}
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
	headers := []string{"Manga ID", "Manga Name", "Status", "Current Chapter", "Sync Version"}
	for col, h := range headers {
		expansion := 1
		if col == 1 {
			expansion = 2
		}
		ui.libraryTable.SetCell(0, col, tview.NewTableCell(h).
			SetTextColor(tcell.ColorYellow).
			SetSelectable(false).
			SetExpansion(expansion))
	}
}

func filterLibraryItems(items []models.LibraryItem, query string) []models.LibraryItem {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return items
	}
	filtered := make([]models.LibraryItem, 0, len(items))
	for _, item := range items {
		if strings.Contains(strings.ToLower(item.MangaTitle), q) ||
			strings.Contains(strconv.FormatInt(item.MangaID, 10), q) {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func (ui *TUI) renderLibraryTable() {
	ui.filteredLibraryItems = filterLibraryItems(ui.libraryItems, ui.libraryQuery)
	ui.libraryTable.Clear()
	ui.renderLibraryHeaders()
	for row, item := range ui.filteredLibraryItems {
		title := item.MangaTitle
		if title == "" {
			title = "-"
		}
		values := []string{
			strconv.FormatInt(item.MangaID, 10),
			title,
			item.Status,
			strconv.Itoa(item.CurrentChapter),
			strconv.Itoa(item.Version),
		}
		for col, value := range values {
			expansion := 1
			maxWidth := 0
			if col == 1 {
				expansion = 2
				maxWidth = 32
			}
			cell := tview.NewTableCell(tview.Escape(value)).SetExpansion(expansion)
			if maxWidth > 0 {
				cell.SetMaxWidth(maxWidth)
			}
			ui.libraryTable.SetCell(row+1, col, cell)
		}
	}
	if len(ui.filteredLibraryItems) > 0 {
		ui.libraryTable.Select(1, 0)
		if ui.syncLibraryForm != nil {
			ui.syncLibraryForm(1)
		}
	}
}

func (ui *TUI) findLibraryItem(mangaID int64) (models.LibraryItem, bool) {
	for _, item := range ui.libraryItems {
		if item.MangaID == mangaID {
			return item, true
		}
	}
	return models.LibraryItem{}, false
}

func (ui *TUI) refreshLibrary() {
	items, err := ui.client.GetLibrary()
	ui.queueUpdateDraw(func() {
		if err != nil {
			ui.mainStatusBar.SetText(" [red]Library error: " + err.Error())
			return
		}
		ui.libraryItems = items
		ui.renderLibraryTable()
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

	listener, err := NewUDPListenerAuth(ui.udpAddr, ui.client.Token)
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

	ui.queueUpdateDraw(func() {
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
		ui.queueUpdateDraw(func() {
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
		ui.queueUpdateDraw(func() {
			ui.alertsView.SetTitle(" Chapter Alerts - Unsubscribed ")
			ui.renderStatusText()
		})
	}
}

func (ui *TUI) unsubscribeUDPNotify() {
	ui.stopUDPNotify()
	ui.alertsView.SetTitle(" Chapter Alerts - Unsubscribed ")
	ui.renderStatusText()
	ui.setStatusDirect("[yellow]UDP alerts unsubscribed")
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
			" [yellow][F1][-]             Focus top navigation bar\n" +
			" [yellow][F2][-]             Cycle focus inside Library, Catalog, Chat, and Alerts\n" +
			" [yellow][/][-]              Focus Library search (Title / ID)\n" +
			" [yellow][Enter][-]          Select manga / Send chat message\n" +
			" [yellow][Ctrl+Q][-]         Quit MangaHub",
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
	if ui.tcpConn != nil {
		_ = ui.tcpConn.Close()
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
		ui.tcpMu.Lock()
		isCurrent := ui.tcpConn == conn
		ui.tcpMu.Unlock()
		if !isCurrent {
			return
		}
		if err := scanner.Err(); err != nil {
			ui.setStatus("[red]TCP sync error: " + err.Error())
		} else {
			ui.setStatus("[red]TCP sync disconnected")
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
	ui.queueUpdateDraw(func() {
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
		if event.Type == "ping" {
			// Application heartbeat: answer so the server knows this session is alive.
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_, _ = conn.Write([]byte(`{"type":"pong"}` + "\n"))
			continue
		}
		if event.Type == "progress_updated" {
			ui.setStatus(fmt.Sprintf("[green]Progress synced: Manga #%d Chapter %d (v%d)", event.MangaID, event.CurrentChapter, event.Version))
			ui.refreshLibrary()
		}
	}

	ui.tcpMu.Lock()
	isCurrent := ui.tcpConn == conn
	if isCurrent {
		ui.tcpConn = nil
	}
	ui.tcpMu.Unlock()

	if !isCurrent {
		return
	}

	if err := scanner.Err(); err != nil {
		ui.setStatus("[red]TCP sync error: " + err.Error())
	}

	ui.queueUpdateDraw(func() {
		ui.tcpConnected = false
		ui.renderStatusText()
		ui.mainStatusBar.SetText(" [yellow]TCP sync disconnected")
	})
}
