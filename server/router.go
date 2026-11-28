// Package server builds the HTTP router, shared by cmd/server and tests.
package server

import (
	"github.com/gin-gonic/gin"

	"github.com/karanhassan/depindot-mvp/auth"
	"github.com/karanhassan/depindot-mvp/database"
	"github.com/karanhassan/depindot-mvp/handlers"
)

// NewRouter registers every route. It uses database.DB, so connect first.
func NewRouter() *gin.Engine {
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
		// Task endpoints — customer API key required; scoped to that customer
		tasks := api.Group("/tasks", auth.RequireCustomer(database.DB))
		tasks.POST("", handlers.CreateTask)
		tasks.GET("/:id", handlers.GetTask)
		tasks.GET("", handlers.ListTasks)
		tasks.GET("/:id/results", handlers.GetTaskResults)

		// Worker endpoints — register is open (it issues the token);
		// everything else needs the worker token
		api.POST("/worker/register", handlers.RegisterWorker)
		worker := api.Group("/worker", auth.RequireWorker(database.DB))
		worker.GET("/next-task", handlers.GetNextTask)
		worker.POST("/submit-result", handlers.SubmitResult)
		worker.GET("/:id/stats", handlers.GetWorkerStats)

		api.GET("/stats", handlers.GetSystemStats)
	}
	return router
}
