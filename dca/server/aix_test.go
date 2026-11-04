// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

// Direct handler tests mirror the route group's fixed scope.
func newAgentAPITestContext(method, target string, body io.Reader) (*gin.Context, *httptest.ResponseRecorder) {
	ctx, rec := newGinTestContext(method, target, body)
	if strings.HasPrefix(ctx.Request.URL.Path, "/api/datakitaix/") {
		aixAPIScope(ctx)
	}
	return ctx, rec
}

func TestAIXListsAndRetention(t *testing.T) {
	db := withTestDatakitDB(t)
	for _, id := range []string{"native", "aix", "other-workspace", "expired-native", "expired-aix"} {
		dk := newTestDataKit(id)
		if id == "aix" || id == "other-workspace" || id == "expired-aix" {
			dk.OS = "aix"
		}
		if id == "other-workspace" {
			dk.WorkspaceUUID = "workspace-2"
		}
		require.NoError(t, db.Insert(dk))
	}
	_, err := db.Exec("update datakit set updated_at=?,status='offline' where conn_id in ('expired-aix','expired-native')", time.Now().Add(-72*time.Hour).UnixMilli())
	require.NoError(t, err)
	_, err = db.Exec("update datakit set updated_at=?,status='offline' where conn_id='aix'", time.Now().Add(-12*time.Hour).UnixMilli())
	require.NoError(t, err)
	require.NoError(t, db.DeleteExpired())
	expiredRows, err := getDatakits("all", "workspace-1")
	require.NoError(t, err)
	require.Len(t, expiredRows, 2)
	for _, tc := range []struct {
		query string
		count int
		aix   bool
	}{
		{"/api/datakit/list", 1, true},
		{"/api/datakitaix/list", 1, true},
		{"/api/datakitaix/list?pageIndex=2&pageSize=1", 1, true},
		{"/api/datakit/list?search=missing", 0, true},
	} {
		ctx, rec := newAgentAPITestContext(http.MethodGet, tc.query, nil)
		addWorkspaceCookie(ctx)
		datakitListHandler(ctx)
		response := decodeDCAResponse(t, rec.Body.String())
		require.True(t, response.Success, rec.Body.String())
		content := response.Content.(map[string]interface{})
		require.Equal(t, tc.aix, content["hasAIX"])
		require.EqualValues(t, tc.count, content["pageInfo"].(map[string]interface{})["totalCount"])
		for _, row := range content["data"].([]interface{}) {
			if tc.query == "/api/datakit/list" {
				require.NotEqual(t, "aix", row.(map[string]interface{})["os"])
			}
		}
	}
	for _, kind := range []string{"datakit", "datakitaix"} {
		rows, err := getDatakits("all", "workspace-1", kind)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, kind == "datakitaix", rows[0].OS == "aix")
	}
	ctx, rec := newAgentAPITestContext(http.MethodGet, "/api/datakit/list", nil)
	ctx.Request.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: "workspace-empty"})
	datakitListHandler(ctx)
	require.Equal(t, false, decodeDCAResponse(t, rec.Body.String()).Content.(map[string]interface{})["hasAIX"])
	ctx, rec = newAgentAPITestContext(http.MethodGet, "/api/datakit/list?agentType=invalid", nil)
	addWorkspaceCookie(ctx)
	datakitListHandler(ctx)
	require.True(t, decodeDCAResponse(t, rec.Body.String()).Success)
	ctx, rec = newAgentAPITestContext(http.MethodGet, "/api/datakitaix/searchValue", nil)
	addWorkspaceCookie(ctx)
	datakitSearchValueHandler(ctx)
	require.Equal(t, []interface{}{"aix"}, decodeDCAResponse(t, rec.Body.String()).Content.(map[string]interface{})["os"])
}

func TestAIXEntryExpiresAndReturnsOnRegistration(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("expired-aix")
	dk.OS = "aix"
	require.NoError(t, db.Insert(dk))
	_, err := db.Exec("update datakit set updated_at=?,status='offline' where conn_id=?", time.Now().Add(-25*time.Hour).UnixMilli(), dk.ConnID)
	require.NoError(t, err)

	// Expired rows must not keep an empty AIX entry visible between cleanup runs.
	for _, query := range []string{"/api/datakit/list", "/api/datakitaix/list"} {
		ctx, rec := newAgentAPITestContext(http.MethodGet, query, nil)
		addWorkspaceCookie(ctx)
		datakitListHandler(ctx)
		response := decodeDCAResponse(t, rec.Body.String())
		require.True(t, response.Success)
		content := response.Content.(map[string]interface{})
		require.Equal(t, false, content["hasAIX"])
		require.EqualValues(t, 0, content["pageInfo"].(map[string]interface{})["totalCount"])
	}
	require.NoError(t, db.DeleteExpired())
	rows, err := getDatakits("all", dk.WorkspaceUUID, "datakitaix")
	require.NoError(t, err)
	require.Empty(t, rows)

	require.NoError(t, db.Insert(dk))
	ctx, rec := newAgentAPITestContext(http.MethodGet, "/api/datakitaix/list", nil)
	addWorkspaceCookie(ctx)
	datakitListHandler(ctx)
	response := decodeDCAResponse(t, rec.Body.String())
	require.True(t, response.Success)
	content := response.Content.(map[string]interface{})
	require.Equal(t, true, content["hasAIX"])
	require.EqualValues(t, 1, content["pageInfo"].(map[string]interface{})["totalCount"])
}

