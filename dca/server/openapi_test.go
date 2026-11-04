// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

const testOpenAPIToken = "synthetic-dca-instance-token-0123456789abcdef"

func newTestOpenAPI(t *testing.T) (*openAPI, *gin.Engine) {
	t.Helper()
	a, err := newOpenAPI(withTestDatakitDB(t), testOpenAPIToken)
	require.NoError(t, err)
	require.NoError(t, a.init())
	router := gin.New()
	a.setup(router)
	return a, router
}

func setOpenAPITestHeaders(r *http.Request, workspace string) {
	r.Header.Set("Authorization", "Bearer "+testOpenAPIToken)
	r.Header.Set("X-Workspace-Uuid", workspace)
}

func callOpenAPI(router http.Handler, method, path, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	setOpenAPITestHeaders(r, "workspace-1")
	r.Header.Set("DF-API-KEY", key)
	r.Header.Set("Idempotency-Key", "test-request")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func TestOpenAPIRejectsOtherCustomersCredentials(t *testing.T) {
	_, router := newTestOpenAPI(t)
	for _, header := range []string{"", "Bearer " + strings.Repeat("other-customer-", 4), "Basic " + testOpenAPIToken, "Bearer", "Bearer one two"} {
		r := httptest.NewRequest("GET", "/openapi/v1/hosts", nil)
		r.Header.Set("Authorization", header)
		r.Header.Set("DF-API-KEY", "valid-guance-key-for-another-customer")
		r.Header.Set("X-Workspace-Uuid", "workspace-1")
		r.AddCookie(&http.Cookie{Name: cookieFrontToken, Value: "browser-session"})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		require.Equal(t, 401, rec.Code)
		require.NotContains(t, rec.Body.String(), testOpenAPIToken)
		require.NotContains(t, rec.Body.String(), "other-customer")
	}
	require.Equal(t, 200, callOpenAPI(router, "GET", "/openapi/v1/hosts", "", "").Code)
}

func TestOpenAPITokenRotationAndWorkspaceSelector(t *testing.T) {
	a, _ := newTestOpenAPI(t)
	router := gin.New()
	router.GET("/protected", a.auth, a.workspace, func(c *gin.Context) {
		require.Empty(t, c.GetHeader("Authorization"))
		require.Empty(t, c.GetHeader("DF-API-KEY"))
		require.Equal(t, "workspace-1", openAPIIdentity(c).WorkspaceUUID)
		c.Status(200)
	})
	for _, workspace := range []string{"", "*", " workspace-1", "workspace/1"} {
		r := httptest.NewRequest("GET", "/protected", nil)
		setOpenAPITestHeaders(r, workspace)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		require.Equal(t, 400, rec.Code)
	}
	r := httptest.NewRequest("GET", "/protected", nil)
	setOpenAPITestHeaders(r, "workspace-1")
	r.Header.Add("Authorization", "Bearer "+testOpenAPIToken)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, r)
	require.Equal(t, 401, rec.Code)
	r = httptest.NewRequest("GET", "/protected", nil)
	setOpenAPITestHeaders(r, "workspace-1")
	r.Header.Add("X-Workspace-Uuid", "workspace-2")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, r)
	require.Equal(t, 400, rec.Code)
	require.Equal(t, 200, callOpenAPI(router, "GET", "/protected", "", "ignored-guance-key").Code)
	rotated, err := newOpenAPI(a.db, strings.Repeat("new-token-", 5))
	require.NoError(t, err)
	replacement := gin.New()
	rotated.setup(replacement)
	require.Equal(t, 401, callOpenAPI(replacement, "GET", "/openapi/v1/hosts", "", "secret").Code)
	r = httptest.NewRequest("GET", "/openapi/v1/hosts", nil)
	r.Header.Set("Authorization", "Bearer "+strings.Repeat("new-token-", 5))
	r.Header.Set("X-Workspace-Uuid", "workspace-1")
	rec = httptest.NewRecorder()
	replacement.ServeHTTP(rec, r)
	require.Equal(t, 200, rec.Code)
}

