package main

import (
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mangahub/internal/catalog"
	"mangahub/internal/handler"
	"mangahub/internal/repo"
	pb "mangahub/proto"

	"github.com/gdamore/tcell/v2"
	"github.com/gin-gonic/gin"
	"github.com/rivo/tview"
	"google.golang.org/grpc"
	_ "modernc.org/sqlite"
)

func setupCatalogBackendForTUI(t *testing.T, searchCalls *atomic.Int32) (string, func()) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	catalogRepo := repo.NewCatalogRepo(db)
	if err := catalogRepo.InitSchema(); err != nil {
		t.Fatalf("init schema: %v", err)
	}
	if err := catalogRepo.SeedIfEmpty(); err != nil {
		t.Fatalf("seed: %v", err)
	}

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen grpc: %v", err)
	}
	grpcServer := grpc.NewServer()
	pb.RegisterCatalogServiceServer(grpcServer, catalog.NewServer(catalogRepo))
	go func() {
		_ = grpcServer.Serve(lis)
	}()

	catalogClient, err := catalog.NewClient(lis.Addr().String())
	if err != nil {
		t.Fatalf("catalog client: %v", err)
	}
	catalogHandler := handler.NewCatalogHandler(catalogClient)

	router := gin.New()
	router.GET("/api/library", func(c *gin.Context) {
		c.JSON(http.StatusOK, []map[string]any{
			{
				"manga_id":        1,
				"manga_title":     "One Piece",
				"status":          "reading",
				"current_chapter": 42,
				"version":         3,
			},
		})
	})
	router.GET("/api/manga", func(c *gin.Context) {
		if searchCalls != nil {
			searchCalls.Add(1)
		}
		catalogHandler.SearchManga(c)
	})
	router.GET("/api/manga/:id", catalogHandler.GetManga)

	srv := httptest.NewServer(router)
	cleanup := func() {
		srv.Close()
		_ = catalogClient.Close()
		grpcServer.Stop()
		_ = lis.Close()
		_ = db.Close()
	}
	return srv.URL, cleanup
}

func startSimulatedTUI(t *testing.T, backendURL string) (*TUI, tcell.SimulationScreen, <-chan error) {
	t.Helper()

	screen := tcell.NewSimulationScreen("UTF-8")
	if err := screen.Init(); err != nil {
		t.Fatalf("init simulation screen: %v", err)
	}
	screen.SetSize(120, 36)

	client := NewAPIClient(backendURL)
	client.Token = "test-token"
	ui := NewTUI(client, "127.0.0.1:1", "127.0.0.1:1", "")
	ui.app.SetScreen(screen)

	done := make(chan error, 1)
	go func() {
		done <- ui.Run()
	}()

	// Wait until the event loop is running and draw has completed.
	ui.app.QueueUpdateDraw(func() {
		ui.username = "alice"
		ui.activeTab = "library"
		ui.rootPages.SwitchToPage("main")
		ui.contentPages.SwitchToPage("library")
		ui.renderStatusText()
	})
	return ui, screen, done
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func TestTUICatalogSearchSendsGRPCRequestWithoutFreezing(t *testing.T) {
	var searchCalls atomic.Int32
	backendURL, cleanup := setupCatalogBackendForTUI(t, &searchCalls)
	defer cleanup()

	ui, screen, done := startSimulatedTUI(t, backendURL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	// Switch to Catalog tab via '2'.
	screen.InjectKey(tcell.KeyRune, '2', tcell.ModNone)
	waitUntil(t, 2*time.Second, "initial catalog load", func() bool {
		return searchCalls.Load() >= 1
	})

	// Focus the Search input box via F2 (catalogTable -> catalogActionForm -> searchForm).
	screen.InjectKey(tcell.KeyF2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyF2, 0, tcell.ModNone)
	waitUntil(t, 2*time.Second, "searchInput focus", func() bool {
		var focused bool
		ui.app.QueueUpdate(func() {
			focused = ui.searchInput.HasFocus()
		})
		return focused
	})

	// Type "Piece" into the search box and press Enter.
	callsBefore := searchCalls.Load()
	for _, r := range "Piece" {
		screen.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	waitUntil(t, 3*time.Second, "gRPC catalog search request and results", func() bool {
		if searchCalls.Load() <= callsBefore {
			return false
		}
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = len(ui.catalogItems) == 1 && ui.catalogItems[0].Title == "One Piece"
		})
		return ok
	})

	// Tab to the "Search" button and press Enter to verify button handler does not freeze.
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
	callsBefore = searchCalls.Load()
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	waitUntil(t, 3*time.Second, "Search button triggers gRPC catalog search", func() bool {
		return searchCalls.Load() > callsBefore
	})

	// Tab to the "Show All" button and press Enter to verify it reloads the full catalog.
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
	callsBefore = searchCalls.Load()
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	waitUntil(t, 3*time.Second, "Show All reloads full catalog", func() bool {
		if searchCalls.Load() <= callsBefore {
			return false
		}
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = len(ui.catalogItems) >= 30 && ui.searchInput.GetText() == ""
		})
		return ok
	})
}