func TestAIXVersionSourceUsesStaticHostByDefault(t *testing.T) {
	oldNative, oldAIX := staticBaseURL, datakitAIXBaseURL
	t.Cleanup(func() { staticBaseURL, datakitAIXBaseURL = oldNative, oldAIX })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/datakitaix/version", r.URL.Path)
		_, _ = w.Write([]byte(`{"version":"1.0.2"}`))
	}))
	defer srv.Close()
	staticBaseURL = srv.URL + "/"
	datakitAIXBaseURL = ""
	ctx, rec := newAgentAPITestContext(http.MethodGet, "/api/lastDatakitAIXVersion", nil)
	getLastDatakitAIXVersionHandler(ctx)
	response := decodeDCAResponse(t, rec.Body.String())
	require.True(t, response.Success, rec.Body.String())
	require.Equal(t, "1.0.2", response.Content.(map[string]interface{})["version"])
}

func TestAIXVersionSource(t *testing.T) {
	old := datakitAIXBaseURL
	defer func() { datakitAIXBaseURL = old }()
	for _, tc := range []struct {
		body    string
		success bool
	}{
		{`{"version":"1.0.2","date":"2026-10-15"}`, true},
		{`{}`, false},
		{`not-json`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			require.Equal(t, "/private/aix/version", r.URL.Path)
			_, _ = w.Write([]byte(tc.body))
		}))
		datakitAIXBaseURL = srv.URL + "/private/aix/"
		ctx, rec := newAgentAPITestContext(http.MethodGet, "/api/lastDatakitAIXVersion", nil)
		getLastDatakitAIXVersionHandler(ctx)
		require.Equal(t, tc.success, decodeDCAResponse(t, rec.Body.String()).Success)
		srv.Close()
	}
}

func TestAIXRejectsUnsupportedManagement(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("aix-unsupported")
	dk.OS = "aix"
	require.NoError(t, db.Insert(dk))
	rows, err := getDatakits("all", dk.WorkspaceUUID, "datakitaix")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	ctx, rec := newAgentAPITestContext(http.MethodGet, "/api/datakit/stats?datakit_id="+rows[0].ID, nil)
	addWorkspaceCookie(ctx)
	datakitHandler(ws.GetDatakitStatsAction)(ctx)
	response := decodeDCAResponse(t, rec.Body.String())
	require.False(t, response.Success)
	require.Equal(t, 400, response.Code)
}

func TestAIXMainConfigurationActions(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{}, Manager.WebsocketConns)
	dk := newTestDataKit("aix-config")
	dk.OS = "aix"
	require.NoError(t, db.Insert(dk))
	rows, err := getDatakits("all", dk.WorkspaceUUID, "datakitaix")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	client := newTestClientForRequest()
	client.DataKit = dk
	Manager.Clients[dk.ConnID] = client
	for _, action := range []string{ws.GetDatakitConfigAction, ws.SaveDatakitConfigAction} {
		t.Run(action, func(t *testing.T) {
			old := ActionHandlerMap[action]
			t.Cleanup(func() { ActionHandlerMap[action] = old })
			called := 0
			ActionHandlerMap[action] = func(_ *Client, target *ws.DataKit, _ *gin.Context) (any, error) {
				called++
				require.Equal(t, dk.ConnID, target.ConnID)
				return &ws.DCAResponse{Success: true, Code: 200, Content: "config"}, nil
			}
			ctx, rec := newAgentAPITestContext(http.MethodPost, "/api/datakitaix/saveConfig?datakit_id="+rows[0].ID, strings.NewReader(`{"config":"test"}`))
			addWorkspaceCookie(ctx)
			datakitHandler(action)(ctx)
			require.True(t, decodeDCAResponse(t, rec.Body.String()).Success, rec.Body.String())
			require.Equal(t, 1, called)
			ctx, rec = newAgentAPITestContext(http.MethodPost, "/api/datakitaix/saveConfig?datakit_id="+rows[0].ID, nil)
			ctx.Request.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: "other-workspace"})
			datakitHandler(action)(ctx)
			require.False(t, decodeDCAResponse(t, rec.Body.String()).Success)
			require.Equal(t, 1, called, "configuration action crossed workspace boundary")
		})
	}
}

