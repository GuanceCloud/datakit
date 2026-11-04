// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAPIWorkspaceDiscoveryAndSelection(t *testing.T) {
	a, router := newTestOpenAPI(t)
	request := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+testOpenAPIToken)
		req.Header.Set("Idempotency-Key", "discovery-test")
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		return recorder
	}
	// An empty deployment remains discoverable but cannot guess a workspace.
	response := request("GET", "/openapi/v1/workspaces", "")
	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `[]`, jsonContent(t, response))
	require.Equal(t, 400, request("GET", "/openapi/v1/hosts", "").Code)
	local := newTestDataKit("local")
	local.Config = `{"dataway_url":"https://example.com?token=PRIVATE"}`
	require.NoError(t, a.db.Insert(local))
	response = request("GET", "/openapi/v1/workspaces", "")
	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, `[{"workspace_uuid":"workspace-1","host_count":1}]`, jsonContent(t, response))
	require.NotContains(t, response.Body.String(), "PRIVATE")
	response = request("GET", "/openapi/v1/hosts", "")
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `"host_id":"local"`)
	// Submission is resolved once and persists an explicit workspace for workers.
	response = request("POST", "/openapi/v1/tasks", `{"operation":"reload","targets":[{"host_id":"local"}]}`)
	require.Equal(t, http.StatusAccepted, response.Code)
	var workspace string
	require.NoError(t, a.db.db.Get(&workspace, "SELECT workspace FROM openapi_tasks"))
	require.Equal(t, "workspace-1", workspace)
	foreign := newTestDataKit("foreign")
	foreign.WorkspaceUUID = "workspace-2"
	require.NoError(t, a.db.Insert(foreign))
	response = request("GET", "/openapi/v1/workspaces", "")
	require.JSONEq(t, `[{"workspace_uuid":"workspace-1","host_count":1},{"workspace_uuid":"workspace-2","host_count":1}]`, jsonContent(t, response))
	response = request("GET", "/openapi/v1/workspaces?limit=1&offset=1", "")
	require.JSONEq(t, `[{"workspace_uuid":"workspace-2","host_count":1}]`, jsonContent(t, response))
	require.Equal(t, 400, request("GET", "/openapi/v1/workspaces?limit=201", "").Code)
	for _, route := range []struct{ method, path, body string }{
		{"GET", "/openapi/v1/hosts", ""},
		{"POST", "/openapi/v1/tasks", `{"operation":"reload","targets":[{"host_id":"local"}]}`},
	} {
		response = request(route.method, route.path, route.body)
		require.Equal(t, http.StatusBadRequest, response.Code)
		require.Contains(t, response.Body.String(), "workspace.required")
	}
	response = callOpenAPI(router, "GET", "/openapi/v1/hosts", "", "")
	require.Equal(t, http.StatusOK, response.Code)
	require.Contains(t, response.Body.String(), `"host_id":"local"`)
	require.NotContains(t, response.Body.String(), `"host_id":"foreign"`)
	// Workspace enumeration is never public, including an empty inventory.
	for _, token := range []string{"", "Bearer other-deployment-token-0123456789"} {
		req := httptest.NewRequest("GET", "/openapi/v1/workspaces", nil)
		req.Header.Set("Authorization", token)
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, req)
		require.Equal(t, http.StatusUnauthorized, recorder.Code)
		require.NotContains(t, recorder.Body.String(), "workspace-1")
	}
}

func jsonContent(t *testing.T, response *httptest.ResponseRecorder) string {
	t.Helper()
	var envelope struct {
		Content json.RawMessage `json:"content"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &envelope))
	return string(envelope.Content)
}
