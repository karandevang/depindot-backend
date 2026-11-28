package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/karanhassan/depindot-mvp/auth"
	"github.com/karanhassan/depindot-mvp/config"
	"github.com/karanhassan/depindot-mvp/database"
	"github.com/karanhassan/depindot-mvp/models"
	"github.com/karanhassan/depindot-mvp/queue"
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

	token, tokenHash, err := auth.NewSecret(auth.WorkerTokenPrefix)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to create worker token"})
		return
	}

	// Check if worker already exists
	var existingWorker models.Worker
	result := database.DB.Where("device_id = ?", req.DeviceID).First(&existingWorker)

	if result.Error == nil {
		// The device ID is shown on screen, so knowing it must not be enough to
		// take over a worker. A token is (re)issued only if the worker has none
		// yet (registered before tokens existed) or the caller proves it holds
		// the current one.
		holdsToken := existingWorker.TokenHash != nil &&
			auth.Hash(auth.BearerToken(c)) == *existingWorker.TokenHash
		if existingWorker.TokenHash != nil && !holdsToken {
			c.JSON(http.StatusConflict, gin.H{
				"error": "Device already registered",
				"hint":  "Register with a new device_id, or send the current worker token",
			})
			return
		}

		existingWorker.LastSeen = time.Now()
		existingWorker.TokenHash = &tokenHash
		if err := database.DB.Save(&existingWorker).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to issue worker token"})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"worker_id":        existingWorker.ID,
			"worker_token":     token,
			"device_id":        existingWorker.DeviceID,
			"reputation_score": existingWorker.ReputationScore,
			"is_flagged":       existingWorker.IsFlagged,
			"total_tasks":      existingWorker.TotalTasks,
			"correct_tasks":    existingWorker.CorrectTasks,
			"message":          "Worker already registered, issued a new token",
		})
		return
	}

	// Create new worker
	worker := models.Worker{
		DeviceID:        req.DeviceID,
		TokenHash:       &tokenHash,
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

	// Return success. worker_token is shown only here — the server keeps a hash.
	c.JSON(http.StatusCreated, gin.H{
		"worker_id":        worker.ID,
		"worker_token":     token,
		"device_id":        worker.DeviceID,
		"reputation_score": worker.ReputationScore,
		"is_flagged":       worker.IsFlagged,
		"message":          "Worker registered successfully",
	})
}

// GetNextTask handles GET /api/worker/next-task (worker token required).
// The worker comes from the token; an optional worker_id query must match it.
func GetNextTask(c *gin.Context) {
	worker := auth.Worker(c)
	workerID := worker.ID
	if !sameWorker(c, c.Query("worker_id"), workerID) {
		return
	}

	if worker.IsFlagged {
		c.JSON(http.StatusForbidden, gin.H{
			"error":  "Worker is flagged and cannot receive tasks",
			"reason": "Low reputation score or failed canary tasks",
		})
		return
	}

	// Update worker last_seen (also when no task is available — the worker is alive)
	worker.LastSeen = time.Now()
	database.DB.Save(&worker)

	// Atomically lease the oldest pending task this worker hasn't answered yet.
	// Optional: only hand out task types this worker can run,
	// e.g. ?model_types=image_classification,text_classification
	// Some of the time (CANARY_RATE) a known-answer canary is served instead;
	// it looks exactly like a normal task to the worker.
	task, err := queue.Claim(database.DB, workerID, parseModelTypes(c.Query("model_types")), config.LeaseTTL(), config.CanaryRate())
	if errors.Is(err, queue.ErrNoTask) {
		c.JSON(http.StatusNotFound, gin.H{
			"message": "No tasks available at the moment",
		})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "Failed to claim task",
			"details": err.Error(),
		})
		return
	}

	// Return task
	c.JSON(http.StatusOK, gin.H{
		"task_id":          task.ID,
		"task_data":        task.TaskData,
		"model_type":       task.ModelType,
		"lease_expires_at": task.LeaseExpiresAt,
		"message":          "Task assigned successfully",
	})
}

