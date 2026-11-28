package queue

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Earnings is a worker's ledger summary, in millionths of a dollar.
// It is derived from the results table: each result carries the reward
// offered for it, so changing the price later never rewrites past earnings.
//
// Only results verified as correct count as earned. Results still waiting
// for other workers are pending; incorrect or unresolved ones earn nothing.
type Earnings struct {
	TotalMicros     int64 // earned: verified correct
	Last24hMicros   int64
	Last7dMicros    int64
	Results         int64 // paid (verified correct) results
	Last24hResults  int64
	PendingMicros   int64 // awaiting verification
	PendingResults  int64
	RejectedResults int64 // verified incorrect
}

// WorkerEarnings sums workerID's rewards overall and over rolling 24-hour
// and 7-day windows ending at now.
func WorkerEarnings(db *gorm.DB, workerID uuid.UUID, now time.Time) (Earnings, error) {
	day, week := now.UTC().Add(-24*time.Hour), now.UTC().Add(-7*24*time.Hour)
	var e Earnings
	err := db.Raw(`
SELECT
	COALESCE(SUM(reward_micros) FILTER (WHERE is_correct),                      0) AS total_micros,
	COALESCE(SUM(reward_micros) FILTER (WHERE is_correct AND submitted_at >= ?), 0) AS last24h_micros,
	COALESCE(SUM(reward_micros) FILTER (WHERE is_correct AND submitted_at >= ?), 0) AS last7d_micros,
	COUNT(*) FILTER (WHERE is_correct)                                              AS results,
	COUNT(*) FILTER (WHERE is_correct AND submitted_at >= ?)                        AS last24h_results,
	COALESCE(SUM(reward_micros) FILTER (WHERE NOT is_verified),                 0) AS pending_micros,
	COUNT(*) FILTER (WHERE NOT is_verified)                                         AS pending_results,
	COUNT(*) FILTER (WHERE is_verified AND is_correct = false)                      AS rejected_results
FROM results
WHERE worker_id = ?`, day, week, day, workerID).Row().
		Scan(&e.TotalMicros, &e.Last24hMicros, &e.Last7dMicros, &e.Results, &e.Last24hResults,
			&e.PendingMicros, &e.PendingResults, &e.RejectedResults)
	return e, err
}
