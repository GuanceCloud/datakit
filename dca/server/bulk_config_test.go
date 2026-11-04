// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestBrowserConfigUsesLiveSessionPermissionsAndIsolatesWorkspaces(t *testing.T) {
	db := withTestDatakitDB(t)
	a := &openAPI{db: db, execute: Manager.Execute}
	require.NoError(t, a.init())
	require.NoError(t, db.Insert(newTestDataKit("local")))
	allowed := true
	platform := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("DF-API-KEY"))
		require.Equal(t, "browser-secret", r.Header.Get("X-FT-Auth-Token"))
		switch r.URL.Path {
		case "/api/v1/workspace/account/permissions":
			permissions := `[]`
			if allowed {
				permissions = `["dca.*"]`
			}
			_, _ = w.Write([]byte(`{"success":true,"code":200,"content":{"permissions":` + permissions + `}}`))
		case "/api/v1/account/current":
			_, _ = w.Write([]byte(`{"success":true,"code":200,"content":{"uuid":"account-1"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(platform.Close)
	previousURL, previousClient := consoleAPIURL, consoleClient
	consoleAPIURL, consoleClient = platform.URL, *platform.Client()
	t.Cleanup(func() { consoleAPIURL, consoleClient = previousURL, previousClient })
	router := gin.New()
	a.setupBrowser(router)
	call := func(method, path, workspace, origin, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://dca.test/api/bulk-config"+path, strings.NewReader(body))
		if workspace != "" {
			req.AddCookie(&http.Cookie{Name: cookieFrontToken, Value: "browser-secret"})
			req.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: workspace})
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Idempotency-Key", "browser-task-1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	require.Contains(t, call("GET", "/tasks", "", "", "").Body.String(), "session.expired")
	allowed = false
	require.Equal(t, 403, call("GET", "/tasks", "workspace-1", "", "").Code)
	allowed = true
	payload := `{"operation":"create","input":"cpu","file_name":"cpu.conf","content":"[[inputs.cpu]]\n[inputs.cpu.tags]\nsecret=\"sensitive-config\"","targets":[{"host_id":"local"}]}`
	require.Equal(t, 403, call("POST", "/tasks", "workspace-1", "http://foreign.test", payload).Code)
	require.Equal(t, 403, call("POST", "/tasks", "workspace-1", "", payload).Code)
	require.Equal(t, 404, call("POST", "/tasks", "workspace-2", "http://dca.test", payload).Code)
	created := call("POST", "/tasks", "workspace-1", "http://dca.test", payload)
	require.Equal(t, 202, created.Code, created.Body.String())
	require.Equal(t, 200, call("POST", "/tasks", "workspace-1", "http://dca.test", payload).Code)
	var task openAPITask
	require.NoError(t, db.db.Get(&task, "SELECT * FROM openapi_tasks"))
	require.Equal(t, "browser:account-1", task.Credential)
	require.Equal(t, "account-1", task.Subject)
	require.NotContains(t, task.Request, "browser-secret")
	listed := call("GET", "/tasks", "workspace-1", "", "")
	require.Equal(t, 200, listed.Code)
	require.Contains(t, listed.Body.String(), task.ID)
	require.NotContains(t, listed.Body.String(), "sensitive-config")
	require.NotContains(t, listed.Body.String(), "browser-secret")
	results := call("GET", "/tasks/"+task.ID+"/targets", "workspace-1", "", "")
	require.Equal(t, 200, results.Code)
	require.Contains(t, results.Body.String(), `"host_name":"host-local"`)
	require.NotContains(t, call("GET", "/tasks", "workspace-2", "", "").Body.String(), task.ID)
	require.Equal(t, 404, call("GET", "/tasks/"+task.ID, "workspace-2", "", "").Code)
	allowed = false
	require.Equal(t, 403, call("GET", "/tasks/"+task.ID, "workspace-1", "", "").Code)
}

func TestBrowserCollectorCatalogContainsOnlySelectableMetadata(t *testing.T) {
	db := withTestDatakitDB(t)
	require.NoError(t, db.Insert(newTestDataKit("local")))
	a := &openAPI{db: db, execute: func(_ context.Context, action string, _ *ws.DataKit, _ ws.ActionData) (*ws.DCAResponse, error) {
		require.Equal(t, ws.GetDatakitStatsAction, action)
		return &ws.DCAResponse{Success: true, Content: map[string]any{"config_info": map[string]any{
			"datakit": map[string]string{"secret": "private-main-config"},
			"inputs": map[string]any{"cpu": map[string]any{"sample_config": "[[inputs.cpu]]", "config_paths": []map[string]any{
				{"path": "/private/conf.d/cpu/actual-cpu.conf"}, {"path": `C:\private\cpu\second.conf`}, {"path": "/private/conf.d/cpu/gone.conf", "missing": true}, {"path": "/private/conf.d/cpu/template.conf.sample"},
			}}, "mem": map[string]any{"sample_config": "[[inputs.mem]]"}},
		}}}, nil
	}}
	router := gin.New()
	router.GET("/catalog/:id", func(c *gin.Context) { c.Set("dca.openapi.principal", openAPIPrincipal{WorkspaceUUID: "workspace-1"}) }, a.collectorCatalog)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/catalog/local", nil))
	require.Equal(t, 200, rec.Code)
	var result struct {
		Content struct {
			Collectors []collectorCatalogItem `json:"collectors"`
		} `json:"content"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	require.Len(t, result.Content.Collectors, 2)
	require.Equal(t, []string{"actual-cpu.conf", "second.conf"}, result.Content.Collectors[0].Files)
	require.Equal(t, "[[inputs.mem]]", result.Content.Collectors[1].Sample)
	require.NotContains(t, rec.Body.String(), "private")
	require.NotContains(t, rec.Body.String(), "gone.conf")
	require.NotContains(t, rec.Body.String(), "template.conf.sample")
}

func TestBrowserTaskGroupsPaginateWithinWorkspaceAndIncludeProgress(t *testing.T) {
	db := withTestDatakitDB(t)
	a := &openAPI{db: db}
	require.NoError(t, a.init())
	for index, state := range []string{"active", "completed", "paused", "completed"} {
		id := fmt.Sprintf("batch-%d", index)
		_, err := db.db.Exec(`INSERT INTO openapi_tasks VALUES (?, 'workspace-1', 'browser:account', 'account', ?, '', ?, ?, ?)`, id, id,
			`{"operation":"update","input":"cpu","file_name":"cpu.conf","content":"private-configuration","apply":"save"}`, state, index)
		require.NoError(t, err)
		for host, targetState := range []string{"succeeded", "failed", "queued"} {
			_, err := db.db.Exec(`INSERT INTO openapi_task_targets VALUES (?, ?, ?, 'pending', 'pending', '', 0)`, id, fmt.Sprint(host), targetState)
			require.NoError(t, err)
		}
	}
	_, err := db.db.Exec(`INSERT INTO openapi_tasks VALUES ('foreign', 'workspace-2', 'browser:account', 'account', 'foreign', '', '{}', 'completed', 100)`)
	require.NoError(t, err)
	router := gin.New()
	router.GET("/tasks", func(c *gin.Context) { c.Set("dca.openapi.principal", openAPIPrincipal{WorkspaceUUID: "workspace-1"}) }, a.listBrowserTasks)
	for _, test := range []struct{ query, id string }{
		{"state=completed&limit=1&offset=0", "batch-3"},
		{"state=completed&limit=1&offset=1", "batch-1"},
		{"state=active&limit=1", "batch-0"},
		{"state=paused&limit=1", "batch-2"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/tasks?"+test.query, nil))
		require.Equal(t, 200, rec.Code)
		var response struct {
			Content []struct {
				Task   openAPITask `json:"task"`
				Counts []struct {
					State string `json:"state"`
					Count int    `json:"count"`
				} `json:"counts"`
			} `json:"content"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		require.Len(t, response.Content, 1)
		require.Equal(t, test.id, response.Content[0].Task.ID)
		require.Len(t, response.Content[0].Counts, 3)
		for _, count := range response.Content[0].Counts {
			require.Equal(t, 1, count.Count)
		}
		require.NotContains(t, rec.Body.String(), "private-configuration")
		require.NotContains(t, rec.Body.String(), "foreign")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/tasks?state=unknown", nil))
	require.Equal(t, 400, rec.Code)
}
