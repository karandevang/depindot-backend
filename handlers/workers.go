package handlers

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/karanhassan/depindot-mvp/database"
	"github.com/karanhassan/depindot-mvp/models"
)

// RegisterWorkerRequest represents worker registration request
type RegisterWorkerRequest struct {
	DeviceID string `json:"device_id" binding:"required"`
}

// RegisterWorker handles POST /api/worker/register
func RegisterWorker(c *gin.Context) {
	var req RegisterWorkerRequest

	// Validate request
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "Invalid request body",
			"details": err.Error(),
		})
		return
	}

	// Validate device ID length
	if len(req.DeviceID) < 5 {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "device_id must be at least 5 characters",
		})
		return
	}

	// Check if worker already exists
	var existingWorker models.Worker
	result := database.DB.Where("device_id = ?", req.DeviceID).First(&existingWorker)

	if result.Error == nil {
		// Worker exists - update last_seen
		existingWorker.LastSeen = time.Now()
		database.DB.Save(&existingWorker)

		c.JSON(http.StatusOK, gin.H{
			"worker_id":        existingWorker.ID,
			"device_id":        existingWorker.DeviceID,
			"reputation_score": existingWorker.ReputationScore,
			"is_flagged":       existingWorker.IsFlagged,
			"total_tasks":      existingWorker.TotalTasks,
			"correct_tasks":    existingWorker.CorrectTasks,
			"message":          "Worker already registered, updated last_seen",
		})
		return
	}

	// Create new worker
	worker := models.Worker{
		DeviceID:        req.DeviceID,
		ReputationScore: 100,
		IsFlagged:       false,
		TotalTasks:      0,
		CorrectTasks:    0,
		LastSeen:        time.Now(),
	}

	if err := database.DB.Create(&worker).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "Failed to register worker",
			"details": err.Error(),
		})
		return
	}

	// Return success
	c.JSON(http.StatusCreated, gin.H{
		"worker_id":        worker.ID,
		"device_id":        worker.DeviceID,
		"reputation_score": worker.ReputationScore,
		"is_flagged":       worker.IsFlagged,
		"message":          "Worker registered successfully",
	})
}

// GetNextTask handles GET /api/worker/next-task?worker_id=xxx
func GetNextTask(c *gin.Context) {
	// Get worker_id from query parameter
	workerIDStr := c.Query("worker_id")
	if workerIDStr == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "worker_id query parameter is required",
		})
		return
	}

	// Parse worker ID
	workerID, err := uuid.Parse(workerIDStr)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid worker_id format",
		})
		return
	}

	// Verify worker exists and is not flagged
	var worker models.Worker
	if err := database.DB.First(&worker, "id = ?", workerID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "Worker not found",
		})
		return
	}

	if worker.IsFlagged {
		c.JSON(http.StatusForbidden, gin.H{
			"error":  "Worker is flagged and cannot receive tasks",
			"reason": "Low reputation score or failed canary tasks",
		})
		return
	}

	// Find a task that:
	// 1. Status is "pending"
	// 2. Worker hasn't worked on this task yet
	// 3. Task doesn't have enough results yet

	// Optional: only hand out task types this worker can run,
	// e.g. ?model_types=image_classification,text_classification
	query := database.DB.Where("status = ?", "pending").
		Where("id NOT IN (?)",
			database.DB.Table("results").
				Select("task_id").
				Where("worker_id = ?", workerID),
		)
	if types := parseModelTypes(c.Query("model_types")); len(types) > 0 {
		query = query.Where("model_type IN ?", types)
	}

	var task models.Task
	err = query.Order("created_at ASC").First(&task).Error

	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"message": "No tasks available at the moment",
		})
		return
	}

	// Update task status to "assigned" (only if still pending)
	database.DB.Model(&task).
		Where("id = ? AND status = ?", task.ID, "pending").
		Update("status", "assigned")

	// Update worker last_seen
	worker.LastSeen = time.Now()
	database.DB.Save(&worker)

	// Return task
	c.JSON(http.StatusOK, gin.H{
		"task_id":    task.ID,
		"task_data":  task.TaskData,
		"model_type": task.ModelType,
		"message":    "Task assigned successfully",
	})
}