func TestTUINavBarLogoutAndQuitButtons(t *testing.T) {
	backendURL, cleanup := setupCatalogBackendForTUI(t, nil)
	defer cleanup()

	ui, screen, done := startSimulatedTUI(t, backendURL)

	// Verify Quit and Logout buttons exist in the nav bar.
	var hasLogout, hasQuit bool
	var logoutIdx int
	ui.app.QueueUpdate(func() {
		for i, btn := range ui.navButtons {
			switch btn.GetLabel() {
			case "Logout":
				hasLogout = true
				logoutIdx = i
			case "Quit":
				hasQuit = true
			}
		}
	})
	if !hasLogout || !hasQuit {
		t.Fatalf("expected Logout and Quit buttons in navBar (logout=%v, quit=%v)", hasLogout, hasQuit)
	}

	// Focus navBar via F1 and move to Logout, then press Enter.
	screen.InjectKey(tcell.KeyF1, 0, tcell.ModNone)
	for i := 0; i < logoutIdx; i++ {
		screen.InjectKey(tcell.KeyRight, 0, tcell.ModNone)
	}
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	waitUntil(t, 2*time.Second, "logout switches back to auth screen", func() bool {
		var front string
		var tokenEmpty bool
		ui.app.QueueUpdate(func() {
			front, _ = ui.rootPages.GetFrontPage()
			tokenEmpty = ui.client.Token == ""
		})
		return front == "auth" && tokenEmpty
	})

	// Ctrl+Q exits cleanly even when focus is inside the auth username InputField.
	screen.InjectKey(tcell.KeyCtrlQ, 0, tcell.ModNone)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("TUI Run returned error on exit: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("TUI did not exit after Ctrl+Q")
	}
}

func TestTUIQuitButtonClickExitsProgram(t *testing.T) {
	backendURL, cleanup := setupCatalogBackendForTUI(t, nil)
	defer cleanup()

	ui, screen, done := startSimulatedTUI(t, backendURL)

	var quitX, quitY int
	ui.app.QueueUpdateDraw(func() {
		quitBtn := ui.navButtons[len(ui.navButtons)-1]
		if quitBtn.GetLabel() != "Quit" {
			t.Fatalf("expected last nav button to be Quit, got %q", quitBtn.GetLabel())
		}
		x, y, w, h := quitBtn.GetRect()
		quitX = x + w/2
		quitY = y + h/2
	})

	screen.InjectMouse(quitX, quitY, tcell.Button1, tcell.ModNone)
	screen.InjectMouse(quitX, quitY, tcell.ButtonNone, tcell.ModNone)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("TUI Run returned error after clicking Quit: %v", err)
		}
	case <-time.After(2 * time.Second):
		ui.quit()
		t.Fatal("TUI did not exit after clicking Quit button")
	}
}

