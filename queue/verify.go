package queue

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/karanhassan/depindot-mvp/models"
)

// MaxWorkers caps how many workers a task is sent to while looking for a
// majority. A 3-way split asks 2 more workers (3 -> 5); still no majority
// at 5 means the task is unresolved.
const MaxWorkers = 5

// ResultLabel is the answer a result is compared on: the "label" field of
// the JSON the app sends, or the whole (trimmed) string for plain results
// from older app versions. Compared case-insensitively.
func ResultLabel(resultData string) string {
	var parsed struct {
		Label *string `json:"label"`
	}
	if err := json.Unmarshal([]byte(resultData), &parsed); err == nil && parsed.Label != nil {
		return normalise(*parsed.Label)
	}
	return normalise(resultData)
}

func normalise(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// verifyTask runs majority vote over all results of a task that has reached
// its required count. Results matching a strict majority are marked correct
// (and so become paid); the others incorrect. Worker reputations are updated.
// Returns the task's new status: "verified", "pending" (more workers needed)
// or "unresolved". Must run inside the transaction that holds the task lock.
func verifyTask(tx *gorm.DB, taskID uuid.UUID) (string, error) {
	var task models.Task
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&task, "id = ?", taskID).Error; err != nil {
		return "", err
	}
	var results []models.Result
	if err := tx.Where("task_id = ?", taskID).Order("submitted_at ASC").Find(&results).Error; err != nil {
		return "", err
	}

	votes := map[string]int{}
	original := map[string]string{} // normalised label -> first spelling seen
	for _, r := range results {
		l := ResultLabel(r.ResultData)
		votes[l]++
		if _, ok := original[l]; !ok {
			original[l] = strings.TrimSpace(firstLabel(r.ResultData))
		}
	}
	winner, top := "", 0
	for l, n := range votes {
		if n > top || (n == top && l < winner) { // deterministic on ties
			winner, top = l, n
		}
	}

	now := time.Now().UTC()
	if top*2 > len(results) {
		for i := range results {
			correct := ResultLabel(results[i].ResultData) == winner
			if err := markResult(tx, &results[i], &correct, now); err != nil {
				return "", err
			}
		}
		consensus := original[winner]
		return "verified", tx.Model(&models.Task{}).Where("id = ?", taskID).Updates(map[string]interface{}{
			"status":           "verified",
			"consensus_result": consensus,
		}).Error
	}

	// No majority yet: ask more workers if allowed
	if task.RequiredWorkers < MaxWorkers {
		more := task.RequiredWorkers + 2
		if more > MaxWorkers {
			more = MaxWorkers
		}
		return "pending", tx.Model(&models.Task{}).Where("id = ?", taskID).Updates(map[string]interface{}{
			"status":           "pending",
			"required_workers": more,
		}).Error
	}

	// Still split at the maximum: nobody can be judged right, nobody is paid,
	// reputations are left alone.
	for i := range results {
		if err := markResult(tx, &results[i], nil, now); err != nil {
			return "", err
		}
	}
	return "unresolved", tx.Model(&models.Task{}).Where("id = ?", taskID).Update("status", "unresolved").Error
}

// checkCanary grades a result on a canary task against its known answer.
func checkCanary(tx *gorm.DB, task *models.Task, result *models.Result) error {
	if task.CanaryAnswer == nil {
		return markResult(tx, result, nil, time.Now().UTC())
	}
	correct := ResultLabel(result.ResultData) == normalise(*task.CanaryAnswer)
	return markResult(tx, result, &correct, time.Now().UTC())
}

// markResult records a verdict on a result (nil = could not be judged) and,
// for a real verdict, updates the worker's reputation (which can flag it).
func markResult(tx *gorm.DB, r *models.Result, correct *bool, at time.Time) error {
	r.IsVerified, r.IsCorrect, r.VerifiedAt = true, correct, &at
	if err := tx.Model(&models.Result{}).Where("id = ?", r.ID).Updates(map[string]interface{}{
		"is_verified": true,
		"is_correct":  correct,
		"verified_at": at,
	}).Error; err != nil {
		return err
	}
	if correct == nil {
		return nil
	}
	var w models.Worker
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&w, "id = ?", r.WorkerID).Error; err != nil {
		return err
	}
	w.UpdateReputation(*correct)
	return tx.Model(&models.Worker{}).Where("id = ?", w.ID).Updates(map[string]interface{}{
		"total_tasks":      w.TotalTasks,
		"correct_tasks":    w.CorrectTasks,
		"reputation_score": w.ReputationScore,
		"is_flagged":       w.IsFlagged,
	}).Error
}

func firstLabel(resultData string) string {
	var parsed struct {
		Label *string `json:"label"`
	}
	if err := json.Unmarshal([]byte(resultData), &parsed); err == nil && parsed.Label != nil {
		return *parsed.Label
	}
	return resultData
}

// VerifyReady verifies tasks that already have enough results but were never
// verified (stuck in "processing" from before verification existed).
// Returns how many tasks it processed.
func VerifyReady(db *gorm.DB) (int, error) {
	var ids []uuid.UUID
	if err := db.Raw(`
SELECT t.id FROM tasks t
WHERE t.status = 'processing' AND t.is_canary = false
  AND (SELECT COUNT(*) FROM results r WHERE r.task_id = t.id) >= t.required_workers`).
		Scan(&ids).Error; err != nil {
		return 0, err
	}
	for _, id := range ids {
		if err := db.Transaction(func(tx *gorm.DB) error {
			_, err := verifyTask(tx, id)
			return err
		}); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}
