package test

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mangahub/internal/auth"
	"mangahub/internal/handler"
	"mangahub/internal/models"
	"mangahub/internal/repo"
	"mangahub/internal/tcp"
	pb "mangahub/proto"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	_ "modernc.org/sqlite"
)

type mockCatalog struct {
	items map[int64]*pb.Manga
	err   error
}

func (m *mockCatalog) SearchManga(_ context.Context, query string) (*pb.SearchMangaResponse, error) {
	if m.err != nil {
		return nil, m.err
	}
	var res []*pb.Manga
	for _, item := range m.items {
		if query == "" || query == item.Title {
			res = append(res, item)
		}
	}
	return &pb.SearchMangaResponse{Items: res}, nil
}

func (m *mockCatalog) GetManga(_ context.Context, id int64) (*pb.GetMangaResponse, error) {
	if m.err != nil {
		return nil, m.err
	}
	item, ok := m.items[id]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "manga %d not found", id)
	}
	return &pb.GetMangaResponse{Manga: item}, nil
}

func (m *mockCatalog) UpdateChapters(_ context.Context, id int64, totalChapters int32) (*pb.UpdateChaptersResponse, error) {
	if m.err != nil {
		return nil, m.err
	}
	item, ok := m.items[id]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "manga %d not found", id)
	}
	item.TotalChapters = totalChapters
	return &pb.UpdateChaptersResponse{Manga: item}, nil
}

func setupTestRouter(t *testing.T, cat *mockCatalog, tcpSrv *tcp.Server, jwtSvc *auth.JWTService) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite memory failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := repo.InitBackendSchema(db); err != nil {
		t.Fatalf("init schema failed: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO users (id, username, password) VALUES (1, 'alice', 'hash')`); err != nil {
		t.Fatalf("seed user failed: %v", err)
	}

	libRepo := repo.NewLibraryRepo(db)
	catalogHandler := handler.NewCatalogHandler(cat)
	libHandler := handler.NewLibraryHandler(libRepo, tcpSrv, cat)

	r := gin.New()
	api := r.Group("/api")
	api.Use(handler.AuthMiddleware(jwtSvc))
	{
		api.GET("/manga", catalogHandler.SearchManga)
		api.GET("/manga/:id", catalogHandler.GetManga)
		api.GET("/library", libHandler.GetLibrary)
		api.POST("/library", libHandler.AddToLibrary)
		api.PUT("/library/:mangaId/progress", libHandler.UpdateProgress)
		api.DELETE("/library/:mangaId", libHandler.DeleteManga)
	}
	return r
}

