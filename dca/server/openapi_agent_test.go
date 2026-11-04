// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build integration

package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
)

// This test uses platform verification over TLS, real DCA HTTP handlers and
// WebSocket transport, and the actual DK configuration handlers on disk.
func TestOpenAPIRealAgentConfigLifecycle(t *testing.T) {
	a, router := newTestOpenAPI(t)
	root := t.TempDir()
	oldConfd, oldData := datakit.ConfdDir, datakit.DataDir
	datakit.ConfdDir, datakit.DataDir = filepath.Join(root, "conf.d"), filepath.Join(root, "data")
	t.Cleanup(func() { datakit.ConfdDir, datakit.DataDir = oldConfd, oldData })
	require.NoError(t, os.MkdirAll(datakit.ConfdDir, 0o755))
	replaceManagerState(t, make(chan *Client, 8), make(chan *Client, 8), map[string]*Client{}, map[string]chan *websocket.Conn{})
	startTestManager(t)
	router.GET("/ws", websocketHandler)
	backend := httptest.NewServer(router)
	t.Cleanup(backend.Close)
	dk := newTestDataKit("real-agent")
	agent, err := ws.NewClient(ws.WithWebsocketAddress("ws"+strings.TrimPrefix(backend.URL, "http")+"/ws"),
		ws.WithDataKit(dk), ws.WithActionHandlers(httpapi.HostActionHandlerMap), ws.WithHeartbeatInterval(100*time.Millisecond))
	require.NoError(t, err)
	agent.Start()
	t.Cleanup(func() {
		agent.Stop()
		require.Eventually(t, func() bool { return !hasLiveDatakit(dk.ConnID) }, 5*time.Second, 10*time.Millisecond)
	})
	require.Eventually(t, func() bool { return hasLiveDatakit(dk.ConnID) }, 5*time.Second, 10*time.Millisecond)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.run(ctx) }()
	t.Cleanup(func() { stop(); <-done })
	content := "[[inputs.cpu]]\n  percpu = true\n"
	revision := ""
	for _, operation := range []string{"create", "update", "delete"} {
		if operation == "update" {
			content = "[[inputs.cpu]]\n  percpu = false\n"
		}
		if operation == "delete" {
			content = ""
		}
		payload, err := json.Marshal(openAPITaskRequest{Operation: operation, Input: "cpu", FileName: "automation.conf", Content: content,
			Targets: []openAPITarget{{HostID: dk.ConnID, Revision: revision}}})
		require.NoError(t, err)
		// Use a different key per operation while exercising normal HTTP auth.
		r := httptest.NewRequest("POST", "/openapi/v1/tasks", strings.NewReader(string(payload)))
		setOpenAPITestHeaders(r, "workspace-1")
		r.Header.Set("Idempotency-Key", operation)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, r)
		require.Equal(t, 202, response.Code, response.Body.String())
		var created struct {
			Content openAPITask `json:"content"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &created))
		require.Eventually(t, func() bool {
			var state string
			return a.db.db.Get(&state, "SELECT state FROM openapi_task_targets WHERE task_id=?", created.Content.ID) == nil && state == "succeeded"
		}, 10*time.Second, 20*time.Millisecond)
		file := filepath.Join(datakit.ConfdDir, "cpu", "automation.conf")
		if operation == "delete" {
			_, err := os.Stat(file)
			require.True(t, os.IsNotExist(err))
			continue
		}
		actual, err := os.ReadFile(file)
		require.NoError(t, err)
		require.Equal(t, content, string(actual))
		response = callOpenAPI(router, "GET", "/openapi/v1/hosts/real-agent/collector-config?input=cpu&file_name=automation.conf", "", "secret")
		require.Equal(t, 200, response.Code, response.Body.String())
		var read struct {
			Content ws.CollectorConfigResult `json:"content"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &read))
		revision = read.Content.Revision
		require.Len(t, revision, 64)
	}
}