func testAllHostIDs(t *testing.T, db *DB) string {
	t.Helper()
	var rows []ws.DataKit
	require.NoError(t, db.Select("select * from datakit", &rows))
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return strings.Join(ids, ",")
}

func TestAIXBulkRestartUsesRestartAndWorkspaceScope(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{}, Manager.WebsocketConns)
	for _, id := range []string{"native", "aix", "other-workspace"} {
		dk := newTestDataKit(id)
		if id != "native" {
			dk.OS = "aix"
		}
		if id == "other-workspace" {
			dk.WorkspaceUUID = "workspace-2"
		}
		require.NoError(t, db.Insert(dk))
		client := newTestClientForRequest()
		client.DataKit = dk
		Manager.Clients[dk.ConnID] = client
	}
	oldRestart := ActionHandlerMap[ws.RestartDatakitAction]
	t.Cleanup(func() { ActionHandlerMap[ws.RestartDatakitAction] = oldRestart })
	var called []string
	ActionHandlerMap[ws.RestartDatakitAction] = func(_ *Client, dk *ws.DataKit, _ *gin.Context) (any, error) {
		called = append(called, dk.ConnID)
		return &ws.DCAResponse{Success: true, Code: 200}, nil
	}
	ctx, rec := newAgentAPITestContext(http.MethodPost, "/api/datakitaix/operation/reload?ids="+testAllHostIDs(t, db), nil)
	ctx.Params = gin.Params{{Key: "type", Value: "reload"}}
	addWorkspaceCookie(ctx)
	datakitOperationHandler(ctx)
	require.True(t, decodeDCAResponse(t, rec.Body.String()).Success)
	require.Equal(t, []string{"aix"}, called)
}

func TestAIXDoesNotAffectNativeQueriesAndBulkOperations(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{}, Manager.WebsocketConns)
	for _, id := range []string{"native", "aix", "foreign"} {
		dk := newTestDataKit(id)
		if id == "aix" {
			dk.OS = "aix"
		}
		if id == "foreign" {
			dk.WorkspaceUUID = "workspace-2"
		}
		dk.GlobalHostTags = map[string]string{"env": id}
		require.NoError(t, db.Insert(dk))
		client := newTestClientForRequest()
		client.DataKit = dk
		Manager.Clients[dk.ConnID] = client
	}
	for _, suffix := range []string{"", "&agentType=datakit", "&agentType=datakitaix"} {
		for _, op := range []string{"reload", "upgrade"} {
			action := operationMap[op]
			old := ActionHandlerMap[action]
			var called []string
			ActionHandlerMap[action] = func(_ *Client, dk *ws.DataKit, _ *gin.Context) (any, error) {
				called = append(called, dk.ConnID)
				return &ws.DCAResponse{Success: true, Code: 200}, nil
			}
			ctx, rec := newAgentAPITestContext(http.MethodPost, "/api/datakit/operation/"+op+"?ids="+testAllHostIDs(t, db)+suffix, nil)
			ctx.Params = gin.Params{{Key: "type", Value: op}}
			addWorkspaceCookie(ctx)
			datakitOperationHandler(ctx)
			ActionHandlerMap[action] = old
			require.True(t, decodeDCAResponse(t, rec.Body.String()).Success, rec.Body.String())
			require.Equal(t, []string{"native"}, called)
		}
	}
	ctx, rec := newAgentAPITestContext(http.MethodGet, "/api/datakit/searchValue", nil)
	addWorkspaceCookie(ctx)
	datakitSearchValueHandler(ctx)
	response := decodeDCAResponse(t, rec.Body.String())
	require.True(t, response.Success, rec.Body.String())
	require.Equal(t, []interface{}{"native"}, response.Content.(map[string]interface{})["env"])
	filter := `{"relation":"or","items":[{"field":"os","operator":"in","value":["aix"]},{"field":"env","operator":"in","value":["native"]}]}`
	ctx, rec = newAgentAPITestContext(http.MethodGet, "/api/datakit/list?filter="+url.QueryEscape(filter), nil)
	addWorkspaceCookie(ctx)
	datakitListHandler(ctx)
	response = decodeDCAResponse(t, rec.Body.String())
	require.True(t, response.Success, rec.Body.String())
	rows := response.Content.(map[string]interface{})["data"].([]interface{})
	require.Len(t, rows, 1)
	require.Equal(t, "host-native", rows[0].(map[string]interface{})["host_name"])
}