func TestCatalogRoutes(t *testing.T) {
	t.Setenv("JWT_SECRET", "test-secret-for-handlers")
	jwtSvc, err := auth.NewJWTService()
	if err != nil {
		t.Fatalf("NewJWTService failed: %v", err)
	}
	token, err := jwtSvc.GenerateToken(1, "alice")
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	cat := &mockCatalog{
		items: map[int64]*pb.Manga{
			1: {Id: 1, Title: "One Piece", Author: "Oda", Genres: "Action", Status: "ongoing", TotalChapters: 100},
		},
	}
	r := setupTestRouter(t, cat, nil, jwtSvc)

	// 1. Search with match: GET /api/manga?q=One+Piece
	req := httptest.NewRequest(http.MethodGet, "/api/manga?q=One+Piece", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var list []models.Manga
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Title != "One Piece" {
		t.Fatalf("unexpected search response: %s (err=%v)", w.Body.String(), err)
	}

	// 2. Empty search result
	req = httptest.NewRequest(http.MethodGet, "/api/manga?q=NonExistent", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on empty search, got %d", w.Code)
	}

	// 3. Invalid ID -> 400
	req = httptest.NewRequest(http.MethodGet, "/api/manga/abc", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid ID, got %d", w.Code)
	}

	// 4. Missing manga -> 404
	req = httptest.NewRequest(http.MethodGet, "/api/manga/999", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing manga, got %d", w.Code)
	}

	// 5. Unavailable catalog -> 503
	cat.err = status.Error(codes.Unavailable, "catalog down")
	req = httptest.NewRequest(http.MethodGet, "/api/manga?q=One", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for unavailable catalog, got %d", w.Code)
	}
}

func TestLibraryProgressAndTCPSyncIntegration(t *testing.T) {
	tcpSrv, jwtSvc, addr := startTestTCPServer(t)
	token, err := jwtSvc.GenerateToken(1, "alice")
	if err != nil {
		t.Fatalf("GenerateToken failed: %v", err)
	}

	connA, scanA := connectAndAuthTCP(t, addr, token, "tui-session-a")
	defer connA.Close()
	connB, scanB := connectAndAuthTCP(t, addr, token, "tui-session-b")
	defer connB.Close()

	cat := &mockCatalog{
		items: map[int64]*pb.Manga{
			1: {Id: 1, Title: "One Piece", TotalChapters: 50},
		},
	}
	r := setupTestRouter(t, cat, tcpSrv, jwtSvc)

	// Add manga to library using plan-to-read.
	addBody := []byte(`{"manga_id":1,"status":"plan-to-read"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/library", bytes.NewReader(addBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 on add, got %d: %s", w.Code, w.Body.String())
	}

	// GET /api/library includes manga_title from catalog.
	req = httptest.NewRequest(http.MethodGet, "/api/library", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on get library, got %d: %s", w.Code, w.Body.String())
	}
	var libItems []models.LibraryItem
	if err := json.Unmarshal(w.Body.Bytes(), &libItems); err != nil {
		t.Fatalf("unmarshal library response: %v", err)
	}
	if len(libItems) != 1 || libItems[0].MangaID != 1 || libItems[0].MangaTitle != "One Piece" {
		t.Fatalf("expected library item with manga_title='One Piece', got %+v", libItems)
	}

	// Duplicate add -> 409 Conflict.
	req = httptest.NewRequest(http.MethodPost, "/api/library", bytes.NewReader(addBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate add, got %d: %s", w.Code, w.Body.String())
	}

	// Add missing manga -> 404 Not Found.
	missingBody := []byte(`{"manga_id":999,"status":"reading"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/library", bytes.NewReader(missingBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing manga add, got %d: %s", w.Code, w.Body.String())
	}

	// Valid progress update from session A -> version becomes 2, session B notified, session A excluded.
	progBody := []byte(`{"current_chapter":25}`)
	req = httptest.NewRequest(http.MethodPut, "/api/library/1/progress", bytes.NewReader(progBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Session-ID", "tui-session-a")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on progress update, got %d: %s", w.Code, w.Body.String())
	}

	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	if !scanB.Scan() {
		t.Fatalf("expected TCP event on session B: %v", scanB.Err())
	}
	var ev tcp.ProgressEvent
	if err := json.Unmarshal(scanB.Bytes(), &ev); err != nil {
		t.Fatalf("unmarshal event failed: %v", err)
	}
	if ev.MangaID != 1 || ev.CurrentChapter != 25 || ev.Version != 2 {
		t.Fatalf("unexpected TCP event: %+v", ev)
	}

	_ = connA.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if scanA.Scan() {
		t.Fatalf("session A should not receive its own update, got %s", scanA.Text())
	}

	// Updating progress with a new status persists both status and chapter.
	statusProgBody := []byte(`{"current_chapter":50,"status":"completed"}`)
	req = httptest.NewRequest(http.MethodPut, "/api/library/1/progress", bytes.NewReader(statusProgBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Session-ID", "tui-session-a")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on progress+status update, got %d: %s", w.Code, w.Body.String())
	}
	var statusResp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &statusResp); err != nil {
		t.Fatalf("unmarshal progress+status response: %v", err)
	}
	if statusResp["status"] != "completed" {
		t.Fatalf("expected response status='completed', got %v", statusResp["status"])
	}
	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	if !scanB.Scan() {
		t.Fatalf("expected TCP event on session B for status update: %v", scanB.Err())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/library", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var updatedItems []models.LibraryItem
	if err := json.Unmarshal(w.Body.Bytes(), &updatedItems); err != nil || len(updatedItems) != 1 || updatedItems[0].Status != "completed" || updatedItems[0].CurrentChapter != 50 {
		t.Fatalf("expected updated library item completed ch 50, got %+v err=%v", updatedItems, err)
	}

	// Chapter-only update preserves existing status.
	chapOnlyBody := []byte(`{"current_chapter":49}`)
	req = httptest.NewRequest(http.MethodPut, "/api/library/1/progress", bytes.NewReader(chapOnlyBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Session-ID", "tui-session-a")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on chapter-only update, got %d: %s", w.Code, w.Body.String())
	}
	var chapOnlyResp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &chapOnlyResp); err != nil {
		t.Fatalf("unmarshal chapter-only response: %v", err)
	}
	if chapOnlyResp["status"] != "completed" {
		t.Fatalf("expected preserved status='completed', got %v", chapOnlyResp["status"])
	}
	_ = connB.SetReadDeadline(time.Now().Add(2 * time.Second))
	if !scanB.Scan() {
		t.Fatalf("expected TCP event on session B for chapter-only update: %v", scanB.Err())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/library", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var preservedItems []models.LibraryItem
	if err := json.Unmarshal(w.Body.Bytes(), &preservedItems); err != nil || len(preservedItems) != 1 || preservedItems[0].Status != "completed" || preservedItems[0].CurrentChapter != 49 {
		t.Fatalf("expected preserved status 'completed' at ch 49, got %+v err=%v", preservedItems, err)
	}

	// Invalid status -> 400 and no TCP event.
	badStatusBody := []byte(`{"current_chapter":50,"status":"invalid-status"}`)
	req = httptest.NewRequest(http.MethodPut, "/api/library/1/progress", bytes.NewReader(badStatusBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Session-ID", "tui-session-a")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid status, got %d", w.Code)
	}
	_ = connB.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if hasMore := (*bufio.Scanner)(scanB).Scan(); hasMore {
		t.Fatalf("invalid status should not trigger TCP event, got %s", scanB.Text())
	}

	// Invalid progress (< 0) -> 400 and no TCP event.
	negBody := []byte(`{"current_chapter":-1}`)
	req = httptest.NewRequest(http.MethodPut, "/api/library/1/progress", bytes.NewReader(negBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Session-ID", "tui-session-a")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative chapter, got %d", w.Code)
	}

	_ = connB.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if hasMore := (*bufio.Scanner)(scanB).Scan(); hasMore {
		t.Fatalf("negative chapter should not trigger TCP event, got %s", scanB.Text())
	}

	// Invalid progress (> total_chapters) -> 400 and no TCP event.
	badBody := []byte(`{"current_chapter":999}`)
	req = httptest.NewRequest(http.MethodPut, "/api/library/1/progress", bytes.NewReader(badBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Session-ID", "tui-session-a")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for chapter > total_chapters, got %d", w.Code)
	}

	_ = connB.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if hasMore := (*bufio.Scanner)(scanB).Scan(); hasMore {
		t.Fatalf("invalid progress should not trigger TCP event, got %s", scanB.Text())
	}

	// Catalog unavailable during progress update -> 503 and no TCP event.
	cat.err = status.Error(codes.Unavailable, "catalog down")
	req = httptest.NewRequest(http.MethodPut, "/api/library/1/progress", bytes.NewReader([]byte(`{"current_chapter":30}`)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Session-ID", "tui-session-a")
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when catalog unavailable during progress update, got %d", w.Code)
	}
	_ = connB.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if hasMore := (*bufio.Scanner)(scanB).Scan(); hasMore {
		t.Fatalf("catalog unavailable should not trigger TCP event, got %s", scanB.Text())
	}
	cat.err = nil

	// DELETE /api/library/:mangaId (invalid ID -> 400, valid -> 200, already deleted -> 404).
	req = httptest.NewRequest(http.MethodDelete, "/api/library/0", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on delete with non-positive ID, got %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/library/1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d: %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/library/1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on deleting missing library item, got %d", w.Code)
	}
}
