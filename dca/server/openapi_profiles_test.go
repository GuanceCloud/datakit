// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestOpenAPIProfileRequestValidation(t *testing.T) {
	valid := openAPITaskRequest{Resource: snmpProfileResource, Operation: "create", Input: "snmp", FileName: "vendor.yaml",
		Content: "extends: [generic-router.yaml]\nsysobjectid: '1.3.6.1.4.1.9876543999'", Targets: []openAPITarget{{HostID: "host"}}}
	require.NoError(t, valid.validate())
	for _, mutate := range []func(*openAPITaskRequest){
		func(p *openAPITaskRequest) { p.Resource = "arbitrary" },
		func(p *openAPITaskRequest) { p.FileName = "../vendor.yaml" },
		func(p *openAPITaskRequest) { p.FileName = "snmp.conf" },
		func(p *openAPITaskRequest) { p.Input = "cpu" },
		func(p *openAPITaskRequest) { p.Content = "device: [broken" },
		func(p *openAPITaskRequest) { p.Content = "" },
		func(p *openAPITaskRequest) { p.Content = "- invalid-root" },
		func(p *openAPITaskRequest) { p.Operation = "delete"; p.Content = "" },
		func(p *openAPITaskRequest) { p.Operation = "reload"; p.Content = ""; p.Input = ""; p.FileName = "" },
	} {
		p := valid
		mutate(&p)
		require.Error(t, p.validate())
	}
}

func TestOpenAPIProfileCatalogAndDeletePrecheck(t *testing.T) {
	a, router := newTestOpenAPI(t)
	require.NoError(t, a.db.Insert(newTestDataKit("local")))
	a.execute = func(_ context.Context, action string, _ *ws.DataKit, data ws.ActionData) (*ws.DCAResponse, error) {
		switch action {
		case ws.GetDatakitStatsAction:
			return &ws.DCAResponse{Success: true, Code: 200, Content: map[string]bool{"snmp_profile_batch_supported": true}}, nil
		case ws.ListSNMPProfilesAction:
			return &ws.DCAResponse{Success: true, Content: []map[string]string{
				{"fileName": "custom.yaml", "category": "custom", "path": "/private/custom.yaml"},
				{"fileName": "builtin.yaml", "category": "builtin"}, {"fileName": "../escape.yaml", "category": "custom"},
			}}, nil
		case ws.ValidateSNMPProfileAction:
			var body struct {
				Category string `json:"category"`
				Delete   bool   `json:"delete"`
			}
			require.NoError(t, json.Unmarshal([]byte(data.Body), &body))
			require.Equal(t, "custom", body.Category)
			require.True(t, body.Delete)
			return &ws.DCAResponse{Code: 400, ErrorCode: "snmp.profile.validation.failed", Message: "private config body"}, nil
		case ws.GetSNMPProfileAction:
			require.Equal(t, "builtin", data.Query.Get("category"))
			require.Equal(t, "builtin.yaml", data.Query.Get("fileName"))
			return &ws.DCAResponse{Success: true, Content: map[string]string{"content": "device: {vendor: builtin}", "revision": "template-revision"}}, nil
		default:
			t.Fatalf("unexpected mutation during precheck: %s", action)
			return nil, nil
		}
	}
	response := callOpenAPI(router, "GET", "/openapi/v1/hosts/local/snmp-profiles", "", "secret")
	require.Equal(t, 200, response.Code)
	require.Contains(t, response.Body.String(), "custom.yaml")
	require.Contains(t, response.Body.String(), `"files":["custom.yaml"]`)
	require.Contains(t, response.Body.String(), `"templates":["builtin.yaml"]`)
	for _, forbidden := range []string{"private", "escape.yaml"} {
		require.NotContains(t, response.Body.String(), forbidden)
	}
	response = callOpenAPI(router, "GET", "/openapi/v1/hosts/local/snmp-profile?category=builtin&file_name=builtin.yaml", "", "secret")
	require.Equal(t, 200, response.Code)
	require.Contains(t, response.Body.String(), "vendor: builtin")
	response = callOpenAPI(router, "GET", "/openapi/v1/hosts/local/snmp-profile?category=arbitrary&file_name=builtin.yaml", "", "secret")
	require.Equal(t, 400, response.Code)
	response = callOpenAPI(router, "POST", "/openapi/v1/hosts/local/snmp-profile/validate", `{"operation":"delete","file_name":"custom.yaml"}`, "secret")
	require.Equal(t, 400, response.Code)
	require.Contains(t, response.Body.String(), "snmp.profile.validation.failed")
	require.NotContains(t, response.Body.String(), "private config body")
}

func TestOpenAPIProfileTaskContinuesAfterValidationAndCapabilityFailures(t *testing.T) {
	a, router := newTestOpenAPI(t)
	clients := map[string]*Client{}
	for _, name := range []string{"good", "invalid", "legacy"} {
		dk := newTestDataKit(name)
		require.NoError(t, a.db.Insert(dk))
		clients[name] = &Client{DataKit: dk}
	}
	replaceManagerState(t, Manager.Register, Manager.Unregister, clients, map[string]chan *websocket.Conn{})
	var writes, reloads atomic.Int32
	a.execute = func(_ context.Context, action string, dk *ws.DataKit, data ws.ActionData) (*ws.DCAResponse, error) {
		switch action {
		case ws.GetDatakitStatsAction:
			return &ws.DCAResponse{Success: true, Content: map[string]bool{"snmp_profile_batch_supported": dk.ConnID != "legacy"}}, nil
		case ws.SaveSNMPProfileAction:
			require.NotEqual(t, "legacy", dk.ConnID)
			writes.Add(1)
			require.Contains(t, data.Body, `"category":"custom"`)
			require.Contains(t, data.Body, `"isNew":true`)
			if dk.ConnID == "invalid" {
				return &ws.DCAResponse{Code: 400, ErrorCode: "snmp.profile.validation.failed", Message: "secret config"}, nil
			}
		case ws.ReloadDatakitAction:
			require.Equal(t, "good", dk.ConnID)
			reloads.Add(1)
		default:
			t.Errorf("unexpected action %s", action)
		}
		return &ws.DCAResponse{Success: true, Code: 200}, nil
	}
	body := `{"resource":"snmp_profile","operation":"create","input":"snmp","file_name":"vendor.yaml","content":"device: {vendor: test}","apply":"reload","targets":[{"host_id":"good"},{"host_id":"invalid"},{"host_id":"legacy"}]}`
	response := callOpenAPI(router, "POST", "/openapi/v1/tasks", body, "secret")
	require.Equal(t, 202, response.Code, response.Body.String())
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
	response = callOpenAPI(router, "GET", "/openapi/v1/tasks/"+created.Content.ID+"/targets", "", "secret")
	require.Contains(t, response.Body.String(), "snmp.profile.validation.failed")
	require.Contains(t, response.Body.String(), "snmp.profile.batch.unsupported")
	require.Contains(t, response.Body.String(), `"state":"succeeded"`)
	require.NotContains(t, response.Body.String(), "secret config")
	require.EqualValues(t, 2, writes.Load())
	require.EqualValues(t, 1, reloads.Load())
	info := callOpenAPI(router, "GET", "/openapi/v1/tasks/"+created.Content.ID, "", "secret")
	require.Contains(t, info.Body.String(), `"resource":"snmp_profile"`)
	require.NotContains(t, info.Body.String(), "device: {vendor: test}")
}
