package catalog

import (
	"context"
	"database/sql"
	"net"
	"strings"
	"testing"

	"mangahub/internal/repo"
	pb "mangahub/proto"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	_ "modernc.org/sqlite"
)

func setupTestCatalogGRPC(t *testing.T) (pb.CatalogServiceClient, func()) {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite memory db: %v", err)
	}

	catalogRepo := repo.NewCatalogRepo(db)
	if err := catalogRepo.InitSchema(); err != nil {
		t.Fatalf("init schema: %v", err)
	}
	if err := catalogRepo.SeedIfEmpty(); err != nil {
		t.Fatalf("seed db: %v", err)
	}

	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	pb.RegisterCatalogServiceServer(grpcServer, NewServer(catalogRepo))

	go func() {
		_ = grpcServer.Serve(lis)
	}()

	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}

	cleanup := func() {
		_ = conn.Close()
		grpcServer.Stop()
		_ = lis.Close()
		_ = db.Close()
	}

	return pb.NewCatalogServiceClient(conn), cleanup
}

func TestSeedCountAndGenres(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	catalogRepo := repo.NewCatalogRepo(db)
	if err := catalogRepo.InitSchema(); err != nil {
		t.Fatal(err)
	}
	if err := catalogRepo.SeedIfEmpty(); err != nil {
		t.Fatal(err)
	}

	items, err := catalogRepo.Search("")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 30 {
		t.Fatalf("expected at least 30 seeded manga, got %d", len(items))
	}

	genreSet := make(map[string]struct{})
	for _, m := range items {
		for _, g := range strings.Split(m.Genres, ",") {
			g = strings.TrimSpace(g)
			if g != "" {
				genreSet[g] = struct{}{}
			}
		}
	}
	if len(genreSet) < 4 {
		t.Fatalf("expected at least 4 genres, got %d (%v)", len(genreSet), genreSet)
	}

	// Second call must not duplicate rows
	if err := catalogRepo.SeedIfEmpty(); err != nil {
		t.Fatal(err)
	}
	itemsAfter, err := catalogRepo.Search("")
	if err != nil {
		t.Fatal(err)
	}
	if len(itemsAfter) != len(items) {
		t.Fatalf("expected idempotent seed count %d, got %d", len(items), len(itemsAfter))
	}
}

func TestInitSchemaMigratesLegacyCatalogColumns(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`
		CREATE TABLE manga (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			author TEXT NOT NULL,
			genre TEXT NOT NULL,
			status TEXT NOT NULL,
			total_chap INTEGER NOT NULL DEFAULT 0,
			description TEXT
		);
		INSERT INTO manga (title, author, genre, status, total_chap, description)
		VALUES ('Existing Manga', 'Existing Author', 'Drama', 'Completed', 12, 'Existing description');
	`)
	if err != nil {
		t.Fatal(err)
	}

	catalogRepo := repo.NewCatalogRepo(db)
	if err := catalogRepo.InitSchema(); err != nil {
		t.Fatalf("migrate legacy schema: %v", err)
	}

	existing, err := catalogRepo.GetByID(1)
	if err != nil {
		t.Fatalf("read migrated manga: %v", err)
	}
	if existing.Genres != "Drama" || existing.TotalChapters != 12 {
		t.Fatalf("legacy data was not preserved: %+v", existing)
	}

	if _, err := db.Exec("DELETE FROM manga"); err != nil {
		t.Fatal(err)
	}
	if err := catalogRepo.SeedIfEmpty(); err != nil {
		t.Fatalf("seed migrated schema: %v", err)
	}
	items, err := catalogRepo.Search("")
	if err != nil {
		t.Fatal(err)
	}
	if len(items) < 30 {
		t.Fatalf("expected migrated schema to accept seed data, got %d manga", len(items))
	}
}

func TestSearchAndGetManga(t *testing.T) {
	client, cleanup := setupTestCatalogGRPC(t)
	defer cleanup()

	ctx := context.Background()

	searchResp, err := client.SearchManga(ctx, &pb.SearchMangaRequest{Query: "Piece"})
	if err != nil {
		t.Fatalf("SearchManga failed: %v", err)
	}
	if len(searchResp.GetItems()) == 0 {
		t.Fatal("expected at least one match for 'Piece'")
	}

	targetID := searchResp.GetItems()[0].GetId()
	getResp, err := client.GetManga(ctx, &pb.GetMangaRequest{Id: targetID})
	if err != nil {
		t.Fatalf("GetManga failed: %v", err)
	}
	if getResp.GetManga().GetTitle() != searchResp.GetItems()[0].GetTitle() {
		t.Fatalf("title mismatch: got %q, want %q", getResp.GetManga().GetTitle(), searchResp.GetItems()[0].GetTitle())
	}
}

func TestGetAndUpdateMangaErrorStatuses(t *testing.T) {
	client, cleanup := setupTestCatalogGRPC(t)
	defer cleanup()

	ctx := context.Background()

	// Missing manga -> NotFound
	_, err := client.GetManga(ctx, &pb.GetMangaRequest{Id: 999999})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound for missing manga, got %v (err=%v)", status.Code(err), err)
	}

	// Invalid ID -> InvalidArgument
	_, err = client.GetManga(ctx, &pb.GetMangaRequest{Id: 0})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for id=0, got %v (err=%v)", status.Code(err), err)
	}

	// Negative chapter count -> InvalidArgument
	_, err = client.UpdateChapters(ctx, &pb.UpdateChaptersRequest{Id: 1, TotalChapters: -5})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected InvalidArgument for negative chapters, got %v (err=%v)", status.Code(err), err)
	}

	// UpdateChapters on missing manga -> NotFound
	_, err = client.UpdateChapters(ctx, &pb.UpdateChaptersRequest{Id: 999999, TotalChapters: 50})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound for updating missing manga, got %v (err=%v)", status.Code(err), err)
	}

	// Valid UpdateChapters
	updResp, err := client.UpdateChapters(ctx, &pb.UpdateChaptersRequest{Id: 1, TotalChapters: 1200})
	if err != nil {
		t.Fatalf("valid UpdateChapters failed: %v", err)
	}
	if updResp.GetManga().GetTotalChapters() != 1200 {
		t.Fatalf("expected total_chapters=1200, got %d", updResp.GetManga().GetTotalChapters())
	}
}
