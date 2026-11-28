package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/karanhassan/depindot-mvp/config"
	"github.com/karanhassan/depindot-mvp/database"
	"github.com/karanhassan/depindot-mvp/handlers"
	"github.com/karanhassan/depindot-mvp/queue"
)

func main() {
	// Load environment
	config.LoadEnv()

	// Connect to database
	database.Connect()
	database.Migrate()
	database.Seed()
	database.SeedImageTasks()

	// Task leases: sweep once now (frees tasks stuck from a previous run),
	// then keep returning expired leases to the queue in the background.
	leaseTTL, reapEvery := config.LeaseTTL(), config.LeaseReapInterval()
	if n, err := queue.ReapExpired(database.DB, time.Now()); err != nil {
		log.Println("⚠️  Initial lease sweep failed:", err)
	} else {
		log.Printf("♻️  Leases: TTL %s, reaper every %s, %d stale task(s) requeued at startup\n", leaseTTL, reapEvery, n)
	}
	queue.StartReaper(context.Background(), database.DB, reapEvery)

	// Setup graceful shutdown
	setupGracefulShutdown()

	// Initialize Gin router
	router := gin.Default()

	// ===== HEALTH & INFO ENDPOINTS =====
	router.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"status":   "healthy",
			"message":  "DepinDot MVP is running!",
			"version":  "1.0.0",
			"database": "connected",
		})
	})

	router.GET("/db-info", func(c *gin.Context) {
		sqlDB, _ := database.DB.DB()
		stats := sqlDB.Stats()

		c.JSON(200, gin.H{
			"connections": gin.H{
				"open":     stats.OpenConnections,
				"in_use":   stats.InUse,
				"idle":     stats.Idle,
				"max_open": stats.MaxOpenConnections,
			},
		})
	})

	// ===== API ROUTES =====
	api := router.Group("/api")
	{
		// Task endpoints
		api.POST("/tasks", handlers.CreateTask)
		api.GET("/tasks/:id", handlers.GetTask)
		api.GET("/tasks", handlers.ListTasks)
		api.GET("/tasks/:id/results", handlers.GetTaskResults)

		// Worker endpoints
		api.POST("/worker/register", handlers.RegisterWorker)
		api.GET("/worker/next-task", handlers.GetNextTask)
		api.POST("/worker/submit-result", handlers.SubmitResult)
		api.GET("/worker/:id/stats", handlers.GetWorkerStats)

		api.GET("/stats", handlers.GetSystemStats)
	}

	// Get port
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	// Print banner
	printBanner(port)

	// Start server
	router.Run(":" + port)
}

func printBanner(port string) {
	fmt.Println("╔════════════════════════════════════════╗")
	fmt.Println("║     🚀 DepinDot MVP Server Started    ║")
	fmt.Println("╚════════════════════════════════════════╝")
	fmt.Printf("📍 Server running on port %s\n\n", port)

	fmt.Println("📋 Available Endpoints:")
	fmt.Println("  Health & Info:")
	fmt.Printf("    GET  http://localhost:%s/health\n", port)
	fmt.Printf("    GET  http://localhost:%s/db-info\n\n", port)

	fmt.Println("  Tasks:")
	fmt.Printf("    POST http://localhost:%s/api/tasks\n", port)
	fmt.Printf("    GET  http://localhost:%s/api/tasks/:id\n", port)
	fmt.Printf("    GET  http://localhost:%s/api/tasks\n\n", port)

	fmt.Println("  Workers:")
	fmt.Printf("    POST http://localhost:%s/api/worker/register\n", port)
	fmt.Printf("    GET  http://localhost:%s/api/worker/next-task?worker_id=xxx\n", port)
	fmt.Printf("    POST http://localhost:%s/api/worker/submit-result\n", port)
	fmt.Printf("    GET  http://localhost:%s/api/worker/:id/stats\n\n", port)

	fmt.Println("Press Ctrl+C to stop")
	fmt.Println("════════════════════════════════════════")
}

func setupGracefulShutdown() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt, syscall.SIGTERM)

	go func() {
		<-c
		fmt.Println("\n🛑 Shutting down gracefully...")
		database.Close()
		os.Exit(0)
	}()
}
