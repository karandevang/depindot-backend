package queue

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/karanhassan/depindot-mvp/models"
)

// answer has worker claim its next task (which must be wantTask) and submit data.
func answer(t *testing.T, db *gorm.DB, worker, wantTask uuid.UUID, data string) (models.Result, string) {
	t.Helper()
	task, err := Claim(db, worker, nil, time.Minute, 0)
	if err != nil || task.ID != wantTask {
		t.Fatalf("Claim = %v, %v; want task %s", task, err, wantTask)
	}
	res, _, status, err := Complete(db, wantTask, worker, data, 80_000)
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	return res, status
}

func loadWorker(t *testing.T, db *gorm.DB, id uuid.UUID) models.Worker {
	t.Helper()
	var w models.Worker
	if err := db.First(&w, "id = ?", id).Error; err != nil {
		t.Fatalf("load worker: %v", err)
	}
	return w
}

func earned(t *testing.T, db *gorm.DB, id uuid.UUID) Earnings {
	t.Helper()
	e, err := WorkerEarnings(db, id, time.Now())
	if err != nil {
		t.Fatalf("WorkerEarnings: %v", err)
	}
	return e
}

func TestResultLabel(t *testing.T) {
	cases := map[string]string{
		`{"label":"Golden Retriever","confidence":0.9,"top":[]}`: "golden retriever",
		`  envelope `:              "envelope",           // plain label from older apps
		`{"confidence":0.2}`:       `{"confidence":0.2}`, // no label field: compare whole string
		`{"label":"  Band Aid  "}`: "band aid",
	}
	for in, want := range cases {
		if got := ResultLabel(in); got != want {
			t.Errorf("ResultLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

// 2 of 3 agree: task verified with their answer; only they are paid; the
// odd one out loses reputation. JSON and plain answers compare on the label.
func TestMajorityVerifiesAndPaysOnlyAgreeingWorkers(t *testing.T) {
	db := testDB(t)
	id := newTask(t, db, 3, time.Now())
	a, b, odd := newWorker(t, db), newWorker(t, db), newWorker(t, db)

	if _, s := answer(t, db, a, id, `{"label":"Envelope","confidence":0.6}`); s != "pending" {
		t.Fatalf("after 1st result status = %s, want pending", s)
	}
	answer(t, db, odd, id, `{"label":"ox","confidence":0.4}`)
	resB, status := answer(t, db, b, id, "envelope ")
	if status != "verified" {
		t.Fatalf("status = %s, want verified", status)
	}
	if !resB.IsVerified || resB.IsCorrect == nil || !*resB.IsCorrect {
		t.Fatalf("last submit's result should come back verified correct: %+v", resB)
	}
	task := taskStatus(t, db, id)
	if task.ConsensusResult == nil || *task.ConsensusResult != "Envelope" {
		t.Fatalf("consensus = %v, want Envelope (first spelling)", task.ConsensusResult)
	}

	for _, w := range []uuid.UUID{a, b} {
		if e := earned(t, db, w); e.TotalMicros != 80_000 || e.Results != 1 || e.PendingResults != 0 {
			t.Fatalf("agreeing worker earnings = %+v, want $0.08 paid", e)
		}
		if wk := loadWorker(t, db, w); wk.TotalTasks != 1 || wk.CorrectTasks != 1 || wk.ReputationScore != 100 {
			t.Fatalf("agreeing worker = %+v, want 1/1 correct, reputation 100", wk)
		}
	}
	if e := earned(t, db, odd); e.TotalMicros != 0 || e.RejectedResults != 1 || e.PendingResults != 0 {
		t.Fatalf("odd worker earnings = %+v, want nothing paid, 1 rejected", e)
	}
	if wk := loadWorker(t, db, odd); wk.CorrectTasks != 0 || wk.ReputationScore != 90 {
		t.Fatalf("odd worker = %+v, want reputation 90", wk)
	}
}

// A 3-way split sends the task to 2 more workers; then a 3-of-5 majority wins.
func TestSplitAsksMoreWorkersThenVerifies(t *testing.T) {
	db := testDB(t)
	id := newTask(t, db, 3, time.Now())
	ws := []uuid.UUID{newWorker(t, db), newWorker(t, db), newWorker(t, db), newWorker(t, db), newWorker(t, db)}

	answer(t, db, ws[0], id, "cat")
	answer(t, db, ws[1], id, "dog")
	if _, s := answer(t, db, ws[2], id, "fox"); s != "pending" {
		t.Fatalf("after 3-way split status = %s, want pending", s)
	}
	if task := taskStatus(t, db, id); task.RequiredWorkers != 5 {
		t.Fatalf("required workers = %d, want 5", task.RequiredWorkers)
	}
	if e := earned(t, db, ws[0]); e.PendingResults != 1 || e.TotalMicros != 0 {
		t.Fatalf("split results should stay pending, got %+v", e)
	}
	answer(t, db, ws[3], id, "cat")
	if _, s := answer(t, db, ws[4], id, "cat"); s != "verified" {
		t.Fatalf("status = %s, want verified", s)
	}
	if c := taskStatus(t, db, id).ConsensusResult; c == nil || *c != "cat" {
		t.Fatalf("consensus = %v, want cat", c)
	}
	if e := earned(t, db, ws[0]); e.Results != 1 {
		t.Fatalf("first cat answer should now be paid, got %+v", e)
	}
	if e := earned(t, db, ws[1]); e.RejectedResults != 1 {
		t.Fatalf("dog answer should be rejected, got %+v", e)
	}
}

// Still no majority with the maximum number of workers: unresolved, nobody
// paid, nobody's reputation touched.
func TestSplitAtMaximumIsUnresolved(t *testing.T) {
	db := testDB(t)
	id := newTask(t, db, 3, time.Now())
	labels := []string{"a", "b", "c", "d", "e"}
	ws := make([]uuid.UUID, len(labels))
	var status string
	for i, l := range labels {
		ws[i] = newWorker(t, db)
		_, status = answer(t, db, ws[i], id, l)
	}
	if status != "unresolved" || taskStatus(t, db, id).Status != "unresolved" {
		t.Fatalf("status = %s, want unresolved", status)
	}
	for _, w := range ws {
		if e := earned(t, db, w); e.TotalMicros != 0 || e.PendingResults != 0 || e.RejectedResults != 0 {
			t.Fatalf("unresolved earnings = %+v, want nothing paid, pending or rejected", e)
		}
		if wk := loadWorker(t, db, w); wk.TotalTasks != 0 || wk.ReputationScore != 100 {
			t.Fatalf("unresolved should not touch reputation: %+v", wk)
		}
	}
}

func newCanary(t *testing.T, db *gorm.DB, answer string) uuid.UUID {
	t.Helper()
	c := models.Task{
		TaskData: "aGVsbG8=", ModelType: "image_classification", Status: "pending",
		RequiredWorkers: 1, IsCanary: true, CanaryAnswer: &answer,
	}
	if err := db.Create(&c).Error; err != nil {
		t.Fatalf("create canary: %v", err)
	}
	return c.ID
}

// Canaries look like normal leased tasks to the worker, are graded against
// the known answer, pay only if right, and stay available for other workers.
func TestCanaryGradesEachWorkerAndStaysAvailable(t *testing.T) {
	db := testDB(t)
	canary := newCanary(t, db, "Envelope")
	honest, cheat := newWorker(t, db), newWorker(t, db)

	for _, w := range []uuid.UUID{honest, cheat} {
		task, err := Claim(db, w, nil, time.Minute, 1) // rate 1: always try a canary
		if err != nil || task.ID != canary {
			t.Fatalf("Claim = %v, %v; want canary", task, err)
		}
		if task.LeaseExpiresAt == nil {
			t.Fatalf("canary must carry a lease expiry like any task")
		}
	}
	if s := taskStatus(t, db, canary); s.Status != "pending" || s.AssignedWorkerID != nil {
		t.Fatalf("canary should not be leased: status=%s worker=%v", s.Status, s.AssignedWorkerID)
	}

	good, _, status, err := Complete(db, canary, honest, `{"label":"envelope"}`, 80_000)
	if err != nil || status != "pending" || good.IsCorrect == nil || !*good.IsCorrect {
		t.Fatalf("honest canary = %+v, %s, %v; want correct, task still pending", good, status, err)
	}
	bad, _, _, err := Complete(db, canary, cheat, `{"label":"random guess"}`, 80_000)
	if err != nil || bad.IsCorrect == nil || *bad.IsCorrect {
		t.Fatalf("cheat canary = %+v, %v; want incorrect", bad, err)
	}

	if e := earned(t, db, honest); e.TotalMicros != 80_000 {
		t.Fatalf("honest earnings = %+v, want $0.08", e)
	}
	if e := earned(t, db, cheat); e.TotalMicros != 0 || e.RejectedResults != 1 {
		t.Fatalf("cheat earnings = %+v, want nothing", e)
	}
	if wk := loadWorker(t, db, cheat); wk.ReputationScore != 90 {
		t.Fatalf("cheat reputation = %d, want 90", wk.ReputationScore)
	}
	// Each worker gets each canary once; with nothing else queued, no task
	if _, err := Claim(db, honest, nil, time.Minute, 1); !errors.Is(err, ErrNoTask) {
		t.Fatalf("second canary claim = %v, want ErrNoTask", err)
	}
}

// Canaries are never served when the rate is 0, and normal work is served
// when a worker has answered every canary.
func TestCanaryRateAndFallback(t *testing.T) {
	db := testDB(t)
	canary := newCanary(t, db, "x")
	normal := newTask(t, db, 3, time.Now())
	w := newWorker(t, db)

	task, err := Claim(db, w, nil, time.Minute, 0)
	if err != nil || task.ID != normal {
		t.Fatalf("rate 0 Claim = %v, %v; want the normal task", task, err)
	}
	Complete(db, normal, w, "x", 80_000)

	w2 := newWorker(t, db)
	Complete(db, canary, w2, "x", 80_000) // w2 has done the only canary
	if task, err := Claim(db, w2, nil, time.Minute, 1); err != nil || task.ID != normal {
		t.Fatalf("rate 1 with canaries used up = %v, %v; want the normal task", task, err)
	}
}

// Failing canaries repeatedly drops reputation below 30, which flags the worker.
func TestFailingCanariesFlagsWorker(t *testing.T) {
	db := testDB(t)
	cheat := newWorker(t, db)
	for i := 0; i < 8; i++ { // 100 - 8*10 = 20 < 30
		c := newCanary(t, db, fmt.Sprintf("answer-%d", i))
		if _, _, _, err := Complete(db, c, cheat, "wrong", 80_000); err != nil {
			t.Fatalf("Complete canary %d: %v", i, err)
		}
	}
	if wk := loadWorker(t, db, cheat); !wk.IsFlagged || wk.ReputationScore != 20 {
		t.Fatalf("worker = %+v, want flagged with reputation 20", wk)
	}
}

// Tasks that got all their results before verification existed are
// verified by the startup sweep.
func TestVerifyReadyBackfillsOldTasks(t *testing.T) {
	db := testDB(t)
	id := newTask(t, db, 3, time.Now())
	ws := []uuid.UUID{newWorker(t, db), newWorker(t, db), newWorker(t, db)}
	for i, w := range ws {
		label := "envelope"
		if i == 2 {
			label = "ox"
		}
		db.Create(&models.Result{TaskID: id, WorkerID: w, ResultData: label, RewardMicros: 80_000, SubmittedAt: time.Now()})
	}
	db.Model(&models.Task{}).Where("id = ?", id).Update("status", "processing")

	n, err := VerifyReady(db)
	if err != nil || n != 1 {
		t.Fatalf("VerifyReady = %d, %v; want 1", n, err)
	}
	if task := taskStatus(t, db, id); task.Status != "verified" || *task.ConsensusResult != "envelope" {
		t.Fatalf("task = %s %v, want verified envelope", task.Status, task.ConsensusResult)
	}
	if e := earned(t, db, ws[0]); e.TotalMicros != 80_000 {
		t.Fatalf("backfilled worker earnings = %+v, want $0.08", e)
	}
	if n, _ := VerifyReady(db); n != 0 {
		t.Fatalf("second sweep verified %d, want 0", n)
	}
}
