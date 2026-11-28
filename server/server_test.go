package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/karanhassan/depindot-mvp/admin"
	"github.com/karanhassan/depindot-mvp/database"
	"github.com/karanhassan/depindot-mvp/internal/testdb"
	"github.com/karanhassan/depindot-mvp/models"
)

type api struct {
	t *testing.T
	r *gin.Engine
}

func newAPI(t *testing.T) *api {
	t.Helper()
	gin.SetMode(gin.TestMode)
	database.DB = testdb.Open(t)
	return &api{t: t, r: NewRouter()}
}

// call sends a request and decodes the JSON response body.
func (a *api) call(method, path, token string, body interface{}) (int, map[string]interface{}) {
	a.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	a.r.ServeHTTP(w, req)
	out := map[string]interface{}{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// register a new worker; returns its id and token.
func (a *api) register(deviceID string) (string, string) {
	a.t.Helper()
	code, body := a.call("POST", "/api/worker/register", "", map[string]string{"device_id": deviceID})
	if code != http.StatusCreated {
		a.t.Fatalf("register %s: HTTP %d %v", deviceID, code, body)
	}
	token, _ := body["worker_token"].(string)
	if !strings.HasPrefix(token, "dpw_") {
		a.t.Fatalf("register returned no worker_token: %v", body)
	}
	return body["worker_id"].(string), token
}

func (a *api) customer(name string) string {
	a.t.Helper()
	_, key, err := admin.CreateCustomer(database.DB, name)
	if err != nil {
		a.t.Fatalf("CreateCustomer: %v", err)
	}
	return key
}

var image = base64.StdEncoding.EncodeToString([]byte("fake image bytes"))

func TestWorkerEndpointsRequireAValidToken(t *testing.T) {
	a := newAPI(t)
	id, token := a.register("DPN-AUTHTEST1")

	for _, tc := range []struct{ name, token string }{
		{"no token", ""},
		{"wrong kind of token", "dpk_notaworkertoken"},
		{"unknown token", "dpw_doesnotexist"},
	} {
		if code, _ := a.call("GET", "/api/worker/next-task", tc.token, nil); code != http.StatusUnauthorized {
			t.Errorf("next-task with %s: HTTP %d, want 401", tc.name, code)
		}
		if code, _ := a.call("POST", "/api/worker/submit-result", tc.token,
			map[string]string{"task_id": uuid.NewString(), "result_data": "x"}); code != http.StatusUnauthorized {
			t.Errorf("submit with %s: HTTP %d, want 401", tc.name, code)
		}
		if code, _ := a.call("GET", "/api/worker/"+id+"/stats", tc.token, nil); code != http.StatusUnauthorized {
			t.Errorf("stats with %s: HTTP %d, want 401", tc.name, code)
		}
	}

	// Valid token: authenticated (no task queued -> 404, not 401)
	if code, _ := a.call("GET", "/api/worker/next-task", token, nil); code != http.StatusNotFound {
		t.Fatalf("next-task with valid token: HTTP %d, want 404 (no tasks)", code)
	}
	if code, body := a.call("GET", "/api/worker/"+id+"/stats", token, nil); code != http.StatusOK || body["earnings"] == nil {
		t.Fatalf("own stats: HTTP %d %v", code, body)
	}
}

func TestWorkerCannotActAsAnotherWorker(t *testing.T) {
	a := newAPI(t)
	_, tokenA := a.register("DPN-WORKERAAA")
	idB, _ := a.register("DPN-WORKERBBB")

	if code, _ := a.call("GET", "/api/worker/next-task?worker_id="+idB, tokenA, nil); code != http.StatusForbidden {
		t.Errorf("next-task as B with A's token: HTTP %d, want 403", code)
	}
	if code, _ := a.call("GET", "/api/worker/"+idB+"/stats", tokenA, nil); code != http.StatusForbidden {
		t.Errorf("B's stats with A's token: HTTP %d, want 403", code)
	}
	if code, _ := a.call("POST", "/api/worker/submit-result", tokenA,
		map[string]string{"task_id": uuid.NewString(), "worker_id": idB, "result_data": "x"}); code != http.StatusForbidden {
		t.Errorf("submit as B with A's token: HTTP %d, want 403", code)
	}
}

// The device ID is visible on screen, so it alone must not hand out a token.
func TestReRegisteringNeedsTheCurrentToken(t *testing.T) {
	a := newAPI(t)
	id, oldToken := a.register("DPN-REREGIST1")

	if code, _ := a.call("POST", "/api/worker/register", "", map[string]string{"device_id": "DPN-REREGIST1"}); code != http.StatusConflict {
		t.Fatalf("re-register without token: HTTP %d, want 409", code)
	}
	code, body := a.call("POST", "/api/worker/register", oldToken, map[string]string{"device_id": "DPN-REREGIST1"})
	newToken, _ := body["worker_token"].(string)
	if code != http.StatusOK || body["worker_id"] != id || newToken == "" || newToken == oldToken {
		t.Fatalf("re-register with token: HTTP %d %v; want same worker, new token", code, body)
	}
	if code, _ := a.call("GET", "/api/worker/next-task", oldToken, nil); code != http.StatusUnauthorized {
		t.Fatalf("old token after rotation: HTTP %d, want 401", code)
	}
	if code, _ := a.call("GET", "/api/worker/next-task", newToken, nil); code != http.StatusNotFound {
		t.Fatalf("new token: HTTP %d, want 404 (authenticated, no tasks)", code)
	}
}

// Workers registered before tokens existed get one on their next register.
func TestLegacyWorkerGetsATokenOnce(t *testing.T) {
	a := newAPI(t)
	legacy := models.Worker{DeviceID: "DPN-LEGACYWRK"}
	database.DB.Create(&legacy)

	code, body := a.call("POST", "/api/worker/register", "", map[string]string{"device_id": "DPN-LEGACYWRK"})
	if code != http.StatusOK || body["worker_id"] != legacy.ID.String() || body["worker_token"] == nil {
		t.Fatalf("legacy register: HTTP %d %v; want the same worker with a token", code, body)
	}
	if code, _ := a.call("POST", "/api/worker/register", "", map[string]string{"device_id": "DPN-LEGACYWRK"}); code != http.StatusConflict {
		t.Fatalf("second tokenless register: HTTP %d, want 409", code)
	}
}

func TestTaskEndpointsRequireAPIKeyAndAreScopedPerCustomer(t *testing.T) {
	a := newAPI(t)
	acme, other := a.customer("Acme"), a.customer("Other Co")
	_, workerToken := a.register("DPN-NOTCUSTMR")

	newTask := map[string]string{"task_data": image, "model_type": "image_classification"}
	for _, tok := range []string{"", workerToken, "dpk_unknownkey"} {
		if code, _ := a.call("POST", "/api/tasks", tok, newTask); code != http.StatusUnauthorized {
			t.Errorf("create task with %q: HTTP %d, want 401", tok, code)
		}
	}

	code, body := a.call("POST", "/api/tasks", acme, newTask)
	if code != http.StatusCreated {
		t.Fatalf("create task: HTTP %d %v", code, body)
	}
	taskID := body["task_id"].(string)

	if code, _ := a.call("GET", "/api/tasks/"+taskID, acme, nil); code != http.StatusOK {
		t.Errorf("owner GET task: HTTP %d, want 200", code)
	}
	if code, _ := a.call("GET", "/api/tasks/"+taskID, other, nil); code != http.StatusNotFound {
		t.Errorf("other customer GET task: HTTP %d, want 404", code)
	}
	if code, _ := a.call("GET", "/api/tasks/"+taskID+"/results", other, nil); code != http.StatusNotFound {
		t.Errorf("other customer GET results: HTTP %d, want 404", code)
	}
	if _, body := a.call("GET", "/api/tasks", other, nil); body["count"] != float64(0) {
		t.Errorf("other customer's list = %v, want empty", body)
	}
	if _, body := a.call("GET", "/api/tasks", acme, nil); body["count"] != float64(1) {
		t.Errorf("owner's list = %v, want 1 task", body)
	}
}

// Customer creates a task; three phones answer (two agree); the customer
// sees the agreed answer, never which phones answered; only agreeing
// phones are paid.
func TestEndToEndVerifiedTaskAndPayment(t *testing.T) {
	a := newAPI(t)
	key := a.customer("Acme")
	_, body := a.call("POST", "/api/tasks", key, map[string]string{"task_data": image, "model_type": "image_classification"})
	taskID := body["task_id"].(string)

	answers := []string{`{"label":"golden retriever","confidence":0.8}`, `{"label":"golden retriever","confidence":0.7}`, `{"label":"tennis ball","confidence":0.5}`}
	ids, tokens := make([]string, 3), make([]string, 3)
	for i, ans := range answers {
		ids[i], tokens[i] = a.register("DPN-ENDTOEND" + string(rune('A'+i)))
		code, task := a.call("GET", "/api/worker/next-task?model_types=image_classification", tokens[i], nil)
		if code != http.StatusOK || task["task_id"] != taskID {
			t.Fatalf("worker %d next-task: HTTP %d %v", i, code, task)
		}
		if code, res := a.call("POST", "/api/worker/submit-result", tokens[i], map[string]string{"task_id": taskID, "result_data": ans}); code != http.StatusCreated {
			t.Fatalf("worker %d submit: HTTP %d %v", i, code, res)
		}
	}

	_, task := a.call("GET", "/api/tasks/"+taskID, key, nil)
	if task["status"] != "verified" || task["result"] != "golden retriever" {
		t.Fatalf("customer view = %v; want verified golden retriever", task)
	}
	_, results := a.call("GET", "/api/tasks/"+taskID+"/results", key, nil)
	raw, _ := json.Marshal(results)
	for _, leak := range append(ids, "DPN-ENDTOEND", "worker_id", "device_id") {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("results expose worker identity (%q): %s", leak, raw)
		}
	}

	wantEarned := []float64{0.08, 0.08, 0}
	for i := range ids {
		_, stats := a.call("GET", "/api/worker/"+ids[i]+"/stats", tokens[i], nil)
		e := stats["earnings"].(map[string]interface{})
		if e["total"] != wantEarned[i] || e["pending"] != float64(0) {
			t.Errorf("worker %d earnings = %v, want total %v", i, e, wantEarned[i])
		}
	}
}

func TestCanaryFromTaskRefusesCustomerData(t *testing.T) {
	a := newAPI(t)
	key := a.customer("Acme")
	_, body := a.call("POST", "/api/tasks", key, map[string]string{"task_data": image, "model_type": "image_classification"})
	id := uuid.MustParse(body["task_id"].(string))
	answer := "x"
	database.DB.Model(&models.Task{}).Where("id = ?", id).Updates(map[string]interface{}{"status": "verified", "consensus_result": answer})

	if _, err := admin.CanaryFromTask(database.DB, id); err == nil || !strings.Contains(err.Error(), "customer") {
		t.Fatalf("CanaryFromTask on customer task = %v, want refusal", err)
	}
}
