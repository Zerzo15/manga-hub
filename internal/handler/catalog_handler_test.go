package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mangahub/internal/catalog"
	"mangahub/internal/repo"
	"mangahub/internal/udp"
	pb "mangahub/proto"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc"
	_ "modernc.org/sqlite"
)

type releaseResponse struct {
	Message       string `json:"message"`
	MangaID       int64  `json:"manga_id"`
	TotalChapters int32  `json:"total_chapters"`
}

func setupReleaseHandler(t *testing.T) (*CatalogHandler, func()) {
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

	client, err := catalog.NewClient(lis.Addr().String())
	if err != nil {
		t.Fatalf("catalog client: %v", err)
	}

	udpServer := udp.NewServer("127.0.0.1:0")
	if err := udpServer.Start(); err != nil {
		t.Fatalf("start udp: %v", err)
	}

	h := NewCatalogHandler(client)
	h.SetUDPServer(udpServer)

	cleanup := func() {
		_ = udpServer.Stop()
		_ = client.Close()
		grpcServer.Stop()
		_ = lis.Close()
		_ = db.Close()
	}
	return h, cleanup
}

func subscribeUDP(t *testing.T, serverAddr string) *net.UDPConn {
	t.Helper()

	raddr, err := net.ResolveUDPAddr("udp", serverAddr)
	if err != nil {
		t.Fatalf("resolve udp: %v", err)
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		t.Fatalf("dial udp: %v", err)
	}
	if _, err := conn.Write([]byte(`{"type":"subscribe"}`)); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	return conn
}

func waitSubscribers(t *testing.T, srv *udp.Server, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if srv.SubscriberCount() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected %d subscribers, got %d", want, srv.SubscriberCount())
}

func TestReleaseChapterUpdatesCatalogAndNotifiesSubscribers(t *testing.T) {
	h, cleanup := setupReleaseHandler(t)
	defer cleanup()

	listener := subscribeUDP(t, h.udpServer.Addr())
	defer listener.Close()
	waitSubscribers(t, h.udpServer, 1)

	router := gin.New()
	router.POST("/api/admin/manga/:id/release", h.ReleaseChapter)

	body := []byte(`{"total_chapters":1200}`)
	req := httptest.NewRequest(http.MethodPost, "/api/admin/manga/1/release", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var resp releaseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.MangaID != 1 || resp.TotalChapters != 1200 {
		t.Fatalf("unexpected response: %+v", resp)
	}

	_ = listener.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1024)
	n, err := listener.Read(buf)
	if err != nil {
		t.Fatalf("expected UDP alert: %v", err)
	}
	var ev udp.ReleaseEvent
	if err := json.Unmarshal(buf[:n], &ev); err != nil {
		t.Fatalf("decode alert: %v", err)
	}
	if ev.Type != "new_chapter" || ev.MangaID != "1" || ev.Chapter != 1200 {
		t.Fatalf("unexpected alert: %+v", ev)
	}
}

func TestReleaseChapterRejectsBadInput(t *testing.T) {
	h, cleanup := setupReleaseHandler(t)
	defer cleanup()

	router := gin.New()
	router.POST("/api/admin/manga/:id/release", h.ReleaseChapter)

	cases := []struct {
		name string
		path string
		body string
		want int
	}{
		{"bad id", "/api/admin/manga/abc/release", `{"total_chapters":10}`, http.StatusBadRequest},
		{"zero chapters", "/api/admin/manga/1/release", `{"total_chapters":0}`, http.StatusBadRequest},
		{"bad JSON", "/api/admin/manga/1/release", `{`, http.StatusBadRequest},
		{"missing manga", "/api/admin/manga/999999/release", `{"total_chapters":10}`, http.StatusNotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader([]byte(tc.body)))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("expected %d, got %d: %s", tc.want, rec.Code, rec.Body.String())
			}
		})
	}
}

func TestReleaseChapterCatalogUnavailableDoesNotNotifyUDP(t *testing.T) {
	gin.SetMode(gin.TestMode)

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()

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

	client, err := catalog.NewClient(lis.Addr().String())
	if err != nil {
		t.Fatalf("catalog client: %v", err)
	}
	defer client.Close()

	udpServer := udp.NewServer("127.0.0.1:0")
	if err := udpServer.Start(); err != nil {
		t.Fatalf("start udp: %v", err)
	}
	defer udpServer.Stop()

	h := NewCatalogHandler(client)
	h.SetUDPServer(udpServer)

	listener := subscribeUDP(t, udpServer.Addr())
	defer listener.Close()
	waitSubscribers(t, udpServer, 1)

	// Stop the catalog gRPC server before calling release.
	grpcServer.Stop()
	_ = lis.Close()

	router := gin.New()
	router.POST("/api/admin/manga/:id/release", h.ReleaseChapter)

	start := time.Now()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/manga/1/release", bytes.NewReader([]byte(`{"total_chapters":1200}`)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if time.Since(start) > 4*time.Second {
		t.Fatalf("release with stopped catalog took too long: %v", time.Since(start))
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when catalog is stopped, got %d: %s", rec.Code, rec.Body.String())
	}

	_ = listener.SetReadDeadline(time.Now().Add(350 * time.Millisecond))
	buf := make([]byte, 512)
	if n, err := listener.Read(buf); err == nil {
		t.Fatalf("expected no UDP notification when gRPC fails, got %s", string(buf[:n]))
	}
}
