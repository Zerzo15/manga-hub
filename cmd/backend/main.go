package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mangahub/internal/auth"
	"mangahub/internal/catalog"
	"mangahub/internal/handler"
	"mangahub/internal/repo"
	"mangahub/internal/tcp"
	"mangahub/internal/udp"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"mangahub/internal/ws"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"
	_ "modernc.org/sqlite"
)

func main() {

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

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
		fmt.Println("Error open backend.db: ", err)
		return
	}

	shuttingDown := false
	defer func() {
		if !shuttingDown {
			_ = db.Close()
		}
	}()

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
	defer func() {
		if !shuttingDown {
			_ = catalogClient.Close()
		}
	}()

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
		if !shuttingDown {
			if err := udpServer.Stop(); err != nil {
				fmt.Println("UDP server stop error:", err)
			}
		}
	}()
	udpServer.SetAuthenticator(func(token string) bool {
		_, err := jwtService.ValidateToken(token)
		return err == nil
	})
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

	if err := repo.InitBackendSchema(db); err != nil {
		fmt.Println("Error using schema: ", err)
		return
	}

	fmt.Println("Backend schema ready")

	r := gin.Default()

	wsServer := ws.NewServer()
	wsServer.Start()
	defer func() {
		if !shuttingDown {
			wsServer.Stop()
		}
	}()
	allowAnyOrigin := strings.EqualFold(os.Getenv("MANGAHUB_ALLOW_ANY_ORIGIN"), "true")
	wsHandler := handler.NewWSHandler(wsServer, jwtService, allowAnyOrigin)
	r.GET("/ws", wsHandler.HandleUpgrade)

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
	}

	adminEnv := os.Getenv("ADMIN_USERS")
	if adminEnv == "" {
		adminEnv = "admin"
	}
	adminUsers := handler.ParseAdminUsers(adminEnv)
	authHandler.SetReservedUsernames(adminUsers)
	if adminPassword := os.Getenv("ADMIN_PASSWORD"); adminPassword != "" {
		created, err := handler.SeedAdmins(userRepo, adminUsers, adminPassword)
		if err != nil {
			fmt.Println("Error seeding admin account:", err)
			return
		}
		if len(created) > 0 {
			fmt.Println("Seeded admin account(s):", created)
		}
	} else {
		fmt.Println("WARNING: ADMIN_PASSWORD is not set; no admin account exists and admin names cannot be registered")
	}
	handler.AdminGroup(r, jwtService, adminUsers).POST("/manga/:id/release", catalogHandler.ReleaseChapter)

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

	httpServer := &http.Server{
		Addr:    httpAddr,
		Handler: r,
	}

	serverError := make(chan error, 2)
	go func() {
		fmt.Println("Started TCP on", tcpAddr)

		if err := tcpServer.Start(); err != nil && !errors.Is(err, net.ErrClosed) && !errors.Is(err, tcp.ErrServerClosed) {
			serverError <- fmt.Errorf("TCP server error: %v", err)
		}
	}()

	go func() {
		fmt.Println("Started GIN on", httpAddr)

		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverError <- fmt.Errorf("GIN server error: %v", err)
		}
	}()

	select {
	case <-ctx.Done():
		fmt.Println("Shut down signal received (press Ctrl+C again to force exit)")
		stop()
	case err := <-serverError:
		fmt.Println("Server error", err)
	}
	shuttingDown = true

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer cancel()

	fmt.Println("Shutdown HTTP server")
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		fmt.Println("HTTP shutdown error:", err)
	}

	fmt.Println("Shutdown TCP server")
	if err := tcpServer.Stop(); err != nil {
		fmt.Println("TCP shutdown error:", err)
	}

	fmt.Println("Stopping WebSocket server...")
	wsServer.Stop()

	fmt.Println("Stopping UDP server...")
	if err := udpServer.Stop(); err != nil {
		fmt.Println("UDP shutdown error:", err)
	}

	fmt.Println("Closing catalog gRPC client...")
	if err := catalogClient.Close(); err != nil {
		fmt.Println("Catalog client close error:", err)
	}

	fmt.Println("Closing backend database...")
	if err := db.Close(); err != nil {
		fmt.Println("Database close error:", err)
	}

	fmt.Println("MangaHub shutdown complete")
}
