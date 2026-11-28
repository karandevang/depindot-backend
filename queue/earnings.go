package queue

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Earnings is a worker's ledger summary, in millionths of a dollar.
// It is derived from the results table: each accepted result carries the
// reward that was credited for it, so changing the price later never
// rewrites past earnings.
type Earnings struct {
	TotalMicros    int64
	Last24hMicros  int64
	Last7dMicros   int64
	Results        int64 // accepted results (tasks the worker was paid for)
	Last24hResults int64
}

// WorkerEarnings sums workerID's credited rewards overall and over rolling
// 24-hour and 7-day windows ending at now.
func WorkerEarnings(db *gorm.DB, workerID uuid.UUID, now time.Time) (Earnings, error) {
	day, week := now.UTC().Add(-24*time.Hour), now.UTC().Add(-7*24*time.Hour)
	var e Earnings
	err := db.Raw(`
SELECT
	COALESCE(SUM(reward_micros), 0)                                       AS total_micros,
	COALESCE(SUM(reward_micros) FILTER (WHERE submitted_at >= ?), 0)      AS last24h_micros,
	COALESCE(SUM(reward_micros) FILTER (WHERE submitted_at >= ?), 0)      AS last7d_micros,
	COUNT(*)                                                              AS results,
	COUNT(*) FILTER (WHERE submitted_at >= ?)                             AS last24h_results
FROM results
WHERE worker_id = ?`, day, week, day, workerID).Row().
		Scan(&e.TotalMicros, &e.Last24hMicros, &e.Last7dMicros, &e.Results, &e.Last24hResults)
	return e, err
}