func TestTUIChatDisconnectWithoutFreeze(t *testing.T) {
	backendURL, cleanup := setupCatalogBackendForTUI(t, nil)
	defer cleanup()

	ui, screen, done := startSimulatedTUI(t, backendURL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	// Switch to Chat tab ('3') and wait for the initial connection attempt to settle,
	// then test sending while disconnected (must not deadlock).
	screen.InjectKey(tcell.KeyRune, '3', tcell.ModNone)
	waitUntil(t, 2*time.Second, "chatInput focused and initial connect settled", func() bool {
		var focused bool
		var status string
		ui.app.QueueUpdate(func() {
			focused = ui.chatInput.HasFocus()
			status = ui.mainStatusBar.GetText(true)
		})
		return focused && strings.Contains(status, "Chat connect failed")
	})

	for _, r := range "hello" {
		screen.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	waitUntil(t, 2*time.Second, "disconnected send status shown without freeze", func() bool {
		var text string
		ui.app.QueueUpdate(func() {
			text = ui.mainStatusBar.GetText(true)
		})
		return strings.Contains(text, "Not connected to a chat room")
	})
}

func TestTUILibraryShowsMangaNameBetweenIDAndStatus(t *testing.T) {
	backendURL, cleanup := setupCatalogBackendForTUI(t, nil)
	defer cleanup()

	ui, screen, done := startSimulatedTUI(t, backendURL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	screen.InjectKey(tcell.KeyRune, '1', tcell.ModNone)

	waitUntil(t, 3*time.Second, "library table renders Manga Name column between Manga ID and Status", func() bool {
		var matched bool
		ui.app.QueueUpdate(func() {
			if ui.libraryTable.GetRowCount() < 2 || ui.libraryTable.GetColumnCount() != 5 {
				return
			}
			headers := []string{
				ui.libraryTable.GetCell(0, 0).Text,
				ui.libraryTable.GetCell(0, 1).Text,
				ui.libraryTable.GetCell(0, 2).Text,
				ui.libraryTable.GetCell(0, 3).Text,
				ui.libraryTable.GetCell(0, 4).Text,
			}
			row := []string{
				ui.libraryTable.GetCell(1, 0).Text,
				ui.libraryTable.GetCell(1, 1).Text,
				ui.libraryTable.GetCell(1, 2).Text,
				ui.libraryTable.GetCell(1, 3).Text,
				ui.libraryTable.GetCell(1, 4).Text,
			}
			matched = headers[0] == "Manga ID" &&
				headers[1] == "Manga Name" &&
				headers[2] == "Status" &&
				headers[3] == "Current Chapter" &&
				headers[4] == "Sync Version" &&
				row[0] == "1" &&
				row[1] == "One Piece" &&
				row[2] == "reading" &&
				row[3] == "42" &&
				row[4] == "3"
		})
		return matched
	})
}

func TestTUIPlainQDoesNotQuitWhileCtrlQExits(t *testing.T) {
	backendURL, cleanup := setupCatalogBackendForTUI(t, nil)
	defer cleanup()

	ui, screen, done := startSimulatedTUI(t, backendURL)

	// Press plain 'q' while focused on libraryTable; TUI must remain running.
	screen.InjectKey(tcell.KeyRune, 'q', tcell.ModNone)
	select {
	case err := <-done:
		t.Fatalf("plain 'q' should not exit TUI (returned %v)", err)
	case <-time.After(150 * time.Millisecond):
	}

	// Ctrl+Q must exit cleanly.
	screen.InjectKey(tcell.KeyCtrlQ, 0, tcell.ModNone)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("TUI Run returned error on Ctrl+Q: %v", err)
		}
	case <-time.After(2 * time.Second):
		ui.quit()
		t.Fatal("TUI did not exit after Ctrl+Q")
	}
}

func TestTUICatalogDropsOutOfOrderSearchResults(t *testing.T) {
	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != "/api/manga" {
			_ = json.NewEncoder(w).Encode([]any{})
			return
		}
		q := r.URL.Query().Get("q")
		if q == "Naruto" {
			close(slowStarted)
			<-releaseSlow
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": 2, "title": "Naruto", "author": "Kishimoto", "genres": "Action", "status": "Completed", "total_chapters": 700},
			})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": 1, "title": "One Piece", "author": "Oda", "genres": "Action", "status": "Ongoing", "total_chapters": 1120},
		})
	}))
	defer srv.Close()

	ui, _, done := startSimulatedTUI(t, srv.URL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	// Launch slower older search first, then faster newer search.
	go ui.refreshCatalog("Naruto")
	<-slowStarted
	go ui.refreshCatalog("Piece")

	waitUntil(t, 2*time.Second, "newer search result applied", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = len(ui.catalogItems) == 1 && ui.catalogItems[0].Title == "One Piece"
		})
		return ok
	})

	// Release the older slow response and ensure it does NOT overwrite the newer result.
	close(releaseSlow)
	time.Sleep(150 * time.Millisecond)

	var title string
	ui.app.QueueUpdate(func() {
		if len(ui.catalogItems) == 1 {
			title = ui.catalogItems[0].Title
		}
	})
	if title != "One Piece" {
		t.Fatalf("expected newer result 'One Piece' to remain, got %q", title)
	}
}

