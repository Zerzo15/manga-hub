package handler

import (
	"context"
	"net/http"
	"strconv"

	"mangahub/internal/models"
	pb "mangahub/proto"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type CatalogService interface {
	SearchManga(ctx context.Context, query string) (*pb.SearchMangaResponse, error)
	GetManga(ctx context.Context, id int64) (*pb.GetMangaResponse, error)
}

type CatalogHandler struct {
	client CatalogService
}

func NewCatalogHandler(client CatalogService) *CatalogHandler {
	return &CatalogHandler{client: client}
}

func (h *CatalogHandler) SearchManga(c *gin.Context) {
	response, err := h.client.SearchManga(c.Request.Context(), c.Query("q"))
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

	response, err := h.client.GetManga(c.Request.Context(), id)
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
