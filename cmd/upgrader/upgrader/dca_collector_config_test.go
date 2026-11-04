// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package upgrader

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestCollectorConfigProxyPreservesConflictAndRequest(t *testing.T) {
	old := dkClient
	dkClient = &hostDatakitClient{}
	t.Cleanup(func() { dkClient = old })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/v1/dca/collector-config", r.URL.Path)
		require.Empty(t, r.Header.Get("DF-API-KEY"))
		var p ws.CollectorConfigRequest
		require.NoError(t, json.NewDecoder(r.Body).Decode(&p))
		require.Equal(t, "update", p.Operation)
		require.Equal(t, "cpu.conf", p.FileName)
		_, _ = w.Write([]byte(`{"success":false,"code":409,"errorCode":"collector.config.conflict"}`))
	}))
	t.Cleanup(server.Close)
	response := &ws.DCAResponse{}
	data := &ws.ActionData{Body: `{"operation":"update","input":"cpu","file_name":"cpu.conf"}`}
	collectorConfigAction(nil, response, data, &ws.DataKit{URL: server.URL})
	require.False(t, response.Success)
	require.Equal(t, 409, response.Code)
	require.Equal(t, "collector.config.conflict", response.ErrorCode)
	collectorConfigAction(nil, response, data, &ws.DataKit{})
	require.Equal(t, 502, response.Code)
	require.Equal(t, "collector.config.unavailable", response.ErrorCode)
}