func TestTUIChatManualDisconnectPersistsAcrossTabSwitch(t *testing.T) {
	var wsDials atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ws" {
			wsDials.Add(1)
			http.Error(w, "no ws in test", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	ui, screen, done := startSimulatedTUI(t, srv.URL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	// First switch to Chat triggers 1 connect attempt.
	screen.InjectKey(tcell.KeyRune, '3', tcell.ModNone)
	waitUntil(t, 2*time.Second, "initial chat dial attempted", func() bool {
		return wsDials.Load() == 1
	})

	// Focus roomForm (F2 from msgForm) -> Room -> Join -> Disconnect, then Enter.
	screen.InjectKey(tcell.KeyF2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	waitUntil(t, 2*time.Second, "Already disconnected status shown", func() bool {
		var status string
		ui.app.QueueUpdate(func() {
			status = ui.mainStatusBar.GetText(true)
		})
		return strings.Contains(status, "Already disconnected from chat")
	})

	// Switch back to Library then return to Chat: manual disconnect must prevent auto-reconnect.
	screen.InjectKey(tcell.KeyRune, '1', tcell.ModNone)
	screen.InjectKey(tcell.KeyRune, '3', tcell.ModNone)
	time.Sleep(150 * time.Millisecond)

	if dials := wsDials.Load(); dials != 1 {
		t.Fatalf("expected manual disconnect to prevent auto-reconnect, got %d dials", dials)
	}
}

func TestTUILibrarySearchFiltersByTitleAndIDWithoutSwitchingTabs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/library" {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"manga_id":        1,
					"manga_title":     "One Piece",
					"status":          "reading",
					"current_chapter": 42,
					"version":         3,
				},
				{
					"manga_id":        12,
					"manga_title":     "Naruto",
					"status":          "completed",
					"current_chapter": 700,
					"version":         5,
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode([]any{})
	}))
	defer srv.Close()

	ui, screen, done := startSimulatedTUI(t, srv.URL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	// Load Library via '1' and wait for both rows.
	screen.InjectKey(tcell.KeyRune, '1', tcell.ModNone)
	waitUntil(t, 2*time.Second, "library loaded with 2 items", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.libraryTable.GetRowCount() == 3
		})
		return ok
	})

	// Press '/' to jump to Library search input and filter by title.
	screen.InjectKey(tcell.KeyRune, '/', tcell.ModNone)
	waitUntil(t, 2*time.Second, "librarySearchInput focused", func() bool {
		var focused bool
		ui.app.QueueUpdate(func() {
			focused = ui.librarySearchInput.HasFocus()
		})
		return focused
	})

	for _, r := range "Naruto" {
		screen.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	waitUntil(t, 2*time.Second, "library filtered by title to Naruto", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.activeTab == "library" &&
				ui.libraryTable.GetRowCount() == 2 &&
				len(ui.filteredLibraryItems) == 1 &&
				ui.filteredLibraryItems[0].MangaTitle == "Naruto"
		})
		return ok
	})

	// Tab to Show All button and press Enter to restore full list.
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	waitUntil(t, 2*time.Second, "Show All restores full library", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.libraryTable.GetRowCount() == 3 && ui.librarySearchInput.GetText() == ""
		})
		return ok
	})

	// Focus Library search with '/' and type digits '12' — must NOT switch tabs!
	screen.InjectKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "12" {
		screen.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
	waitUntil(t, 2*time.Second, "digits '12' filter by ID without switching tabs", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.activeTab == "library" &&
				ui.librarySearchInput.GetText() == "12" &&
				len(ui.filteredLibraryItems) == 1 &&
				ui.filteredLibraryItems[0].MangaID == 12
		})
		return ok
	})

	// Cycle F2 to libraryTable, press Enter on the filtered row, and type digits '25'.
	screen.InjectKey(tcell.KeyF2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyRune, '2', tcell.ModNone)
	screen.InjectKey(tcell.KeyRune, '5', tcell.ModNone)

	waitUntil(t, 2*time.Second, "row selection focuses InputField so digits do not switch tabs", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			_, isInput := ui.app.GetFocus().(*tview.InputField)
			ok = ui.activeTab == "library" && isInput
		})
		return ok
	})
}

