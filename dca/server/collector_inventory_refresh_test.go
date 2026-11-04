// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestCollectorInventoryStatsFormats(t *testing.T) {
	for _, test := range []struct {
		body string
		want []string
	}{
		{`{"enabled_input_list":{"cpu":{"instances":1},"mem":{"instances":2},"disk":{"instances":0}},"config":{"token":"PRIVATE"}}`, []string{"cpu", "mem"}},
		{`{"enabled_inputs":[{"input":"snmp","instances":1},{"input":"disk","instances":0}]}`, []string{"snmp"}},
		{`{"enabled_input_list":{}}`, []string{}},
	} {
		var content any
		require.NoError(t, json.Unmarshal([]byte(test.body), &content))
		names, err := collectorNamesFromStats(content)
		require.NoError(t, err)
		require.Equal(t, test.want, names)
	}
	_, err := collectorNamesFromStats(map[string]any{"available_inputs": []string{"cpu"}})
	require.Error(t, err, "available templates do not prove any collector is running")
}

func TestLegacyCollectorInventoryBackfillAndMetadataPreservation(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("legacy")
	require.Nil(t, dk.EnabledInputs)
	require.NoError(t, db.Insert(dk))
	client := &Client{ID: dk.ConnID, DataKit: dk}
	manager := &ClientManager{Clients: map[string]*Client{dk.ConnID: client}}
	refresh := newCollectorInventoryRefresher(db, manager)
	calls := 0
	refresh.fetch = func(context.Context, *ws.DataKit) (*ws.DCAResponse, error) {
		calls++
		return &ws.DCAResponse{Success: true, Content: map[string]any{"enabled_input_list": map[string]any{"snmp": map[string]int{"instances": 1}}}}, nil
	}
	refresh.refresh(context.Background())
	var inputs string
	require.NoError(t, db.db.Get(&inputs, "SELECT inputs FROM collector_inventory WHERE conn_id=?", dk.ConnID))
	require.JSONEq(t, `["snmp"]`, inputs)
	require.NoError(t, db.UpdateGlobalHostTags(dk))
	require.NoError(t, db.db.Get(&inputs, "SELECT inputs FROM collector_inventory WHERE conn_id=?", dk.ConnID))
	require.JSONEq(t, `["snmp"]`, inputs, "legacy pushes must not erase a fetched inventory")
	refresh.refresh(context.Background())
	require.Equal(t, 1, calls, "fresh inventories must not issue repeated stats requests")
	where, args, err := hostWhereSQL(dk.WorkspaceUUID, `{"relation":"and","items":[{"field":"collectors","operator":"in","value":["snmp"]}]}`, "")
	require.NoError(t, err)
	var count int
	require.NoError(t, db.db.Get(&count, "SELECT count(*) FROM datakit "+where, args...))
	require.Equal(t, 1, count, "the backfilled inventory must drive actual filtering")
	dk.EnabledInputs = []string{}
	require.NoError(t, db.UpdateGlobalHostTags(dk))
	require.NoError(t, db.db.Get(&inputs, "SELECT inputs FROM collector_inventory WHERE conn_id=?", dk.ConnID))
	require.JSONEq(t, `[]`, inputs, "an explicit empty native inventory must clear old collectors")
}

func TestInventoryBackfillRejectsReplacedSessionsAndBacksOffFailures(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("legacy-replaced")
	require.NoError(t, db.Insert(dk))
	client := &Client{ID: dk.ConnID, DataKit: dk}
	manager := &ClientManager{Clients: map[string]*Client{dk.ConnID: client}}
	refresh := newCollectorInventoryRefresher(db, manager)
	refresh.fetch = func(context.Context, *ws.DataKit) (*ws.DCAResponse, error) {
		manager.Lock()
		manager.Clients[dk.ConnID] = &Client{ID: dk.ConnID, DataKit: dk}
		manager.Unlock()
		return &ws.DCAResponse{Success: true, Content: map[string]any{"enabled_input_list": map[string]any{}}}, nil
	}
	refresh.refresh(context.Background())
	var count int
	require.NoError(t, db.db.Get(&count, "SELECT count(*) FROM collector_inventory"))
	require.Zero(t, count, "a replaced socket's reply must not write inventory")
	calls := 0
	refresh.fetch = func(context.Context, *ws.DataKit) (*ws.DCAResponse, error) {
		calls++
		return nil, fmt.Errorf("offline")
	}
	refresh.refresh(context.Background())
	refresh.refresh(context.Background())
	require.Equal(t, 1, calls)
}

func TestInventoryBackfillLimitsConcurrencyAndSkipsNativeReportersAndAIX(t *testing.T) {
	db := withTestDatakitDB(t)
	manager := &ClientManager{Clients: map[string]*Client{}}
	for i := 0; i < 17; i++ {
		dk := newTestDataKit(fmt.Sprintf("node-%02d", i))
		if i == 16 {
			dk.OS = "aix"
		}
		if i == 15 {
			dk.EnabledInputs = []string{"native"}
		}
		require.NoError(t, db.Insert(dk))
		manager.Clients[dk.ConnID] = &Client{ID: dk.ConnID, DataKit: dk}
	}
	refresh := newCollectorInventoryRefresher(db, manager)
	var active, maximum, calls atomic.Int32
	gate := make(chan struct{})
	refresh.fetch = func(ctx context.Context, dk *ws.DataKit) (*ws.DCAResponse, error) {
		if dk.ConnID == "node-15" {
			return nil, fmt.Errorf("native reporter must not be queried")
		}
		calls.Add(1)
		current := active.Add(1)
		defer active.Add(-1)
		for previous := maximum.Load(); current > previous && !maximum.CompareAndSwap(previous, current); previous = maximum.Load() {
		}
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return &ws.DCAResponse{Success: true, Content: map[string]any{"enabled_input_list": map[string]any{}}}, nil
	}
	done := make(chan struct{})
	go func() { defer close(done); refresh.refresh(context.Background()) }()
	require.Eventually(t, func() bool { return active.Load() == 5 }, time.Second, time.Millisecond)
	close(gate)
	<-done
	require.EqualValues(t, 5, maximum.Load())
	require.EqualValues(t, 15, calls.Load())
}