func TestOpenAPIWorkspaceIsolationAndNoCredentialDisclosure(t *testing.T) {
	a, router := newTestOpenAPI(t)
	local, foreign := newTestDataKit("local"), newTestDataKit("foreign")
	foreign.WorkspaceUUID = "workspace-2"
	local.Config = `{"dataway_url":"https://example.com?token=PRIVATE"}`
	require.NoError(t, a.db.Insert(local))
	require.NoError(t, a.db.Insert(foreign))
	response := callOpenAPI(router, "GET", "/openapi/v1/hosts", "", "secret")
	require.Equal(t, 200, response.Code)
	require.Contains(t, response.Body.String(), `"host_id":"local"`)
	require.NotContains(t, response.Body.String(), "foreign")
	require.NotContains(t, response.Body.String(), "PRIVATE")
	require.Equal(t, 404, callOpenAPI(router, "GET", "/openapi/v1/hosts/foreign/collector-config?input=cpu&file_name=cpu.conf", "", "secret").Code)
	response = callOpenAPI(router, "POST", "/openapi/v1/tasks", `{"operation":"restart","targets":[{"host_id":"local"},{"host_id":"foreign"}]}`, "secret")
	require.Equal(t, 404, response.Code)
	var count int
	require.NoError(t, a.db.db.Get(&count, "SELECT count(*) FROM openapi_tasks"))
	require.Zero(t, count)
	req := httptest.NewRequest("GET", "/openapi/v1/hosts", nil)
	setOpenAPITestHeaders(req, "workspace-1")
	req.Header.Set("X-Workspace-Uuid", "workspace-2")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"host_id":"foreign"`)
	require.NotContains(t, w.Body.String(), `"host_id":"local"`)
}

func TestOpenAPITaskIdempotencyExecutionAndRecovery(t *testing.T) {
	a, router := newTestOpenAPI(t)
	dk := newTestDataKit("local")
	require.NoError(t, a.db.Insert(dk))
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{"local": {DataKit: dk}}, map[string]chan *websocket.Conn{})
	content := "[[inputs.cpu]]\n  percpu = true\n"
	body, err := json.Marshal(openAPITaskRequest{Operation: "create", Input: "cpu", FileName: "cpu.conf", Content: content, Targets: []openAPITarget{{HostID: "local"}}})
	require.NoError(t, err)
	response := callOpenAPI(router, "POST", "/openapi/v1/tasks", string(body), "secret")
	require.Equal(t, 202, response.Code, response.Body.String())
	var created struct {
		Content openAPITask `json:"content"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	id := created.Content.ID
	require.NotEmpty(t, id)
	require.NotContains(t, response.Body.String(), "percpu")
	require.Equal(t, 200, callOpenAPI(router, "POST", "/openapi/v1/tasks", string(body), "secret").Code)
	require.Equal(t, 409, callOpenAPI(router, "POST", "/openapi/v1/tasks", strings.ReplaceAll(string(body), "percpu", "totalcpu"), "secret").Code)
	require.Equal(t, 200, callOpenAPI(router, "POST", "/openapi/v1/tasks/"+id+"/pause", "", "secret").Code)
	_, _, err = a.claim(context.Background())
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Equal(t, 200, callOpenAPI(router, "POST", "/openapi/v1/tasks/"+id+"/resume", "", "secret").Code)
	sent := 0
	a.execute = func(ctx context.Context, action string, target *ws.DataKit, data ws.ActionData) (*ws.DCAResponse, error) {
		sent++
		require.Equal(t, ws.CollectorConfigAction, action)
		require.Equal(t, "workspace-1", target.WorkspaceUUID)
		var request ws.CollectorConfigRequest
		require.NoError(t, json.Unmarshal([]byte(data.Body), &request))
		require.Equal(t, "create", request.Operation)
		require.Equal(t, content, request.Content)
		sum := sha256.Sum256([]byte(request.Content))
		return &ws.DCAResponse{Success: true, Code: 200, Content: ws.CollectorConfigResult{Revision: hex.EncodeToString(sum[:])}}, nil
	}
	task, host, err := a.claim(context.Background())
	require.NoError(t, err)
	a.runTarget(context.Background(), task, host)
	response = callOpenAPI(router, "GET", "/openapi/v1/tasks/"+id+"/targets", "", "secret")
	require.Equal(t, 200, response.Code)
	require.Contains(t, response.Body.String(), `"state":"succeeded"`)
	require.Equal(t, 1, sent)
	// The worker can terminate after dispatch but before receiving a response.
	_, err = a.db.Exec("UPDATE openapi_task_targets SET state='running',config_status='running'")
	require.NoError(t, err)
	require.NoError(t, a.init())
	response = callOpenAPI(router, "GET", "/openapi/v1/tasks/"+id+"/targets", "", "secret")
	require.Contains(t, response.Body.String(), `"state":"unconfirmed"`)
	_, _, err = a.claim(context.Background())
	require.Error(t, err)
	require.Equal(t, 1, sent, "interrupted work must never be automatically replayed")
	var stored string
	require.NoError(t, a.db.db.Get(&stored, "SELECT request FROM openapi_tasks WHERE id=?", id))
	require.NotContains(t, stored, "secret")
}

