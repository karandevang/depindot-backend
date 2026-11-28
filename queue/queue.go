// Package queue implements the task queue on top of the Postgres tasks table:
// atomic claims with time-limited leases, lease-checked completion, and a
// reaper that returns expired leases to the queue.
//
// Task lifecycle:
//
//	pending --Claim--> assigned (lease held by one worker)
//	assigned --Complete, results < required--> pending (next worker can take it)
//	assigned --Complete, results >= required--> processing (awaiting verification)
//	assigned --lease expires, ReapExpired--> pending
package queue

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/karanhassan/depindot-mvp/models"
)

var (
	// ErrNoTask means no pending task matched for this worker.
	ErrNoTask = errors.New("no task available")
	// ErrLeaseNotHeld means the task isn't currently leased to this worker
	// (its lease expired and was reaped or re-claimed, or it was never claimed).
	ErrLeaseNotHeld = errors.New("task is not leased to this worker")
)

// Claim leases the oldest pending task to workerID for ttl, skipping tasks the
// worker already answered. modelTypes, if non-empty, limits the task types.
//
// It is a single UPDATE over a FOR UPDATE SKIP LOCKED subquery, so concurrent
// callers never receive the same task and never block on each other.
func Claim(db *gorm.DB, workerID uuid.UUID, modelTypes []string, ttl time.Duration) (*models.Task, error) {
	now := time.Now().UTC()
	args := []interface{}{workerID, now.Add(ttl), now, workerID}

	typeFilter := ""
	if len(modelTypes) > 0 {
		typeFilter = "AND model_type IN ?"
		args = append(args, modelTypes)
	}

	sql := strings.Replace(`
UPDATE tasks
SET status = 'assigned', assigned_worker_id = ?, lease_expires_at = ?, updated_at = ?
WHERE id = (
	SELECT id FROM tasks
	WHERE status = 'pending'
	  AND id NOT IN (SELECT task_id FROM results WHERE worker_id = ?)
	  TYPE_FILTER
	ORDER BY created_at ASC
	LIMIT 1
	FOR UPDATE SKIP LOCKED
)
RETURNING *`, "TYPE_FILTER", typeFilter, 1)

	var tasks []models.Task
	if err := db.Raw(sql, args...).Scan(&tasks).Error; err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, ErrNoTask
	}
	return &tasks[0], nil
}

// Complete records workerID's result for taskID and releases the lease.
// The worker must hold the task's lease. A lease that has expired but not yet
// been reaped is still honoured, since no one else has the task.
//
// rewardMicros is credited to the worker on the saved result (see WorkerEarnings).
//
// Returns the saved result, the task's total result count, and the task's
// new status ("pending" if it needs more results, "processing" if it has enough).
func Complete(db *gorm.DB, taskID, workerID uuid.UUID, resultData string, rewardMicros int64) (models.Result, int64, string, error) {
	var (
		result models.Result
		count  int64
		status string
	)
	err := db.Transaction(func(tx *gorm.DB) error {
		var task models.Task
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&task, "id = ?", taskID).Error; err != nil {
			return err
		}
		if task.Status != "assigned" || task.AssignedWorkerID == nil || *task.AssignedWorkerID != workerID {
			return ErrLeaseNotHeld
		}

		result = models.Result{
			TaskID:       taskID,
			WorkerID:     workerID,
			RewardMicros: rewardMicros,
			ResultData:  resultData,
			SubmittedAt: time.Now().UTC(),
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}

		if err := tx.Model(&models.Result{}).Where("task_id = ?", taskID).Count(&count).Error; err != nil {
			return err
		}
		status = "pending"
		if count >= int64(task.RequiredWorkers) {
			status = "processing"
		}

		return tx.Model(&models.Task{}).Where("id = ?", taskID).Updates(map[string]interface{}{
			"status":             status,
			"assigned_worker_id": nil,
			"lease_expires_at":   nil,
		}).Error
	})
	return result, count, status, err
}

// ReapExpired returns every assigned task whose lease has expired to pending.
// Assigned tasks with no lease at all (left over from before leases existed)
// are treated as expired. Returns how many tasks were requeued.
func ReapExpired(db *gorm.DB, now time.Time) (int64, error) {
	res := db.Model(&models.Task{}).
		Where("status = ? AND (lease_expires_at IS NULL OR lease_expires_at < ?)", "assigned", now.UTC()).
		Updates(map[string]interface{}{
			"status":             "pending",
			"assigned_worker_id": nil,
			"lease_expires_at":   nil,
		})
	return res.RowsAffected, res.Error
}

// StartReaper runs ReapExpired every interval until ctx is cancelled.
func StartReaper(ctx context.Context, db *gorm.DB, interval time.Duration) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				n, err := ReapExpired(db, time.Now())
				if err != nil {
					log.Println("⚠️  Lease reaper failed:", err)
				} else if n > 0 {
					log.Printf("♻️  Lease reaper: returned %d expired task(s) to the queue\n", n)
				}
			}
		}
	}()
}
