package main

import (
	"database/sql"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"mangahub/internal/catalog"
	"mangahub/internal/repo"
	pb "mangahub/proto"

	"github.com/joho/godotenv"
	"google.golang.org/grpc"
	_ "modernc.org/sqlite"
)

func main() {

	if err := godotenv.Load(); err != nil {
		fmt.Println("No .env file loaded, using existing environment variables")
	}

	dbPath := os.Getenv("CATALOG_DB_PATH")
	if dbPath == "" {
		dbPath = "./internal/database/catalog.db"
	}

	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		fmt.Println("Error creating database directory:", err)
		return
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		fmt.Println("Error opening catalog.db:", err)
		return
	}
	defer db.Close()

	catalogRepo := repo.NewCatalogRepo(db)

	if err := catalogRepo.InitSchema(); err != nil {
		fmt.Println("Error initializing schema:", err)
		return
	}

	if err := catalogRepo.SeedIfEmpty(); err != nil {
		fmt.Println("Error seeding catalog:", err)
		return
	}

	addr := os.Getenv("CATALOG_GRPC_ADDR")
	if addr == "" {
		addr = ":9092"
	}

	lis, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Println("Error listening on gRPC address:", err)
		return
	}

	grpcServer := grpc.NewServer()
	pb.RegisterCatalogServiceServer(grpcServer, catalog.NewServer(catalogRepo))

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		fmt.Println("\nShutting down gRPC Catalog Service...")
		grpcServer.GracefulStop()
	}()

	fmt.Println("gRPC Catalog Service listening on", addr)
	if err := grpcServer.Serve(lis); err != nil {
		fmt.Println("gRPC server error:", err)
	}
}
