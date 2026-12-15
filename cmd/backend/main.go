package main

import (
	"database/sql"
	"fmt"
	"mangahub/internal/auth"
	"mangahub/internal/catalog"
	"mangahub/internal/handler"
	"mangahub/internal/repo"
	"mangahub/internal/tcp"
	"mangahub/internal/udp"
	"os"
	"path/filepath"

	"mangahub/internal/ws"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	_ "modernc.org/sqlite"
)

func main() {
	// Load variables from the project .env file when it exists.
	// Existing environment variables take precedence over .env values.
	if err := godotenv.Load(); err != nil {
		fmt.Println("No .env file loaded, using existing environment variables")
	}

	jwtService, err := auth.NewJWTService()
	if err != nil {
		fmt.Println("JWT configuration error:", err)
		return
	}

	dbPath := os.Getenv("BACKEND_DB_PATH")
	if dbPath == "" {
		dbPath = "./internal/database/backend.db"
	}

	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		fmt.Println("Error creating database: ", err)
		return
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		fmt.Println("Error open database: ", err)
		return
	}

	defer db.Close()

	if err := db.Ping(); err != nil {
		fmt.Println("Error connecting to database:", err)
		return
	}

	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		fmt.Println("Error enabling foreign keys:", err)
		return
	}

	tcpAddr := os.Getenv("MANGAHUB_TCP_ADDR")
	if tcpAddr == "" {
		tcpAddr = os.Getenv("TCP_ADDR")
	}
	if tcpAddr == "" {
		tcpAddr = ":9090"
	}
	tcpServer := tcp.NewServer(tcpAddr, jwtService)

	//allow tcp server and gin to working asynchronously
	go func() {
		if err := tcpServer.Start(); err != nil {
			fmt.Println("TCP server error:", err)
		}
	}()

	userRepo := repo.NewUserRepo(db)
	libRepo := repo.NewLibraryRepo(db)

	catalogAddr := os.Getenv("CATALOG_GRPC_ADDR")
	if catalogAddr == "" {
		catalogAddr = "localhost:9092"
	}

	catalogClient, err := catalog.NewClient(catalogAddr)
	if err != nil {
		fmt.Println("Catalog client error:", err)
		return
	}
	defer catalogClient.Close()

	catalogHandler := handler.NewCatalogHandler(catalogClient)

	udpAddr := os.Getenv("MANGAHUB_UDP_ADDR")
	if udpAddr == "" {
		udpAddr = ":9091"
	}

	udpServer := udp.NewServer(udpAddr)
	if err := udpServer.Start(); err != nil {
		fmt.Println("UDP server error:", err)
		return
	}
	defer func() {
		if err := udpServer.Stop(); err != nil {
			fmt.Println("UDP server stop error:", err)
		}
	}()
	catalogHandler.SetUDPServer(udpServer)
	fmt.Println("UDP server listening on:", udpServer.Addr())
	authHandler := handler.NewAuthHandler(userRepo, jwtService)
	libHandler := handler.NewLibraryHandler(libRepo, tcpServer, catalogClient)

	var version string
	err = db.QueryRow("SELECT sqlite_version()").Scan(&version)
	if err != nil {
		fmt.Println("Database error:", err)
		return
	}

	fmt.Println("Connected to backend.db! SQLite version:", version)

	schema := `
	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL UNIQUE,
		password TEXT NOT NULL,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	CREATE TABLE IF NOT EXISTS user_library (
		user_id INTEGER NOT NULL,
		manga_id INTEGER NOT NULL,
		status TEXT NOT NULL,
		current_chap INTEGER DEFAULT 0,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		version INTEGER DEFAULT 1,
		PRIMARY KEY (user_id, manga_id),
		FOREIGN KEY (user_id) REFERENCES users(id)
	);
	`

	if _, err := db.Exec(schema); err != nil {
		fmt.Println("Error using schema: ", err)
		return
	}

	fmt.Println("Created table!")

	r := gin.Default()

	wsHub := ws.NewHub()
	wsHub.Start()
	wsHub.RegisterRoutes(r, jwtService)

	r.GET("/api/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok"})
	})

	auth := r.Group("/api/auth")
	{
		auth.POST("/register", authHandler.Register)
		auth.POST("/login", authHandler.Login)
	}

	api := r.Group("/api")
	api.Use(handler.AuthMiddleware(jwtService))
	{
		api.GET("/library", libHandler.GetLibrary)
		api.POST("/library", libHandler.AddToLibrary)
		api.PUT("/library/:mangaId/progress", libHandler.UpdateProgress)
		api.DELETE("/library/:mangaId", libHandler.DeleteManga)

		api.GET("/manga", catalogHandler.SearchManga)
		api.GET("/manga/:id", catalogHandler.GetManga)
		api.POST("/admin/manga/:id/release", catalogHandler.ReleaseChapter)
	}

	httpAddr := os.Getenv("MANGAHUB_HTTP_ADDR")
	if httpAddr == "" {
		httpAddr = os.Getenv("HTTP_ADDR")
	}
	if httpAddr == "" {
		httpAddr = os.Getenv("GIN_ADDR")
	}
	if httpAddr == "" {
		httpAddr = ":8080"
	}
	fmt.Println("Starting Gin on", httpAddr)
	if err := r.Run(httpAddr); err != nil {
		fmt.Println("Failed to start gin server:", err)
	}
}
