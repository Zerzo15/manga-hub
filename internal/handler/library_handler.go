package handler

import (
	"context"
	"database/sql"
	"mangahub/internal/models"
	"mangahub/internal/repo"
	"mangahub/internal/tcp"
	pb "mangahub/proto"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type CatalogReader interface {
	GetManga(ctx context.Context, id int64) (*pb.GetMangaResponse, error)
}

type LibraryHandler struct {
	libRepo       *repo.LibraryRepository
	tcpHub        *tcp.Server
	catalogClient CatalogReader
}

func NewLibraryHandler(libRepo *repo.LibraryRepository, tcpHub *tcp.Server, client CatalogReader) *LibraryHandler {
	return &LibraryHandler{
		libRepo:       libRepo,
		tcpHub:        tcpHub,
		catalogClient: client,
	}
}

func (h *LibraryHandler) AddToLibrary(c *gin.Context) {
	userID := c.GetInt64("user_id")
	if userID <= 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid authenticated user"})
		return
	}

	var req models.AddLibraryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "manga_id and status is required"})
		return
	}

	if req.MangaID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "manga_id must be positive"})
		return
	}

	if !models.IsValidLibraryStatus(req.Status) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid library status"})
		return
	}

	mangaResp, err := h.catalogClient.GetManga(c.Request.Context(), req.MangaID)
	if err != nil {
		writeCatalogError(c, err)
		return
	}

	checker, err := h.libRepo.ExistsByUserIDAndMangaID(userID, req.MangaID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database error"})
		return
	}
	if checker {
		c.JSON(http.StatusConflict, gin.H{"error": "manga already in library"})
		return
	}

	_, err = h.libRepo.Create(userID, req.MangaID, req.Status)
	if err != nil {
		if repo.IsDuplicate(err) {
			c.JSON(http.StatusConflict, gin.H{"error": "manga already in library"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database error"})
		return
	}

	c.JSON(http.StatusCreated, models.LibraryItem{
		MangaID:        req.MangaID,
		MangaTitle:     mangaResp.GetManga().GetTitle(),
		Status:         req.Status,
		CurrentChapter: 0,
		Version:        1,
	})
}

func (h *LibraryHandler) GetLibrary(c *gin.Context) {
	userID := c.GetInt64("user_id")
	if userID <= 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid authenticated user"})
		return
	}

	items, err := h.libRepo.GetLibrary(userID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database error"})
		return
	}

	if items == nil {
		items = []models.LibraryItem{}
	} else {
		h.populateMangaTitles(c.Request.Context(), items)
	}

	c.JSON(http.StatusOK, items)
}

func (h *LibraryHandler) populateMangaTitles(ctx context.Context, items []models.LibraryItem) {
	if h.catalogClient == nil || len(items) == 0 {
		return
	}

	// One shared deadline for all title lookups, so a dead catalog costs at most one timeout.
	ctx, cancel := context.WithTimeout(ctx, catalogRPCTimeout)
	defer cancel()
	catalogDown := false
	titles := make(map[int64]string, len(items))
	for i := range items {
		title, seen := titles[items[i].MangaID]
		if !seen && !catalogDown {
			resp, err := h.catalogClient.GetManga(ctx, items[i].MangaID)
			if err != nil {
				if c := status.Code(err); c == codes.Unavailable || c == codes.DeadlineExceeded {
					catalogDown = true
				}
			} else if resp.GetManga() != nil {
				title = resp.GetManga().GetTitle()
			}
			titles[items[i].MangaID] = title
		}
		items[i].MangaTitle = title
	}
}

func (h *LibraryHandler) UpdateProgress(c *gin.Context) {
	userID := c.GetInt64("user_id")
	if userID <= 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid authenticated user"})
		return
	}

	mangaIDStr := c.Param("mangaId")
	mangaID, err := strconv.ParseInt(mangaIDStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid manga ID format"})
		return
	}

	if mangaID <= 0 {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid manga id"})
		return
	}

	var req models.UpdateProgressRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "current chapter is required"})
		return
	}

	if req.Status != "" && !models.IsValidLibraryStatus(req.Status) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid library status"})
		return
	}

	manga, err := h.catalogClient.GetManga(c.Request.Context(), mangaID)
	if err != nil {
		writeCatalogError(c, err)
		return
	}
	if *req.CurrentChapter > int(manga.GetManga().GetTotalChapters()) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "current chapter exceeds total chapters"})
		return
	}

	newVersion, savedStatus, err := h.libRepo.UpdateProgressWithStatus(userID, mangaID, *req.CurrentChapter, req.Status)
	if err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "manga not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database error"})
		return
	}

	if h.tcpHub != nil {
		sessionID := c.GetHeader("X-Session-ID")
		h.tcpHub.BroadcastProgress(userID, mangaID, *req.CurrentChapter, newVersion, sessionID)
	}

	c.JSON(http.StatusOK, gin.H{
		"message":         "progress updated",
		"manga_id":        mangaID,
		"status":          savedStatus,
		"current_chapter": *req.CurrentChapter,
		"version":         newVersion,
	})
}

func (h *LibraryHandler) DeleteManga(c *gin.Context) {
	userID := c.GetInt64("user_id")
	if userID <= 0 {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid authenticated user"})
		return
	}

	mangaIDStr := c.Param("mangaId")
	mangaID, err := strconv.ParseInt(mangaIDStr, 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid manga ID format"})
		return
	}

	if mangaID <= 0 {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": "invalid manga id"})
		return
	}

	if err := h.libRepo.DeleteManga(userID, mangaID); err != nil {
		if err == sql.ErrNoRows {
			c.JSON(http.StatusNotFound, gin.H{"error": "manga not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database error"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"message":  "manga deleted",
		"manga_id": mangaID,
	})
}
