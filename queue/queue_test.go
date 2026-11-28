package queue

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/karanhassan/depindot-mvp/models"
)

// testDB connects with the DB_* settings from ../.env (or the environment) and
// works inside a fresh, throwaway schema that is dropped when the test ends,
// so the real tables are never touched. Skips when no database is configured.
func testDB(t *testing.T) *gorm.DB {
	t.Helper()
	_ = godotenv.Load("../.env")
	if os.Getenv("DB_HOST") == "" {
		t.Skip("DB_HOST not set; skipping Postgres-backed queue tests")
	}
	base := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=disable",
		os.Getenv("DB_HOST"), os.Getenv("DB_PORT"), os.Getenv("DB_USER"),
		os.Getenv("DB_PASSWORD"), os.Getenv("DB_NAME"))
	quiet := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}

	admin, err := gorm.Open(postgres.Open(base), quiet)
	if err != nil {
		t.Skipf("cannot connect to Postgres: %v", err)
	}
	schema := "queue_test_" + uuid.NewString()[:8]
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		admin.Exec("DROP SCHEMA " + schema + " CASCADE")
		if sqlDB, err := admin.DB(); err == nil {
			sqlDB.Close()
		}
	})

	db, err := gorm.Open(postgres.Open(base+" search_path="+schema), quiet)
	if err != nil {
		t.Fatalf("open test schema: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	if err := db.AutoMigrate(&models.Task{}, &models.Worker{}, &models.Result{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func newWorker(t *testing.T, db *gorm.DB) uuid.UUID {
	t.Helper()
	w := models.Worker{DeviceID: "DPN-" + uuid.NewString()[:9], LastSeen: time.Now()}
	if err := db.Create(&w).Error; err != nil {
		t.Fatalf("create worker: %v", err)
	}
	return w.ID
}

func newTask(t *testing.T, db *gorm.DB, required int, createdAt time.Time) uuid.UUID {
	t.Helper()
	task := models.Task{
		TaskData: "aGVsbG8=", ModelType: "image_classification",
		Status: "pending", RequiredWorkers: required, CreatedAt: createdAt,
	}
	if err := db.Create(&task).Error; err != nil {
		t.Fatalf("create task: %v", err)
	}
	return task.ID
}

func taskStatus(t *testing.T, db *gorm.DB, id uuid.UUID) models.Task {
	t.Helper()
	var task models.Task
	if err := db.First(&task, "id = ?", id).Error; err != nil {
		t.Fatalf("load task: %v", err)
	}
	return task
}

func TestClaimSetsLeaseAndServesOldestFirst(t *testing.T) {
	db := testDB(t)
	w := newWorker(t, db)
	now := time.Now()
	newer := newTask(t, db, 3, now)
	older := newTask(t, db, 3, now.Add(-time.Minute))

	got, err := Claim(db, w, nil, time.Minute)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if got.ID != older {
		t.Fatalf("claimed %s, want oldest task %s", got.ID, older)
	}
	if got.Status != "assigned" || got.AssignedWorkerID == nil || *got.AssignedWorkerID != w || got.LeaseExpiresAt == nil {
		t.Fatalf("lease not set: status=%s worker=%v expires=%v", got.Status, got.AssignedWorkerID, got.LeaseExpiresAt)
	}
	if left := time.Until(*got.LeaseExpiresAt); left < 50*time.Second || left > 70*time.Second {
		t.Fatalf("lease expires in %s, want ~1m", left)
	}
	if s := taskStatus(t, db, newer).Status; s != "pending" {
		t.Fatalf("newer task status = %s, want pending", s)
	}
}

func TestClaimFiltersModelTypes(t *testing.T) {
	db := testDB(t)
	w := newWorker(t, db)
	text := models.Task{TaskData: "hello world", ModelType: "text-embedding", Status: "pending", RequiredWorkers: 3}
	db.Create(&text)

	if _, err := Claim(db, w, []string{"image_classification"}, time.Minute); !errors.Is(err, ErrNoTask) {
		t.Fatalf("Claim with image filter = %v, want ErrNoTask", err)
	}
	got, err := Claim(db, w, []string{"text-embedding"}, time.Minute)
	if err != nil || got.ID != text.ID {
		t.Fatalf("Claim with text filter = %v, %v; want task %s", got, err, text.ID)
	}
}

// Many workers racing for fewer tasks: each task goes to exactly one worker.
func TestConcurrentClaimsNeverDoubleAssign(t *testing.T) {
	db := testDB(t)
	const tasks, workers = 5, 20
	for i := 0; i < tasks; i++ {
		newTask(t, db, 3, time.Now().Add(time.Duration(i)*time.Second))
	}
	ids := make([]uuid.UUID, workers)
	for i := range ids {
		ids[i] = newWorker(t, db)
	}

	var (
		mu      sync.Mutex
		claimed = map[uuid.UUID]uuid.UUID{} // task -> worker
		dupes   []string
		wg      sync.WaitGroup
		start   = make(chan struct{})
	)
	for _, w := range ids {
		wg.Add(1)
		go func(w uuid.UUID) {
			defer wg.Done()
			<-start
			task, err := Claim(db, w, nil, time.Minute)
			if errors.Is(err, ErrNoTask) {
				return
			}
			if err != nil {
				t.Errorf("Claim: %v", err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if prev, ok := claimed[task.ID]; ok {
				dupes = append(dupes, fmt.Sprintf("task %s to %s and %s", task.ID, prev, w))
			}
			claimed[task.ID] = w
		}(w)
	}
	close(start)
	wg.Wait()

	if len(dupes) > 0 {
		t.Fatalf("double-assigned: %v", dupes)
	}
	if len(claimed) != tasks {
		t.Fatalf("%d tasks claimed, want all %d", len(claimed), tasks)
	}
}

// The core lease guarantee: a worker that takes a task and never submits
// does not keep it — the task goes back in the queue for someone else.
func TestExpiredLeaseIsRequeuedForAnotherWorker(t *testing.T) {
	db := testDB(t)
	slow, other := newWorker(t, db), newWorker(t, db)
	id := newTask(t, db, 3, time.Now())

	if _, err := Claim(db, slow, nil, time.Second); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if _, err := Claim(db, other, nil, time.Minute); !errors.Is(err, ErrNoTask) {
		t.Fatalf("task should be leased; other worker got err=%v", err)
	}

	// Not yet expired: nothing to reap.
	if n, _ := ReapExpired(db, time.Now()); n != 0 {
		t.Fatalf("reaped %d before expiry, want 0", n)
	}
	// After expiry the reaper puts it back.
	if n, err := ReapExpired(db, time.Now().Add(2*time.Second)); err != nil || n != 1 {
		t.Fatalf("ReapExpired = %d, %v; want 1", n, err)
	}
	if task := taskStatus(t, db, id); task.Status != "pending" || task.AssignedWorkerID != nil || task.LeaseExpiresAt != nil {
		t.Fatalf("after reap: status=%s worker=%v expires=%v; want pending with no lease", task.Status, task.AssignedWorkerID, task.LeaseExpiresAt)
	}

	got, err := Claim(db, other, nil, time.Minute)
	if err != nil || got.ID != id {
		t.Fatalf("other worker Claim = %v, %v; want requeued task %s", got, err, id)
	}

	// The slow worker's late submit is rejected: it no longer holds the lease.
	if _, _, _, err := Complete(db, id, slow, "late", 80_000); !errors.Is(err, ErrLeaseNotHeld) {
		t.Fatalf("late Complete = %v, want ErrLeaseNotHeld", err)
	}
}

// Tasks stuck in "assigned" from before leases existed have no expiry; the
// reaper treats them as expired.
func TestReapFreesLegacyAssignedTasksWithoutLease(t *testing.T) {
	db := testDB(t)
	id := newTask(t, db, 3, time.Now())
	db.Model(&models.Task{}).Where("id = ?", id).Update("status", "assigned")

	if n, err := ReapExpired(db, time.Now()); err != nil || n != 1 {
		t.Fatalf("ReapExpired = %d, %v; want 1", n, err)
	}
	if s := taskStatus(t, db, id).Status; s != "pending" {
		t.Fatalf("status = %s, want pending", s)
	}
}

// A task needing 3 results is handed to 3 different workers in turn, then
// leaves the queue; no worker gets the same task twice.
func TestCompleteRequeuesUntilRequiredResults(t *testing.T) {
	db := testDB(t)
	id := newTask(t, db, 3, time.Now())
	workers := []uuid.UUID{newWorker(t, db), newWorker(t, db), newWorker(t, db)}

	for i, w := range workers {
		if _, err := Claim(db, w, nil, time.Minute); err != nil {
			t.Fatalf("worker %d Claim: %v", i, err)
		}
		_, count, status, err := Complete(db, id, w, "label", 80_000)
		if err != nil {
			t.Fatalf("worker %d Complete: %v", i, err)
		}
		wantStatus := "pending"
		if i == len(workers)-1 {
			wantStatus = "processing"
		}
		if count != int64(i+1) || status != wantStatus {
			t.Fatalf("after worker %d: count=%d status=%s; want %d %s", i, count, status, i+1, wantStatus)
		}
		// The same worker can't pick the task up again.
		if _, err := Claim(db, w, nil, time.Minute); !errors.Is(err, ErrNoTask) {
			t.Fatalf("worker %d re-Claim = %v, want ErrNoTask", i, err)
		}
	}
	if task := taskStatus(t, db, id); task.AssignedWorkerID != nil || task.LeaseExpiresAt != nil {
		t.Fatalf("lease not cleared: worker=%v expires=%v", task.AssignedWorkerID, task.LeaseExpiresAt)
	}
}

func TestCompleteRejectsWorkerWithoutLease(t *testing.T) {
	db := testDB(t)
	holder, stranger := newWorker(t, db), newWorker(t, db)
	id := newTask(t, db, 3, time.Now())

	// Never claimed: no one may submit.
	if _, _, _, err := Complete(db, id, holder, "x", 80_000); !errors.Is(err, ErrLeaseNotHeld) {
		t.Fatalf("Complete on unclaimed task = %v, want ErrLeaseNotHeld", err)
	}
	if _, err := Claim(db, holder, nil, time.Minute); err != nil {
		t.Fatalf("Claim: %v", err)
	}
	// Claimed by someone else.
	if _, _, _, err := Complete(db, id, stranger, "x", 80_000); !errors.Is(err, ErrLeaseNotHeld) {
		t.Fatalf("Complete by stranger = %v, want ErrLeaseNotHeld", err)
	}
	var results int64
	db.Model(&models.Result{}).Count(&results)
	if results != 0 {
		t.Fatalf("%d results saved by rejected submits, want 0", results)
	}
}

// Earnings come from the reward stored on each accepted result, summed over
// rolling windows; sub-cent rewards add up exactly.
func TestWorkerEarningsSumsCreditedRewards(t *testing.T) {
	db := testDB(t)
	w, other := newWorker(t, db), newWorker(t, db)

	pay := func(worker uuid.UUID, reward int64) uuid.UUID {
		newTask(t, db, 3, time.Now())
		// Complete whichever task the worker is handed (the oldest it hasn't answered)
		task, err := Claim(db, worker, nil, time.Minute)
		if err != nil {
			t.Fatalf("Claim: %v", err)
		}
		res, _, _, err := Complete(db, task.ID, worker, "label", reward)
		if err != nil {
			t.Fatalf("Complete: %v", err)
		}
		return res.ID
	}
	pay(w, 80_000)        // $0.08 now
	pay(w, 1_500)         // $0.0015 now
	old := pay(w, 80_000) // $0.08, moved to 3 days ago below
	pay(other, 999_000)   // someone else's earnings must not count
	db.Model(&models.Result{}).Where("id = ?", old).Update("submitted_at", time.Now().Add(-72*time.Hour))

	e, err := WorkerEarnings(db, w, time.Now())
	if err != nil {
		t.Fatalf("WorkerEarnings: %v", err)
	}
	want := Earnings{TotalMicros: 161_500, Last24hMicros: 81_500, Last7dMicros: 161_500, Results: 3, Last24hResults: 2}
	if e != want {
		t.Fatalf("earnings = %+v, want %+v", e, want)
	}

	none, err := WorkerEarnings(db, newWorker(t, db), time.Now())
	if err != nil || none != (Earnings{}) {
		t.Fatalf("new worker earnings = %+v, %v; want zero", none, err)
	}
}