func TestTUILibraryUpdateChapterSendsSelectedStatus(t *testing.T) {
	var curStatus atomic.Value
	curStatus.Store("reading")
	var curChap atomic.Int32
	curChap.Store(42)

	gotCh := make(chan struct {
		Chapter int    `json:"current_chapter"`
		Status  string `json:"status"`
	}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/library" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"manga_id":        1,
					"manga_title":     "One Piece",
					"status":          curStatus.Load().(string),
					"current_chapter": int(curChap.Load()),
					"version":         3,
				},
			})
			return
		}
		if r.URL.Path == "/api/library/1/progress" && r.Method == http.MethodPut {
			var payload struct {
				Chapter int    `json:"current_chapter"`
				Status  string `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			if payload.Status != "" {
				curStatus.Store(payload.Status)
			}
			curChap.Store(int32(payload.Chapter))
			gotCh <- payload
			_ = json.NewEncoder(w).Encode(map[string]any{
				"manga_id":        1,
				"status":          curStatus.Load().(string),
				"current_chapter": payload.Chapter,
				"version":         4,
			})
			return
		}
		_ = json.NewEncoder(w).Encode([]any{})
	}))
	defer srv.Close()

	ui, screen, done := startSimulatedTUI(t, srv.URL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	screen.InjectKey(tcell.KeyRune, '1', tcell.ModNone)
	waitUntil(t, 2*time.Second, "library loaded", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.libraryTable.GetRowCount() == 2
		})
		return ok
	})

	// Focus actionForm -> Status dropdown (index 1), change from reading (0) to completed (2).
	screen.InjectKey(tcell.KeyF2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Status dropdown
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone) // open dropdown
	screen.InjectKey(tcell.KeyDown, 0, tcell.ModNone)  // plan-to-read
	screen.InjectKey(tcell.KeyDown, 0, tcell.ModNone)  // completed
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone) // confirm completed
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Chapter field
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Add Manga button
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Update Chapter button
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone) // submit

	select {
	case got := <-gotCh:
		if got.Chapter != 42 || got.Status != "completed" {
			t.Fatalf("expected PUT {chapter:42, status:completed}, got %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Update Chapter PUT request")
	}

	waitUntil(t, 2*time.Second, "library table refreshes with completed status", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			if ui.libraryTable.GetRowCount() >= 2 {
				ok = ui.libraryTable.GetCell(1, 2).Text == "completed"
			}
		})
		return ok
	})
}

func TestTUILibraryManualEntryAndRowSwitchPreserveStatus(t *testing.T) {
	gotCh := make(chan struct {
		Path    string
		Chapter int
		Status  string
	}, 2)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/library" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"manga_id":        1,
					"manga_title":     "One Piece",
					"status":          "completed",
					"current_chapter": 100,
					"version":         2,
				},
			})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/library/") && r.Method == http.MethodPut {
			var payload struct {
				Chapter int    `json:"current_chapter"`
				Status  string `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			gotCh <- struct {
				Path    string
				Chapter int
				Status  string
			}{Path: r.URL.Path, Chapter: payload.Chapter, Status: payload.Status}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"manga_id":        2,
				"status":          "dropped",
				"current_chapter": payload.Chapter,
				"version":         3,
			})
			return
		}
		_ = json.NewEncoder(w).Encode([]any{})
	}))
	defer srv.Close()

	ui, screen, done := startSimulatedTUI(t, srv.URL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	// Load library with row 1 = completed, then switch Manga ID manually to 2 without changing Status.
	screen.InjectKey(tcell.KeyRune, '1', tcell.ModNone)
	waitUntil(t, 2*time.Second, "library loaded with completed row", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.libraryTable.GetRowCount() == 2
		})
		return ok
	})

	// F2 -> actionForm (Manga ID field). Select/replace with '2' by backspacing and typing.
	screen.InjectKey(tcell.KeyF2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyBackspace2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyRune, '2', tcell.ModNone)
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Status dropdown (untouched)
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Chapter field
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Add Manga button
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone)   // Update Chapter button
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone) // submit

	select {
	case got := <-gotCh:
		if got.Path != "/api/library/2/progress" || got.Chapter != 100 || got.Status != "" {
			t.Fatalf("expected PUT /api/library/2/progress with empty status, got %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for manual Update Chapter PUT request")
	}
}

