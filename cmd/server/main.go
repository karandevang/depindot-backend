package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/karanhassan/depindot-mvp/config"
	"github.com/karanhassan/depindot-mvp/database"
	"github.com/karanhassan/depindot-mvp/queue"
	"github.com/karanhassan/depindot-mvp/server"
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

	// Verify tasks that collected enough results before verification existed
	if n, err := queue.VerifyReady(database.DB); err != nil {
		log.Println("⚠️  Verification sweep failed:", err)
	} else {
		log.Printf("✅ Verification: %d waiting task(s) verified at startup, canary rate %.0f%%\n", n, config.CanaryRate()*100)
	}

	// Setup graceful shutdown
	setupGracefulShutdown()

	// Initialize Gin router with all routes
	router := server.NewRouter()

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
