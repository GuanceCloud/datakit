// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/usagetrace"
)

func TestReviewLogActionSelfSignedConnection(t *testing.T) {
	accepted := make(chan string, 1)
	upgrader := websocket.Upgrader{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		accepted <- r.Header.Get(ws.HeaderNewWebSocketConnectionID)
		// Complete the secondary connection's first read without starting a log stream.
		if err := conn.WriteJSON(ws.WebsocketMessage{Action: "review-unknown-action"}); err != nil {
			return
		}
	}))
	defer server.Close()
	client, err := ws.NewClient(ws.WithWebsocketAddress("wss"+strings.TrimPrefix(server.URL, "https")),
		ws.WithDataKit(&ws.DataKit{WorkspaceUUID: "workspace", ConnID: "conn"}))
	require.NoError(t, err)
	defer client.Stop()
	msg := ws.WebsocketMessage{Data: &ws.ActionData{Query: map[string][]string{ws.HeaderNewWebSocketConnectionID: {"log-subconnection"}}}}
	require.NoError(t, newWebsocketConnectionAction(client, 1, msg.Bytes()))
	select {
	case id := <-accepted:
		require.Equal(t, "log-subconnection", id)
	case <-time.After(time.Second):
		t.Fatal("log action did not connect to the self-signed DCA endpoint")
	}
}

func TestDCAManagementResponses(t *testing.T) {
	const token = "test-workspace-3396"
	previousUsageTrace := currentUsageTrace
	currentUsageTrace = func() *usagetrace.UsageTrace {
		return &usagetrace.UsageTrace{Token: token, UsageStats: usagetrace.UsageStats{RunMode: "gateway", UsageCores: 3}}
	}
	t.Cleanup(func() { currentUsageTrace = previousUsageTrace })
	previous := config.Cfg
	config.Cfg = config.DefaultConfig()
	t.Cleanup(func() { config.Cfg = previous })
	previousInputConfig := inputs.ConfigInfo.DataKit
	t.Cleanup(func() { inputs.ConfigInfo.DataKit = previousInputConfig })
	config.Cfg.DCAConfig.Enable = true
	config.Cfg.Dataway.URLs = []string{"https://example.invalid/?token=" + token}
	require.Contains(t, config.Cfg.DCARegistrationConfig(), token)

	router := gin.New()
	router.GET("/v1/dca/info", getDCAInfo)
	router.GET("/v1/dca/stat", getDCAStat)
	for _, path := range []string{"/v1/dca/info", "/v1/dca/stat"} {
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, resp.Code)
		require.NotContains(t, resp.Body.String(), token)
		var reply ws.DCAResponse
		require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &reply))
		require.True(t, reply.Success)
		if path == "/v1/dca/info" {
			require.Contains(t, resp.Body.String(), `"host_name"`)
			info := reply.Content.(map[string]any)
			require.NotEmpty(t, info["registration_id"])
			require.Equal(t, "{}", info["datakit"].(map[string]any)["config"])
		} else {
			usage := reply.Content.(map[string]any)["usage_trace"].(map[string]any)
			require.Equal(t, "gateway", usage["run_mode"])
			require.EqualValues(t, 3, usage["usage_cores"])
			require.NotContains(t, usage, "token")
			require.Contains(t, resp.Body.String(), `"uptime"`)
		}
	}
}