// SubmitResultRequest represents result submission
type SubmitResultRequest struct {
	TaskID string `json:"task_id" binding:"required"`
	// Optional: the worker comes from the token; if sent it must match.
	WorkerID   string `json:"worker_id"`
	ResultData string `json:"result_data" binding:"required"`
}

// SubmitResult handles POST /api/worker/submit-result (worker token required)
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

	workerID := auth.Worker(c).ID
	if !sameWorker(c, req.WorkerID, workerID) {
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

	// Save the result and release the lease. The task goes back to "pending"
	// until it has RequiredWorkers results; then the results are verified by
	// majority vote. The reward (WORKER_REWARD_PER_TASK) is recorded now but
	// only counts as earned once the result is verified as correct.
	reward := config.WorkerRewardMicros()
	newResult, resultsCount, newStatus, err := queue.Complete(database.DB, taskID, workerID, req.ResultData, reward)
	if errors.Is(err, queue.ErrLeaseNotHeld) {
		c.JSON(http.StatusConflict, gin.H{
			"error":  "Task is not leased to this worker",
			"reason": "Lease expired and the task was returned to the queue, or it was never assigned to you",
		})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "Failed to submit result",
			"details": err.Error(),
		})
		return
	}

	// Return success, with the worker's updated earnings so the app shows the
	// server's numbers instead of counting locally.
	resp := gin.H{
		"result_id":     newResult.ID,
		"task_id":       taskID,
		"worker_id":     workerID,
		"results_count": resultsCount,
		"required":      task.RequiredWorkers,
		"task_status":   newStatus,
		"reward":        config.MicrosToDollars(newResult.RewardMicros),
		// "pending" until enough results arrive; "verified"/"unresolved" after
		"verification": verificationStatus(newResult),
		"message":      "Result submitted successfully",
	}
	if e, err := queue.WorkerEarnings(database.DB, workerID, time.Now()); err == nil {
		resp["earnings"] = earningsJSON(e)
	}
	c.JSON(http.StatusCreated, resp)
}

// earningsJSON is the earnings block shared by submit-result and worker stats.
func earningsJSON(e queue.Earnings) gin.H {
	return gin.H{
		// Earned = verified correct results only. Pending = awaiting verification.
		"total":           config.MicrosToDollars(e.TotalMicros),
		"pending":         config.MicrosToDollars(e.PendingMicros),
		"pending_tasks":   e.PendingResults,
		"rejected_tasks":  e.RejectedResults,
		"last_24h":        config.MicrosToDollars(e.Last24hMicros),
		"last_7d":         config.MicrosToDollars(e.Last7dMicros),
		"paid_tasks":      e.Results,
		"paid_tasks_24h":  e.Last24hResults,
		"reward_per_task": config.MicrosToDollars(config.WorkerRewardMicros()),
		"currency":        "USD",
	}
}

// GetWorkerStats handles GET /api/worker/:id/stats (worker token required;
// a worker can only read its own stats)
func GetWorkerStats(c *gin.Context) {
	worker := *auth.Worker(c)
	workerID := worker.ID
	if !sameWorker(c, c.Param("id"), workerID) {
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

	earnings, err := queue.WorkerEarnings(database.DB, workerID, time.Now())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":   "Failed to load earnings",
			"details": err.Error(),
		})
		return
	}

	// Return stats
	c.JSON(http.StatusOK, gin.H{
		"earnings":         earningsJSON(earnings),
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

// sameWorker checks an optional worker ID sent by the client against the
// authenticated worker. Empty is fine (the token decides); a different ID gets
// 403 so one worker can't act as, or read, another. Returns false if it responded.
func sameWorker(c *gin.Context, claimed string, authed uuid.UUID) bool {
	if claimed == "" {
		return true
	}
	if id, err := uuid.Parse(claimed); err != nil || id != authed {
		c.JSON(http.StatusForbidden, gin.H{"error": "worker_id does not match the worker token"})
		return false
	}
	return true
}

// verificationStatus describes where a submitted result stands.
func verificationStatus(r models.Result) string {
	switch {
	case !r.IsVerified:
		return "pending"
	case r.IsCorrect == nil:
		return "unresolved"
	case *r.IsCorrect:
		return "correct"
	default:
		return "incorrect"
	}
}