func TestOpenAPITaskSeparatesWriteAndApplyFailure(t *testing.T) {
	a, router := newTestOpenAPI(t)
	dk := newTestDataKit("local")
	require.NoError(t, a.db.Insert(dk))
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{"local": {DataKit: dk}}, map[string]chan *websocket.Conn{})
	response := callOpenAPI(router, "POST", "/openapi/v1/tasks", `{"operation":"create","input":"cpu","file_name":"cpu.conf","content":"[[inputs.cpu]]","apply":"reload","targets":[{"host_id":"local"}]}`, "secret")
	require.Equal(t, 202, response.Code)
	a.execute = func(ctx context.Context, action string, target *ws.DataKit, data ws.ActionData) (*ws.DCAResponse, error) {
		if action == ws.CollectorConfigAction {
			return &ws.DCAResponse{Success: true, Code: 200}, nil
		}
		return nil, errors.New("connection lost")
	}
	task, host, err := a.claim(context.Background())
	require.NoError(t, err)
	a.runTarget(context.Background(), task, host)
	response = callOpenAPI(router, "GET", "/openapi/v1/tasks/"+task.ID+"/targets", "", "secret")
	require.Contains(t, response.Body.String(), `"config_status":"succeeded"`)
	require.Contains(t, response.Body.String(), `"apply_status":"unconfirmed"`)
}

func TestOpenAPITokenConfiguration(t *testing.T) {
	for _, token := range []string{"", "short", strings.Repeat("a", 31), strings.Repeat("a", 513), strings.Repeat("a", 32) + " ", strings.Repeat("a", 32) + "\n"} {
		_, err := newOpenAPI(nil, token)
		require.Error(t, err)
	}
	require.ErrorContains(t, func() error { return Start(&ServerOptions{OpenAPIURL: "https://openapi.example.com"}) }(), "DCA_OPENAPI_TOKEN")
}

func TestOpenAPITokenDoesNotReplaceBrowserLogin(t *testing.T) {
	withConsoleServer(t, func(http.ResponseWriter, *http.Request) {
		t.Fatal("a missing browser login must not reach the console")
	})
	router := gin.New()
	router.GET("/browser", auth, func(*gin.Context) { t.Fatal("OpenAPI credential must not unlock a browser session") })
	req := httptest.NewRequest(http.MethodGet, "/browser", nil)
	setOpenAPITestHeaders(req, "workspace-1")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, req)
	response := decodeDCAResponse(t, recorder.Body.String())
	require.Equal(t, http.StatusUnauthorized, response.Code)
	require.Equal(t, "session.expired", response.ErrorCode)
}

