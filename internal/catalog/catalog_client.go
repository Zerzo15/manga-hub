package catalog

import (
	"context"
	pb "mangahub/proto"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type Client struct {
	conn    *grpc.ClientConn
	service pb.CatalogServiceClient
}

const defaultTimeout = 3 * time.Second

func NewClient(address string) (*Client, error) {
	conn, err := grpc.NewClient(
		address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		return nil, err
	}

	return &Client{
		conn:    conn,
		service: pb.NewCatalogServiceClient(conn),
	}, nil
}

func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Client) SearchManga(ctx context.Context, query string) (*pb.SearchMangaResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	return c.service.SearchManga(ctx, &pb.SearchMangaRequest{Query: query})
}

func (c *Client) GetManga(ctx context.Context, id int64) (*pb.GetMangaResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	return c.service.GetManga(ctx, &pb.GetMangaRequest{Id: id})
}

func (c *Client) UpdateChapters(ctx context.Context, id int64, totalChapters int32) (*pb.UpdateChaptersResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()
	return c.service.UpdateChapters(ctx, &pb.UpdateChaptersRequest{
		Id:            id,
		TotalChapters: totalChapters,
	})
}