func TestAIXVersionFailureDoesNotAffectNativeVersions(t *testing.T) {
	oldNative, oldAIX := staticBaseURL, datakitAIXBaseURL
	t.Cleanup(func() { staticBaseURL, datakitAIXBaseURL = oldNative, oldAIX })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/aix/version" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"version":"2.15.0"}`))
	}))
	defer srv.Close()
	staticBaseURL = srv.URL
	datakitAIXBaseURL = srv.URL + "/aix"
	ctx, rec := newAgentAPITestContext(http.MethodGet, "/api/lastDatakitAIXVersion", nil)
	getLastDatakitAIXVersionHandler(ctx)
	require.False(t, decodeDCAResponse(t, rec.Body.String()).Success)
	v, err := fetchDatakitVersion("/datakit/version")
	require.NoError(t, err)
	require.Equal(t, "2.15.0", v.VersionString)
}

// Exercise the actual routes, authorization, and dispatch with fake actions only.
func TestAIXAPIRouteIsolation(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{}, Manager.WebsocketConns)
	for _, kind := range []string{"native", "aix"} {
		dk := newTestDataKit(kind)
		if kind == "aix" {
			dk.OS = "aix"
		}
		require.NoError(t, db.Insert(dk))
		client := newTestClientForRequest()
		client.DataKit = dk
		Manager.Clients[dk.ConnID] = client
	}
	withConsoleServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"success":true,"content":{"permissions":["dca.*"]}}`))
	})
	router := gin.New()
	require.NoError(t, setupRouter(router))
	for _, kind := range []string{"datakit", "datakitaix"} {
		rows, err := getDatakits("all", "workspace-1", kind)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		for _, prefix := range []string{"datakit", "datakitaix"} {
			for _, action := range []struct{ method, path, action string }{
				{http.MethodPut, "restart", ws.RestartDatakitAction},
				{http.MethodPost, "upgrade", ws.UpgradeDatakitAction},
				{http.MethodGet, "getConfig", ws.GetDatakitConfigAction},
				{http.MethodPost, "saveConfig", ws.SaveDatakitConfigAction},
			} {
				old := ActionHandlerMap[action.action]
				called := false
				ActionHandlerMap[action.action] = func(_ *Client, _ *ws.DataKit, _ *gin.Context) (any, error) {
					called = true
					return &ws.DCAResponse{Success: true, Code: 200}, nil
				}
				req := httptest.NewRequest(action.method, "/api/"+prefix+"/"+action.path+"?datakit_id="+rows[0].ID+"&agentType="+kind, nil)
				req.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: "workspace-1"})
				req.AddCookie(&http.Cookie{Name: cookieFrontToken, Value: "test-token"})
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				ActionHandlerMap[action.action] = old
				require.Equal(t, prefix == kind, decodeDCAResponse(t, rec.Body.String()).Success, rec.Body.String())
				require.Equal(t, prefix == kind, called)
			}
			endpoints := []string{"list", "listByID?ids=all", "listByID?conn_ids=native,aix", "searchValue", "facets?field=os"}
			if prefix == "datakit" {
				endpoints = append(endpoints, "selection")
			}
			for _, endpoint := range endpoints {
				separator := "?"
				if strings.Contains(endpoint, "?") {
					separator = "&"
				}
				req := httptest.NewRequest(http.MethodGet, "/api/"+prefix+"/"+endpoint+separator+"agentType="+kind, nil)
				req.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: "workspace-1"})
				req.AddCookie(&http.Cookie{Name: cookieFrontToken, Value: "test-token"})
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				response := decodeDCAResponse(t, rec.Body.String())
				require.True(t, response.Success, rec.Body.String())
				wantOS := "darwin"
				if prefix == "datakitaix" {
					wantOS = "aix"
				}
				switch endpoint {
				case "facets?field=os":
					items := response.Content.(map[string]interface{})["items"].([]interface{})
					require.Len(t, items, 1)
					require.Equal(t, wantOS, items[0].(map[string]interface{})["value"])
				case "searchValue":
					require.Equal(t, []interface{}{wantOS}, response.Content.(map[string]interface{})["os"])
				default:
					data := response.Content
					if endpoint == "list" {
						data = data.(map[string]interface{})["data"]
					}
					items := data.([]interface{})
					require.Len(t, items, 1)
					require.Equal(t, wantOS, items[0].(map[string]interface{})["os"])
				}
			}
		}
	}
}
