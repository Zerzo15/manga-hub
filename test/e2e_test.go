package test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"mangahub/internal/catalog"
	"mangahub/internal/handler"
	"mangahub/internal/models"
	"mangahub/internal/repo"
	"mangahub/internal/tcp"
	"mangahub/internal/udp"
	"mangahub/internal/ws"
	pb "mangahub/proto"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc"
	_ "modernc.org/sqlite"
)

func TestFullSystemE2E(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. Start independent gRPC Catalog service backed by in-memory SQLite.
	catDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open catalog db: %v", err)
	}
	defer catDB.Close()

	catRepo := repo.NewCatalogRepo(catDB)
	if err := catRepo.InitSchema(); err != nil {
		t.Fatalf("catalog schema: %v", err)
	}
	if err := catRepo.SeedIfEmpty(); err != nil {
		t.Fatalf("catalog seed: %v", err)
	}

	grpcLis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen grpc: %v", err)
	}
	grpcSrv := grpc.NewServer()
	pb.RegisterCatalogServiceServer(grpcSrv, catalog.NewServer(catRepo))
	go func() { _ = grpcSrv.Serve(grpcLis) }()
	defer func() {
		grpcSrv.Stop()
		_ = grpcLis.Close()
	}()

	catClient, err := catalog.NewClient(grpcLis.Addr().String())
	if err != nil {
		t.Fatalf("catalog client: %v", err)
	}
	defer catClient.Close()

	// 2. Start backend DB, TCP, UDP, WebSocket, and Gin HTTP router.
	backendDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open backend db: %v", err)
	}
	defer backendDB.Close()

	if err := repo.InitBackendSchema(backendDB); err != nil {
		t.Fatalf("backend schema: %v", err)
	}

	tcpSrv, jwtSvc, tcpAddr := startTestTCPServer(t)

	udpSrv := udp.NewServer("127.0.0.1:0")
	udpSrv.SetAuthenticator(func(token string) bool {
		_, err := jwtSvc.ValidateToken(token)
		return err == nil
	})
	if err := udpSrv.Start(); err != nil {
		t.Fatalf("start udp: %v", err)
	}
	defer udpSrv.Stop()

	wsServer := ws.NewServer()
	wsServer.Start()
	defer wsServer.Stop()

	userRepo := repo.NewUserRepo(backendDB)
	libRepo := repo.NewLibraryRepo(backendDB)
	authH := handler.NewAuthHandler(userRepo, jwtSvc)
	admins := handler.ParseAdminUsers("admin")
	authH.SetReservedUsernames(admins)
	if _, err := handler.SeedAdmins(userRepo, admins, "adminpass123"); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	libH := handler.NewLibraryHandler(libRepo, tcpSrv, catClient)
	catH := handler.NewCatalogHandler(catClient)
	catH.SetUDPServer(udpSrv)

	wsH := handler.NewWSHandler(wsServer, jwtSvc, false)

	r := gin.New()
	r.GET("/ws", wsH.HandleUpgrade)
	r.GET("/api/health", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.POST("/api/auth/register", authH.Register)
	r.POST("/api/auth/login", authH.Login)

	api := r.Group("/api")
	api.Use(handler.AuthMiddleware(jwtSvc))
	{
		api.GET("/library", libH.GetLibrary)
		api.POST("/library", libH.AddToLibrary)
		api.PUT("/library/:mangaId/progress", libH.UpdateProgress)
		api.DELETE("/library/:mangaId", libH.DeleteManga)
		api.GET("/manga", catH.SearchManga)
		api.GET("/manga/:id", catH.GetManga)
		// /api/admin/... is mounted below with the production handler.AdminGroup.
	}

	handler.AdminGroup(r, jwtSvc, admins).POST("/manga/:id/release", catH.ReleaseChapter)

	httpSrv := httptest.NewServer(r)
	defer httpSrv.Close()

	// Helper for HTTP requests.
	doReq := func(method, path, token, sessionID string, body any) *http.Response {
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatalf("encode body: %v", err)
			}
		}
		req, err := http.NewRequest(method, httpSrv.URL+path, &buf)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if sessionID != "" {
			req.Header.Set("X-Session-ID", sessionID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		return resp
	}

	// F01: Register, duplicate register (409), wrong password (401), login.
	resp := doReq(http.MethodPost, "/api/auth/register", "", "", models.AuthRequest{Username: "alice", Password: "secret123"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register alice expected 201, got %d", resp.StatusCode)
	}
	resp = doReq(http.MethodPost, "/api/auth/register", "", "", models.AuthRequest{Username: "alice", Password: "secret123"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate register expected 409, got %d", resp.StatusCode)
	}
	resp = doReq(http.MethodPost, "/api/auth/login", "", "", models.AuthRequest{Username: "alice", Password: "wrong"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password expected 401, got %d", resp.StatusCode)
	}

	loginUser := func(username, password string) string {
		r := doReq(http.MethodPost, "/api/auth/login", "", "", models.AuthRequest{Username: username, Password: password})
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("login %s expected 200, got %d", username, r.StatusCode)
		}
		var out struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&out); err != nil {
			t.Fatalf("decode token: %v", err)
		}
		return out.Token
	}

	aliceToken := loginUser("alice", "secret123")
	resp = doReq(http.MethodPost, "/api/auth/register", "", "", models.AuthRequest{Username: "bob", Password: "secret123"})
	resp.Body.Close()
	bobToken := loginUser("bob", "secret123")

	// Admin is seeded, and the name cannot be claimed through open registration.
	resp = doReq(http.MethodPost, "/api/auth/register", "", "", models.AuthRequest{Username: "Admin", Password: "hacker123"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("registering reserved admin name expected 409, got %d", resp.StatusCode)
	}
	adminToken := loginUser("admin", "adminpass123")

	// F02: Search & Details via gRPC + missing manga (404).
	resp = doReq(http.MethodGet, "/api/manga?q=", aliceToken, "", nil)
	var catalogList []models.Manga
	if err := json.NewDecoder(resp.Body).Decode(&catalogList); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(catalogList) < 30 {
		t.Fatalf("expected >=30 seeded manga, got status=%d len=%d", resp.StatusCode, len(catalogList))
	}

	targetManga := catalogList[0]
	resp = doReq(http.MethodGet, fmt.Sprintf("/api/manga/%d", targetManga.ID), aliceToken, "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get manga details expected 200, got %d", resp.StatusCode)
	}
	resp = doReq(http.MethodGet, "/api/manga/999999", aliceToken, "", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing manga expected 404, got %d", resp.StatusCode)
	}

	// F03: Library add, duplicate (409), invalid chapter (400), same-user TCP sync + user isolation.
	resp = doReq(http.MethodPost, "/api/library", aliceToken, "", models.AddLibraryRequest{
		MangaID: targetManga.ID,
		Status:  "reading",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add to library expected 201, got %d", resp.StatusCode)
	}
	resp = doReq(http.MethodPost, "/api/library", aliceToken, "", models.AddLibraryRequest{
		MangaID: targetManga.ID,
		Status:  "reading",
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate library entry expected 409, got %d", resp.StatusCode)
	}

	invalidChap := targetManga.TotalChapters + 10
	resp = doReq(http.MethodPut, fmt.Sprintf("/api/library/%d/progress", targetManga.ID), aliceToken, "", models.UpdateProgressRequest{
		CurrentChapter: &invalidChap,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid chapter expected 400, got %d", resp.StatusCode)
	}

	connA, scanA := connectAndAuthTCP(t, tcpAddr, aliceToken, "sess-a")
	defer connA.Close()
	connB, scanB := connectAndAuthTCP(t, tcpAddr, aliceToken, "sess-b")
	defer connB.Close()
	connBob, scanBob := connectAndAuthTCP(t, tcpAddr, bobToken, "sess-bob")
	defer connBob.Close()

	validChap := 1
	if targetManga.TotalChapters >= 5 {
		validChap = 5
	}
	resp = doReq(http.MethodPut, fmt.Sprintf("/api/library/%d/progress", targetManga.ID), aliceToken, "sess-a", models.UpdateProgressRequest{
		CurrentChapter: &validChap,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update progress expected 200, got %d", resp.StatusCode)
	}

	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	if !scanB.Scan() {
		t.Fatalf("session B expected TCP progress event, err=%v", scanB.Err())
	}
	var tcpEv tcp.ProgressEvent
	if err := json.Unmarshal(scanB.Bytes(), &tcpEv); err != nil {
		t.Fatalf("decode TCP event: %v", err)
	}
	if tcpEv.Type != "progress_updated" || tcpEv.MangaID != targetManga.ID || tcpEv.CurrentChapter != validChap || tcpEv.Version != 2 {
		t.Fatalf("unexpected TCP event: %+v", tcpEv)
	}

	// Sender session A and user Bob must not receive the event.
	_ = connA.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
	if scanA.Scan() {
		t.Fatalf("sender session A should not receive echo: %s", scanA.Text())
	}
	_ = connBob.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
	if scanBob.Scan() {
		t.Fatalf("bob should not receive alice TCP event: %s", scanBob.Text())
	}

	// F04: UDP subscribe/unsubscribed isolation on release.
	raddr, _ := net.ResolveUDPAddr("udp", udpSrv.Addr())
	udpSub1, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial udp1: %v", err)
	}
	defer udpSub1.Close()
	udpSub2, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial udp2: %v", err)
	}
	defer udpSub2.Close()
	udpUnsub, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial udpUnsub: %v", err)
	}
	defer udpUnsub.Close()

	_, _ = udpSub1.Write([]byte(`{"type":"subscribe","token":"` + aliceToken + `"}`))
	_, _ = udpSub2.Write([]byte(`{"type":"subscribe","token":"` + bobToken + `"}`))
	// A tokenless and a bad-token subscribe must both be ignored by the real auth wiring.
	_, _ = udpUnsub.Write([]byte(`{"type":"subscribe"}`))
	_, _ = udpUnsub.Write([]byte(`{"type":"subscribe","token":"not-a-jwt"}`))
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && udpSrv.SubscriberCount() < 2 {
		time.Sleep(10 * time.Millisecond)
	}
	if udpSrv.SubscriberCount() != 2 {
		t.Fatalf("expected 2 UDP subscribers, got %d", udpSrv.SubscriberCount())
	}

	newChap := int32(targetManga.TotalChapters + 1)

	// A normal user must not be able to release a chapter on the real admin route.
	resp = doReq(http.MethodPost, fmt.Sprintf("/api/admin/manga/%d/release", targetManga.ID), aliceToken, "", models.ReleaseChapterRequest{
		TotalChapters: newChap,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-admin release expected 403, got %d", resp.StatusCode)
	}
	resp = doReq(http.MethodPost, fmt.Sprintf("/api/admin/manga/%d/release", targetManga.ID), adminToken, "", models.ReleaseChapterRequest{
		TotalChapters: newChap,
	})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("release expected 200, got %d", resp.StatusCode)
	}

	for _, c := range []*net.UDPConn{udpSub1, udpSub2} {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 512)
		n, err := c.Read(buf)
		if err != nil {
			t.Fatalf("subscribed UDP client expected datagram: %v", err)
		}
		var ev udp.ReleaseEvent
		if err := json.Unmarshal(buf[:n], &ev); err != nil {
			t.Fatalf("decode UDP event: %v", err)
		}
		if ev.Type != "new_chapter" || ev.Chapter != newChap {
			t.Fatalf("unexpected UDP event: %+v", ev)
		}
	}
	_ = udpUnsub.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
	buf := make([]byte, 512)
	if n, err := udpUnsub.Read(buf); err == nil {
		t.Fatalf("unsubscribed UDP client should receive nothing, got %s", string(buf[:n]))
	}

	// F05: WebSocket room isolation & disconnect cleanup.
	wsBase, _ := url.Parse(httpSrv.URL)
	wsBase.Scheme = "ws"
	wsBase.Path = "/ws"

	dialWS := func(tok, room string) *websocket.Conn {
		u := *wsBase
		q := u.Query()
		q.Set("token", tok)
		q.Set("room", room)
		u.RawQuery = q.Encode()
		c, _, err := websocket.DefaultDialer.Dial(u.String(), nil)
		if err != nil {
			t.Fatalf("dial WS (%s): %v", room, err)
		}
		// Drain welcome frame.
		var msg map[string]any
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		if err := c.ReadJSON(&msg); err != nil {
			t.Fatalf("read welcome: %v", err)
		}
		return c
	}

	wsAlice := dialWS(aliceToken, "general")
	wsBob := dialWS(bobToken, "releases")
	wsAlice2 := dialWS(aliceToken, "general")

	if err := wsAlice.WriteJSON(map[string]string{"type": "chat", "room": "general", "text": "e2e hello"}); err != nil {
		t.Fatalf("ws write: %v", err)
	}
	var chatMsg map[string]any
	_ = wsAlice2.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := wsAlice2.ReadJSON(&chatMsg); err != nil {
		t.Fatalf("wsAlice2 expected chat: %v", err)
	}
	if chatMsg["text"] != "e2e hello" {
		t.Fatalf("unexpected ws message: %+v", chatMsg)
	}
	_ = wsBob.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
	if err := wsBob.ReadJSON(&chatMsg); err == nil {
		t.Fatalf("bob in releases should not receive general chat: %+v", chatMsg)
	}

	_ = wsAlice.Close()
	_ = wsAlice2.Close()
	_ = wsBob.Close()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && wsServer.ClientCount() > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if wsServer.ClientCount() != 0 {
		t.Fatalf("expected 0 WS clients after disconnect, got %d", wsServer.ClientCount())
	}

	// F06: Stop gRPC Catalog and verify bounded, controlled 503 responses.
	grpcSrv.Stop()
	_ = grpcLis.Close()

	start := time.Now()
	resp = doReq(http.MethodGet, "/api/manga?q=one", aliceToken, "", nil)
	resp.Body.Close()
	if time.Since(start) > 4*time.Second {
		t.Fatalf("search with stopped catalog took too long: %v", time.Since(start))
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("search with stopped catalog expected 503, got %d", resp.StatusCode)
	}

	start = time.Now()
	resp = doReq(http.MethodPost, fmt.Sprintf("/api/admin/manga/%d/release", targetManga.ID), adminToken, "", models.ReleaseChapterRequest{
		TotalChapters: newChap + 1,
	})
	resp.Body.Close()
	if time.Since(start) > 4*time.Second {
		t.Fatalf("release with stopped catalog took too long: %v", time.Since(start))
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("release with stopped catalog expected 503, got %d", resp.StatusCode)
	}

	// Library endpoints that call the catalog must also stay bounded and controlled.
	mustBeBounded := func(name string, want int, method, path string, body any) {
		start := time.Now()
		r := doReq(method, path, aliceToken, "", body)
		r.Body.Close()
		if time.Since(start) > 4*time.Second {
			t.Fatalf("%s with stopped catalog took too long: %v", name, time.Since(start))
		}
		if r.StatusCode != want {
			t.Fatalf("%s with stopped catalog expected %d, got %d", name, want, r.StatusCode)
		}
	}
	mustBeBounded("add to library", http.StatusServiceUnavailable, http.MethodPost, "/api/library",
		models.AddLibraryRequest{MangaID: catalogList[1].ID, Status: "reading"})
	mustBeBounded("update progress", http.StatusServiceUnavailable, http.MethodPut,
		fmt.Sprintf("/api/library/%d/progress", targetManga.ID), models.UpdateProgressRequest{CurrentChapter: &validChap})
	// Reading the library only needs SQLite; titles degrade to empty instead of failing.
	mustBeBounded("get library", http.StatusOK, http.MethodGet, "/api/library", nil)
}