func TestOpenAPIKeyIsNotIncludedInPanicLogs(t *testing.T) {
	a, _ := newTestOpenAPI(t)
	var logs bytes.Buffer
	router := gin.New()
	router.Use(gin.RecoveryWithWriter(&logs))
	router.GET("/panic", a.auth, func(*gin.Context) { panic("test failure") })
	secret := strings.Repeat("not-a-real-key-", 3)
	response := callOpenAPI(router, "GET", "/panic", "", secret)
	require.Equal(t, 500, response.Code)
	require.NotContains(t, logs.String(), secret)
	require.NotContains(t, logs.String(), testOpenAPIToken)
}

func TestOpenAPIBatchContinuesAfterIndividualFailure(t *testing.T) {
	a, router := newTestOpenAPI(t)
	good, bad, offline := newTestDataKit("good"), newTestDataKit("bad"), newTestDataKit("offline")
	for _, dk := range []*ws.DataKit{good, bad, offline} {
		require.NoError(t, a.db.Insert(dk))
	}
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{
		"good": {DataKit: good}, "bad": {DataKit: bad},
	}, map[string]chan *websocket.Conn{})
	a.execute = func(ctx context.Context, action string, target *ws.DataKit, data ws.ActionData) (*ws.DCAResponse, error) {
		if target.ConnID == "bad" {
			return &ws.DCAResponse{Code: 409, ErrorCode: "collector.config.exists"}, nil
		}
		return &ws.DCAResponse{Success: true, Code: 200}, nil
	}
	response := callOpenAPI(router, "POST", "/openapi/v1/tasks", `{"operation":"create","input":"cpu","file_name":"cpu.conf","content":"[[inputs.cpu]]","targets":[{"host_id":"good"},{"host_id":"bad"},{"host_id":"offline"}]}`, "secret")
	require.Equal(t, 202, response.Code)
	var created struct {
		Content openAPITask `json:"content"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool {
		var state string
		return a.db.db.Get(&state, "SELECT state FROM openapi_tasks WHERE id=?", created.Content.ID) == nil && state == "completed"
	}, 5*time.Second, 10*time.Millisecond)
	rows := []openAPITargetResult{}
	require.NoError(t, a.db.Select("SELECT * FROM openapi_task_targets WHERE task_id=? ORDER BY host_id", &rows, created.Content.ID))
	require.Len(t, rows, 3)
	require.Equal(t, "collector.config.exists", rows[0].ErrorCode)
	require.Equal(t, "succeeded", rows[1].State)
	require.Equal(t, "datakit.offline", rows[2].ErrorCode)
}

func TestOpenAPIRestartVerifiesNewProcess(t *testing.T) {
	a, router := newTestOpenAPI(t)
	dk := newTestDataKit("local")
	require.NoError(t, a.db.Insert(dk))
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{"local": {DataKit: dk}}, map[string]chan *websocket.Conn{})
	a.execute = func(ctx context.Context, action string, target *ws.DataKit, data ws.ActionData) (*ws.DCAResponse, error) {
		require.Equal(t, ws.RestartDatakitAction, action)
		_, err := a.db.Exec("UPDATE datakit SET start_time=?,status=? WHERE conn_id=?", target.StartTime+1000, ws.StatusRunning, target.ConnID)
		require.NoError(t, err)
		return &ws.DCAResponse{Success: true, Code: 200}, nil
	}
	require.Equal(t, 202, callOpenAPI(router, "POST", "/openapi/v1/tasks", `{"operation":"restart","targets":[{"host_id":"local"}]}`, "secret").Code)
	task, host, err := a.claim(context.Background())
	require.NoError(t, err)
	a.runTarget(context.Background(), task, host)
	response := callOpenAPI(router, "GET", "/openapi/v1/tasks/"+task.ID+"/targets", "", "secret")
	require.Contains(t, response.Body.String(), `"state":"succeeded"`)
	require.Contains(t, response.Body.String(), `"config_status":"not_requested"`)
}