// SubmitResultRequest represents result submission
type SubmitResultRequest struct {
	TaskID     string `json:"task_id" binding:"required"`
	WorkerID   string `json:"worker_id" binding:"required"`
	ResultData string `json:"result_data" binding:"required"`
}

// SubmitResult handles POST /api/worker/submit-result
func SubmitResult(c *gin.Context) {
	var req SubmitResultRequest

	// Validate request
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   "Invalid request body",
			"details": err.Error(),
		})
		return
	}

	// Parse IDs
	taskID, err := uuid.Parse(req.TaskID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid task_id format",
		})
		return
	}

	workerID, err := uuid.Parse(req.WorkerID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid worker_id format",
		})
		return
	}

	// Verify task exists
	var task models.Task
	if err := database.DB.First(&task, "id = ?", taskID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "Task not found",
		})
		return
	}

	// Verify worker exists
	var worker models.Worker
	if err := database.DB.First(&worker, "id = ?", workerID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "Worker not found",
		})
		return
	}

	// Check if worker already submitted result for this task
	var existingResult models.Result
	result := database.DB.Where("task_id = ? AND worker_id = ?", taskID, workerID).
		First(&existingResult)

	if result.Error == nil {
		c.JSON(http.StatusConflict, gin.H{
			"error":     "Worker already submitted result for this task",
			"result_id": existingResult.ID,
		})
		return
	}

	// Validate result_data is not empty (short labels like "ox" are valid)
	if strings.TrimSpace(req.ResultData) == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "result_data must not be empty",
		})
		return
	}

	// Create result
	newResult := models.Result{
		TaskID:      taskID,
		WorkerID:    workerID,
		ResultData:  req.ResultData,
		IsVerified:  false,
		SubmittedAt: time.Now(),
	}

	if err := database.DB.Create(&newResult).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "Failed to submit result",
			"details": err.Error(),
		})
		return
	}

	// Update task status to "processing" if it was "assigned"
	if task.Status == "assigned" {
		database.DB.Model(&task).Update("status", "processing")
	}

	// TODO: Trigger verification (Day 5)
	// For now, just count results
	var resultsCount int64
	database.DB.Model(&models.Result{}).Where("task_id = ?", taskID).Count(&resultsCount)

	// Return success
	c.JSON(http.StatusCreated, gin.H{
		"result_id":     newResult.ID,
		"task_id":       taskID,
		"worker_id":     workerID,
		"results_count": resultsCount,
		"required":      task.RequiredWorkers,
		"message":       "Result submitted successfully",
	})
}

// GetWorkerStats handles GET /api/worker/:id/stats
func GetWorkerStats(c *gin.Context) {
	// Get worker ID from URL
	idParam := c.Param("id")

	workerID, err := uuid.Parse(idParam)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "Invalid worker ID format",
		})
		return
	}

	// Find worker
	var worker models.Worker
	if err := database.DB.First(&worker, "id = ?", workerID).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "Worker not found",
		})
		return
	}

	// Count total results
	var totalResults int64
	database.DB.Model(&models.Result{}).Where("worker_id = ?", workerID).Count(&totalResults)

	// Count verified results
	var verifiedResults int64
	database.DB.Model(&models.Result{}).
		Where("worker_id = ? AND is_verified = ?", workerID, true).
		Count(&verifiedResults)

	// Calculate accuracy
	var accuracy float64
	if worker.TotalTasks > 0 {
		accuracy = float64(worker.CorrectTasks) / float64(worker.TotalTasks) * 100
	}

	// Return stats
	c.JSON(http.StatusOK, gin.H{
		"worker_id":        worker.ID,
		"device_id":        worker.DeviceID,
		"reputation_score": worker.ReputationScore,
		"is_flagged":       worker.IsFlagged,
		"total_tasks":      worker.TotalTasks,
		"correct_tasks":    worker.CorrectTasks,
		"accuracy":         accuracy,
		"total_results":    totalResults,
		"verified_results": verifiedResults,
		"last_seen":        worker.LastSeen,
		"member_since":     worker.CreatedAt,
	})
}

// parseModelTypes splits a comma-separated model_types query value,
// dropping blanks: "image_classification, ,x" -> ["image_classification","x"].
func parseModelTypes(raw string) []string {
	var types []string
	for _, t := range strings.Split(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			types = append(types, t)
		}
	}
	return types
}
