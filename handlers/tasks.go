package handlers

import (
	"encoding/base64"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/karanhassan/depindot-mvp/auth"
	"github.com/karanhassan/depindot-mvp/database"
	"github.com/karanhassan/depindot-mvp/models"
)

// CreateTaskRequest represents the request body for creating a task
type CreateTaskRequest struct {
	TaskData  string `json:"task_data" binding:"required"`
	ModelType string `json:"model_type" binding:"required"`
}

// CreateTask handles POST /api/tasks
func CreateTask(c *gin.Context) {
	var req CreateTaskRequest

	// Validate request body
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "Invalid request body",
			"details": err.Error(),
		})
		return
	}

	// Validate task data length (must have some content)
	if len(req.TaskData) < 5 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "task_data must be at least 5 characters",
		})
		return
	}

	// Validate model type
	// image_classification: task_data is a Base64-encoded JPEG/PNG; workers
	// return the top label (e.g. "golden retriever") as result_data.
	validModelTypes := map[string]bool{
		"image_classification": true,
		"text-embedding":       true,
		"image-embedding":      true,
		"text-generation":      true,
	}

	if !validModelTypes[req.ModelType] {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":       "Invalid model_type",
			"valid_types": []string{"image_classification", "text-embedding", "image-embedding", "text-generation"},
		})
		return
	}

	if req.ModelType == "image_classification" {
		if _, err := base64.StdEncoding.DecodeString(req.TaskData); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "task_data must be a Base64-encoded image for image_classification",
			})
			return
		}
	}

	// Create task
	customerID := auth.Customer(c).ID
	task := models.Task{
		TaskData:        req.TaskData,
		ModelType:       req.ModelType,
		Status:          "pending",
		RequiredWorkers: 3,
		CustomerID:      &customerID,
	}

	// Save to database
	if err := database.DB.Create(&task).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "Failed to create task",
			"details": err.Error(),
		})
		return
	}

	// Return success
	c.JSON(http.StatusCreated, gin.H{
		"task_id":    task.ID,
		"status":     task.Status,
		"model_type": task.ModelType,
		"created_at": task.CreatedAt,
		"message":    "Task created successfully",
	})
}

// GetTask handles GET /api/tasks/:id
func GetTask(c *gin.Context) {
	// Get task ID from URL parameter
	idParam := c.Param("id")

	// Parse UUID
	taskID, err := uuid.Parse(idParam)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "Invalid task ID format",
			"details": "Task ID must be a valid UUID",
		})
		return
	}

	// Find the task — only among this customer's tasks (others look like 404)
	var task models.Task
	if err := database.DB.First(&task, "id = ? AND customer_id = ?", taskID, auth.Customer(c).ID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error":   "Task not found",
			"task_id": taskID,
		})
		return
	}

	// Count results for this task
	var resultsCount int64
	database.DB.Model(&models.Result{}).Where("task_id = ?", taskID).Count(&resultsCount)

	// Count verified results
	var verifiedCount int64
	database.DB.Model(&models.Result{}).
		Where("task_id = ? AND is_verified = ?", taskID, true).
		Count(&verifiedCount)

	// Return task details
	c.JSON(http.StatusOK, gin.H{
		"task_id":          task.ID,
		"task_data":        task.TaskData,
		"model_type":       task.ModelType,
		"status":           task.Status,
		"result":           task.ConsensusResult, // agreed answer once verified
		"required_workers": task.RequiredWorkers,
		"results_count":    resultsCount,
		"verified_count":   verifiedCount,
		"created_at":       task.CreatedAt,
		"updated_at":       task.UpdatedAt,
	})
}

// ListTasks handles GET /api/tasks (this customer's 10 most recent tasks)
func ListTasks(c *gin.Context) {
	// Get query parameters
	status := c.DefaultQuery("status", "")

	// Build query
	query := database.DB.Model(&models.Task{}).Where("customer_id = ?", auth.Customer(c).ID)

	// Filter by status if provided
	if status != "" {
		query = query.Where("status = ?", status)
	}

	// Find tasks
	var tasks []models.Task
	if err := query.Order("created_at DESC").Limit(10).Find(&tasks).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error": "Failed to fetch tasks",
		})
		return
	}

	// Return tasks
	c.JSON(http.StatusOK, gin.H{
		"tasks": tasks,
		"count": len(tasks),
	})
}

// GetTaskResults handles GET /api/tasks/:id/results
func GetTaskResults(c *gin.Context) {
	idParam := c.Param("id")
	taskID, err := uuid.Parse(idParam)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid task ID"})
		return
	}

	var task models.Task
	if err := database.DB.First(&task, "id = ? AND customer_id = ?", taskID, auth.Customer(c).ID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Task not found"})
		return
	}

	var results []models.Result
	database.DB.Where("task_id = ?", taskID).Order("submitted_at ASC").Find(&results)

	// Individual worker answers, without worker identities: customers get
	// the output, never who (which phone) produced it.
	type ResultView struct {
		ResultData  string    `json:"result_data"`
		SubmittedAt time.Time `json:"submitted_at"`
		IsVerified  bool      `json:"is_verified"`
		IsCorrect   *bool     `json:"is_correct"` // matches the agreed answer
	}

	views := make([]ResultView, 0, len(results))
	for _, result := range results {
		views = append(views, ResultView{
			ResultData:  result.ResultData,
			SubmittedAt: result.SubmittedAt,
			IsVerified:  result.IsVerified,
			IsCorrect:   result.IsCorrect,
		})
	}

	c.JSON(http.StatusOK, gin.H{
		"task_id":       task.ID,
		"status":        task.Status,
		"result":        task.ConsensusResult,
		"results_count": len(results),
		"required":      task.RequiredWorkers,
		"results":       views,
	})
}

// GetSystemStats handles GET /api/stats
func GetSystemStats(c *gin.Context) {
	var pendingTasks, assignedTasks, processingTasks, verifiedTasks int64

	database.DB.Model(&models.Task{}).Where("status = ?", "pending").Count(&pendingTasks)
	database.DB.Model(&models.Task{}).Where("status = ?", "assigned").Count(&assignedTasks)
	database.DB.Model(&models.Task{}).Where("status = ?", "processing").Count(&processingTasks)
	database.DB.Model(&models.Task{}).Where("status = ?", "verified").Count(&verifiedTasks)

	var totalWorkers, activeWorkers, flaggedWorkers int64

	database.DB.Model(&models.Worker{}).Count(&totalWorkers)
	database.DB.Model(&models.Worker{}).
		Where("last_seen > ?", time.Now().Add(-24*time.Hour)).
		Count(&activeWorkers)
	database.DB.Model(&models.Worker{}).Where("is_flagged = ?", true).Count(&flaggedWorkers)

	var totalResults, verifiedResults int64

	database.DB.Model(&models.Result{}).Count(&totalResults)
	database.DB.Model(&models.Result{}).Where("is_verified = ?", true).Count(&verifiedResults)

	c.JSON(http.StatusOK, gin.H{
		"tasks": gin.H{
			"pending":    pendingTasks,
			"assigned":   assignedTasks,
			"processing": processingTasks,
			"verified":   verifiedTasks,
			"total":      pendingTasks + assignedTasks + processingTasks + verifiedTasks,
		},
		"workers": gin.H{
			"total":      totalWorkers,
			"active_24h": activeWorkers,
			"flagged":    flaggedWorkers,
		},
		"results": gin.H{
			"total":    totalResults,
			"verified": verifiedResults,
		},
		"timestamp": time.Now(),
	})
}
