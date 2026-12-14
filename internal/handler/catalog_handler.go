package handler

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"mangahub/internal/models"
	"mangahub/internal/udp"
	pb "mangahub/proto"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const catalogRPCTimeout = 3 * time.Second

type CatalogService interface {
	SearchManga(ctx context.Context, query string) (*pb.SearchMangaResponse, error)
	GetManga(ctx context.Context, id int64) (*pb.GetMangaResponse, error)
	UpdateChapters(ctx context.Context, id int64, totalChapters int32) (*pb.UpdateChaptersResponse, error)
}

type CatalogHandler struct {
	client    CatalogService
	udpServer *udp.Server
}

func NewCatalogHandler(client CatalogService) *CatalogHandler {
	return &CatalogHandler{client: client}
}

func (h *CatalogHandler) SearchManga(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), catalogRPCTimeout)
	defer cancel()

	response, err := h.client.SearchManga(ctx, c.Query("q"))
	if err != nil {
		writeCatalogError(c, err)
		return
	}

	items := make([]models.Manga, 0, len(response.GetItems()))
	for _, manga := range response.GetItems() {
		items = append(items, models.Manga{
			ID:            manga.GetId(),
			Title:         manga.GetTitle(),
			Author:        manga.GetAuthor(),
			Genres:        manga.GetGenres(),
			Status:        manga.GetStatus(),
			TotalChapters: int(manga.GetTotalChapters()),
			Description:   manga.GetDescription(),
		})
	}
	c.JSON(http.StatusOK, items)
}

func (h *CatalogHandler) GetManga(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid manga ID"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), catalogRPCTimeout)
	defer cancel()

	response, err := h.client.GetManga(ctx, id)
	if err != nil {
		writeCatalogError(c, err)
		return
	}
	manga := response.GetManga()
	c.JSON(http.StatusOK, models.Manga{
		ID:            manga.GetId(),
		Title:         manga.GetTitle(),
		Author:        manga.GetAuthor(),
		Genres:        manga.GetGenres(),
		Status:        manga.GetStatus(),
		TotalChapters: int(manga.GetTotalChapters()),
		Description:   manga.GetDescription(),
	})
}

func writeCatalogError(c *gin.Context, err error) {
	code := status.Code(err)
	httpStatus := http.StatusInternalServerError
	message := "catalog service error"

	switch code {
	case codes.InvalidArgument:
		httpStatus = http.StatusBadRequest
		message = "invalid catalog request"
	case codes.NotFound:
		httpStatus = http.StatusNotFound
		message = "manga not found"
	case codes.Unavailable, codes.DeadlineExceeded:
		httpStatus = http.StatusServiceUnavailable
		message = "catalog service unavailable"
	case codes.Internal:
		httpStatus = http.StatusBadGateway
		message = "catalog service failure"
	}

	c.JSON(httpStatus, gin.H{"error": message})
}

// SetUDPServer connects the UDP broadcaster that sends chapter release alerts.
func (h *CatalogHandler) SetUDPServer(udpServer *udp.Server) {
	h.udpServer = udpServer
}

func (h *CatalogHandler) ReleaseChapter(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid manga ID"})
		return
	}

	var req models.ReleaseChapterRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "total_chapters must be a positive integer"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), catalogRPCTimeout)
	defer cancel()

	resp, err := h.client.UpdateChapters(ctx, id, req.TotalChapters)
	if err != nil {
		writeCatalogError(c, err)
		return
	}

	totalChapters := resp.GetManga().GetTotalChapters()
	if h.udpServer != nil {
		_ = h.udpServer.BroadcastNewChapter(strconv.FormatInt(id, 10), totalChapters)
	}

	c.JSON(http.StatusOK, gin.H{
		"message":        "chapter released",
		"manga_id":       id,
		"total_chapters": totalChapters,
	})
}
