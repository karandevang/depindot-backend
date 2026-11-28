// Package queue implements the task queue on top of the Postgres tasks table:
// atomic claims with time-limited leases, lease-checked completion with
// verification, and a reaper that returns expired leases to the queue.
//
// Task lifecycle:
//
//	pending --Claim--> assigned (lease held by one worker)
//	assigned --Complete, results < required--> pending (next worker can take it)
//	assigned --Complete, results >= required--> verify (see verify.go):
//	    majority agrees      -> verified (consensus stored, matching workers paid)
//	    no majority, < max   -> pending with more required workers
//	    no majority at max   -> unresolved (nobody paid)
//	assigned --lease expires, ReapExpired--> pending
//
// Canary tasks (is_canary, known answer) are never leased and stay pending:
// each worker can answer each canary once, and is checked against the answer.
package queue

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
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

// Claim gives workerID its next task, skipping tasks the worker already
// answered. modelTypes, if non-empty, limits the task types.
//
// With probability canaryRate it first tries a canary the worker hasn't
// answered; otherwise (or if there is none) it leases the oldest pending
// normal task for ttl. The lease is a single UPDATE over a FOR UPDATE SKIP
// LOCKED subquery, so concurrent callers never receive the same task.
// Canaries are shared, so they aren't leased, but the returned task carries a
// lease expiry either way so the worker can't tell them apart.
func Claim(db *gorm.DB, workerID uuid.UUID, modelTypes []string, ttl time.Duration, canaryRate float64) (*models.Task, error) {
	if canaryRate > 0 && rand.Float64() < canaryRate {
		task, err := claimCanary(db, workerID, modelTypes, ttl)
		if !errors.Is(err, ErrNoTask) {
			return task, err
		}
	}
	return claimNormal(db, workerID, modelTypes, ttl)
}

func typeFilter(modelTypes []string, args []interface{}) (string, []interface{}) {
	if len(modelTypes) == 0 {
		return "", args
	}
	return "AND model_type IN ?", append(args, modelTypes)
}

func claimNormal(db *gorm.DB, workerID uuid.UUID, modelTypes []string, ttl time.Duration) (*models.Task, error) {
	now := time.Now().UTC()
	filter, args := typeFilter(modelTypes, []interface{}{workerID, now.Add(ttl), now, workerID})

	sql := strings.Replace(`
UPDATE tasks
SET status = 'assigned', assigned_worker_id = ?, lease_expires_at = ?, updated_at = ?
WHERE id = (
	SELECT id FROM tasks
	WHERE status = 'pending' AND is_canary = false
	  AND id NOT IN (SELECT task_id FROM results WHERE worker_id = ?)
	  TYPE_FILTER
	ORDER BY created_at ASC
	LIMIT 1
	FOR UPDATE SKIP LOCKED
)
RETURNING *`, "TYPE_FILTER", filter, 1)

	var tasks []models.Task
	if err := db.Raw(sql, args...).Scan(&tasks).Error; err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, ErrNoTask
	}
	return &tasks[0], nil
}

func claimCanary(db *gorm.DB, workerID uuid.UUID, modelTypes []string, ttl time.Duration) (*models.Task, error) {
	filter, args := typeFilter(modelTypes, []interface{}{workerID})
	sql := strings.Replace(`
SELECT * FROM tasks
WHERE is_canary = true AND status = 'pending'
  AND id NOT IN (SELECT task_id FROM results WHERE worker_id = ?)
  TYPE_FILTER
ORDER BY random()
LIMIT 1`, "TYPE_FILTER", filter, 1)

	var tasks []models.Task
	if err := db.Raw(sql, args...).Scan(&tasks).Error; err != nil {
		return nil, err
	}
	if len(tasks) == 0 {
		return nil, ErrNoTask
	}
	// Not stored: only so the response looks like a normal leased task
	expires := time.Now().UTC().Add(ttl)
	tasks[0].LeaseExpiresAt = &expires
	return &tasks[0], nil
}

// Complete records workerID's result for taskID and releases the lease.
// The worker must hold the task's lease (canaries need no lease: any worker
// may answer each canary once). A lease that has expired but not yet been
// reaped is still honoured, since no one else has the task.
//
// rewardMicros is stored on the result; it only counts as earned once the
// result is verified correct (see WorkerEarnings). When the task reaches its
// required number of results, they are verified in the same transaction.
//
// Returns the saved result (with its verification state), the task's total
// result count, and the task's new status.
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
		if !task.IsCanary &&
			(task.Status != "assigned" || task.AssignedWorkerID == nil || *task.AssignedWorkerID != workerID) {
			return ErrLeaseNotHeld
		}

		result = models.Result{
			TaskID:       taskID,
			WorkerID:     workerID,
			RewardMicros: rewardMicros,
			ResultData:   resultData,
			SubmittedAt:  time.Now().UTC(),
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.Result{}).Where("task_id = ?", taskID).Count(&count).Error; err != nil {
			return err
		}

		if task.IsCanary {
			status = task.Status // stays pending for the next worker
			return checkCanary(tx, &task, &result)
		}

		if count < int64(task.RequiredWorkers) {
			status = "pending"
			return releaseLease(tx, taskID, "pending")
		}
		if err := releaseLease(tx, taskID, "processing"); err != nil {
			return err
		}
		var err error
		if status, err = verifyTask(tx, taskID); err != nil {
			return err
		}
		// Reload: verification may have just marked this result
		return tx.First(&result, "id = ?", result.ID).Error
	})
	return result, count, status, err
}

func releaseLease(tx *gorm.DB, taskID uuid.UUID, status string) error {
	return tx.Model(&models.Task{}).Where("id = ?", taskID).Updates(map[string]interface{}{
		"status":             status,
		"assigned_worker_id": nil,
		"lease_expires_at":   nil,
	}).Error
}

// ReapExpired returns every assigned task whose lease has expired to pending.
// Assigned tasks with no lease at all (left over from before leases existed)
// are treated as expired. Returns how many tasks were requeued.
func ReapExpired(db *gorm.DB, now time.Time) (int64, error) {
	res := db.Model(&models.Task{}).
		Where("status = ? AND is_canary = false AND (lease_expires_at IS NULL OR lease_expires_at < ?)", "assigned", now.UTC()).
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
