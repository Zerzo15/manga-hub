package catalog

import (
	"context"
	"database/sql"
	"errors"

	"mangahub/internal/models"
	"mangahub/internal/repo"
	pb "mangahub/proto"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	pb.UnimplementedCatalogServiceServer
	catalogRepo *repo.CatalogRepository
}

func NewServer(catalogRepo *repo.CatalogRepository) *Server {
	return &Server{catalogRepo: catalogRepo}
}

func toProtoManga(m *models.Manga) *pb.Manga {
	return &pb.Manga{
		Id:            m.ID,
		Title:         m.Title,
		Author:        m.Author,
		Genres:        m.Genres,
		Status:        m.Status,
		TotalChapters: int32(m.TotalChapters),
		Description:   m.Description,
	}
}

func (s *Server) SearchManga(ctx context.Context, req *pb.SearchMangaRequest) (*pb.SearchMangaResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request cannot be nil")
	}

	items, err := s.catalogRepo.Search(req.GetQuery())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to search manga: %v", err)
	}

	respItems := make([]*pb.Manga, 0, len(items))
	for i := range items {
		respItems = append(respItems, toProtoManga(&items[i]))
	}

	return &pb.SearchMangaResponse{Items: respItems}, nil
}

func (s *Server) GetManga(ctx context.Context, req *pb.GetMangaRequest) (*pb.GetMangaResponse, error) {
	if req == nil || req.GetId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "id must be a positive integer")
	}

	m, err := s.catalogRepo.GetByID(req.GetId())
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "manga with id %d not found", req.GetId())
		}
		return nil, status.Errorf(codes.Internal, "failed to fetch manga: %v", err)
	}

	return &pb.GetMangaResponse{Manga: toProtoManga(m)}, nil
}

func (s *Server) UpdateChapters(ctx context.Context, req *pb.UpdateChaptersRequest) (*pb.UpdateChaptersResponse, error) {
	if req == nil || req.GetId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "id must be a positive integer")
	}
	if req.GetTotalChapters() < 0 {
		return nil, status.Error(codes.InvalidArgument, "total_chapters cannot be negative")
	}

	m, err := s.catalogRepo.UpdateChapters(req.GetId(), int(req.GetTotalChapters()))
	if err != nil {
		switch {
		case errors.Is(err, repo.ErrInvalidChapters):
			return nil, status.Error(codes.InvalidArgument, err.Error())
		case errors.Is(err, sql.ErrNoRows):
			return nil, status.Errorf(codes.NotFound, "manga with id %d not found", req.GetId())
		default:
			return nil, status.Errorf(codes.Internal, "failed to update chapters: %v", err)
		}
	}

	return &pb.UpdateChaptersResponse{Manga: toProtoManga(m)}, nil
}