func TestTUILibraryUpdateChapterWithoutNewValueIncrementsChapter(t *testing.T) {
	var curChap atomic.Int32
	curChap.Store(42)
	var curVer atomic.Int32
	curVer.Store(3)

	gotCh := make(chan struct {
		Chapter int    `json:"current_chapter"`
		Status  string `json:"status"`
	}, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/library" && r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"manga_id":        1,
					"manga_title":     "One Piece",
					"status":          "reading",
					"current_chapter": int(curChap.Load()),
					"version":         int(curVer.Load()),
				},
			})
			return
		}
		if r.URL.Path == "/api/library/1/progress" && r.Method == http.MethodPut {
			var payload struct {
				Chapter int    `json:"current_chapter"`
				Status  string `json:"status"`
			}
			_ = json.NewDecoder(r.Body).Decode(&payload)
			curChap.Store(int32(payload.Chapter))
			ver := curVer.Add(1)
			gotCh <- payload
			_ = json.NewEncoder(w).Encode(map[string]any{
				"manga_id":        1,
				"status":          "reading",
				"current_chapter": payload.Chapter,
				"version":         int(ver),
			})
			return
		}
		_ = json.NewEncoder(w).Encode([]any{})
	}))
	defer srv.Close()

	ui, screen, done := startSimulatedTUI(t, srv.URL)
	defer func() {
		ui.quit()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()

	screen.InjectKey(tcell.KeyRune, '1', tcell.ModNone)
	waitUntil(t, 2*time.Second, "library loaded at chapter 42", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.libraryTable.GetRowCount() == 2 && ui.libraryTable.GetCell(1, 3).Text == "42"
		})
		return ok
	})

	// Tab to Update Chapter button without changing Chapter or Status.
	screen.InjectKey(tcell.KeyF2, 0, tcell.ModNone)  // Manga ID
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone) // Status
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone) // Chapter
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone) // Add Manga
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone) // Update Chapter
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	select {
	case got := <-gotCh:
		if got.Chapter != 43 || got.Status != "" {
			t.Fatalf("first click expected chapter=43 status='', got %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first Update Chapter PUT")
	}

	waitUntil(t, 2*time.Second, "library refreshed to chapter 43", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.libraryTable.GetCell(1, 3).Text == "43"
		})
		return ok
	})

	// Clicking Update Chapter again immediately bumps 43 -> 44.
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)
	select {
	case got := <-gotCh:
		if got.Chapter != 44 || got.Status != "" {
			t.Fatalf("second click expected chapter=44 status='', got %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second Update Chapter PUT")
	}

	waitUntil(t, 2*time.Second, "library refreshed to chapter 44", func() bool {
		var ok bool
		ui.app.QueueUpdate(func() {
			ok = ui.libraryTable.GetCell(1, 3).Text == "44"
		})
		return ok
	})

	// Clearing Chapter field and clicking Update Chapter bumps 44 -> 45.
	screen.InjectKey(tcell.KeyBacktab, 0, tcell.ModNone) // Add Manga
	screen.InjectKey(tcell.KeyBacktab, 0, tcell.ModNone) // Chapter
	screen.InjectKey(tcell.KeyBackspace2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyBackspace2, 0, tcell.ModNone)
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone) // Add Manga
	screen.InjectKey(tcell.KeyTab, 0, tcell.ModNone) // Update Chapter
	screen.InjectKey(tcell.KeyEnter, 0, tcell.ModNone)

	select {
	case got := <-gotCh:
		if got.Chapter != 45 || got.Status != "" {
			t.Fatalf("blank chapter expected chapter=45 status='', got %+v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for blank Chapter PUT")
	}
}
