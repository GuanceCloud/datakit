// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func prepareTaskStorageTest(t *testing.T, apply string) (*openAPI, *openAPITask, string) {
	t.Helper()
	a, router := newTestOpenAPI(t)
	dk := newTestDataKit("storage-node")
	require.NoError(t, a.db.Insert(dk))
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{dk.ConnID: {DataKit: dk}}, map[string]chan *websocket.Conn{})
	for _, key := range []string{"first", "second"} {
		body := fmt.Sprintf(`{"operation":"create","input":"cpu","file_name":"storage.conf","content":"[[inputs.cpu]]","apply":%q,"targets":[{"host_id":"storage-node"}]}`, apply)
		req := httptest.NewRequest("POST", "/openapi/v1/tasks", strings.NewReader(body))
		setOpenAPITestHeaders(req, "workspace-1")
		req.Header.Set("Idempotency-Key", key)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		require.Equal(t, 202, response.Code, response.Body.String())
	}
	task, host, err := a.claim(context.Background())
	require.NoError(t, err)
	require.Equal(t, "first", task.IdempotencyKey)
	return a, task, host
}

func TestOpenAPITaskStorageRecoveryDoesNotReplayActions(t *testing.T) {
	for _, test := range []struct {
		name, apply, trigger string
		callsBeforeRecovery  int32
		uncertain            bool
	}{
		{name: "before-write", apply: "save", trigger: "BEFORE UPDATE ON openapi_task_targets WHEN NEW.config_status='running'", callsBeforeRecovery: 0},
		{name: "before-apply", apply: "reload", trigger: "BEFORE UPDATE ON openapi_task_targets WHEN NEW.apply_status='running'", callsBeforeRecovery: 1},
		{name: "write-result", apply: "save", trigger: "BEFORE UPDATE ON openapi_task_targets WHEN NEW.state='succeeded'", callsBeforeRecovery: 1},
		{name: "apply-result", apply: "reload", trigger: "BEFORE UPDATE ON openapi_task_targets WHEN NEW.state='succeeded'", callsBeforeRecovery: 2},
		{name: "task-completion", apply: "reload", trigger: "BEFORE UPDATE ON openapi_tasks WHEN NEW.state='completed'", callsBeforeRecovery: 2},
		{name: "uncertain-result", apply: "save", trigger: "BEFORE UPDATE ON openapi_task_targets WHEN NEW.state='unconfirmed'", callsBeforeRecovery: 1, uncertain: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, task, host := prepareTaskStorageTest(t, test.apply)
			_, err := a.db.Exec("CREATE TRIGGER fail_storage " + test.trigger + " BEGIN SELECT RAISE(FAIL,'temporary storage failure'); END")
			require.NoError(t, err)
			var configCalls, applyCalls atomic.Int32
			a.execute = func(_ context.Context, action string, _ *ws.DataKit, _ ws.ActionData) (*ws.DCAResponse, error) {
				if action == ws.CollectorConfigAction {
					configCalls.Add(1)
					if test.uncertain {
						return nil, errors.New("connection lost")
					}
				} else {
					applyCalls.Add(1)
				}
				return &ws.DCAResponse{Success: true, Code: 200}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); a.runTarget(ctx, task, host) }()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("storage retry did not stop")
				}
			})
			require.Eventually(t, func() bool { return configCalls.Load()+applyCalls.Load() == test.callsBeforeRecovery }, 5*time.Second, time.Millisecond)
			select {
			case <-done:
				t.Fatal("worker abandoned a running target while result storage was unavailable")
			case <-time.After(100 * time.Millisecond):
			}
			var state string
			require.NoError(t, a.db.db.Get(&state, "SELECT state FROM openapi_task_targets WHERE task_id=?", task.ID))
			require.Equal(t, "running", state, "host claim must remain until the target and parent completion commit together")
			_, _, err = a.claim(context.Background())
			require.ErrorIs(t, err, sql.ErrNoRows)
			require.Equal(t, test.callsBeforeRecovery, configCalls.Load()+applyCalls.Load(), "storage retries must not dispatch actions")
			_, err = a.db.Exec("DROP TRIGGER fail_storage")
			require.NoError(t, err)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("worker did not recover after storage became available")
			}
			require.NoError(t, a.db.db.Get(&state, "SELECT state FROM openapi_tasks WHERE id=?", task.ID))
			require.Equal(t, "completed", state)
			var result openAPITargetResult
			require.NoError(t, a.db.db.Get(&result, "SELECT * FROM openapi_task_targets WHERE task_id=?", task.ID))
			if test.uncertain {
				require.Equal(t, "unconfirmed", result.State)
				require.Equal(t, "config.result_unknown", result.ErrorCode)
			} else {
				require.Equal(t, "succeeded", result.State)
				require.Equal(t, "succeeded", result.ConfigStatus)
				if test.apply == "reload" {
					require.Equal(t, "succeeded", result.ApplyStatus)
				}
			}
			require.EqualValues(t, 1, configCalls.Load())
			if test.apply == "reload" {
				require.EqualValues(t, 1, applyCalls.Load())
			} else {
				require.Zero(t, applyCalls.Load())
			}
			next, nextHost, err := a.claim(context.Background())
			require.NoError(t, err)
			require.Equal(t, "second", next.IdempotencyKey)
			require.Equal(t, host, nextHost)
		})
	}
}

func TestOpenAPITaskStorageShutdownLeavesClaimForStartupReconciliation(t *testing.T) {
	a, task, host := prepareTaskStorageTest(t, "save")
	_, err := a.db.Exec("CREATE TRIGGER fail_storage BEFORE UPDATE ON openapi_task_targets WHEN NEW.state='succeeded' BEGIN SELECT RAISE(FAIL,'storage unavailable'); END")
	require.NoError(t, err)
	var calls atomic.Int32
	a.execute = func(context.Context, string, *ws.DataKit, ws.ActionData) (*ws.DCAResponse, error) {
		calls.Add(1)
		return &ws.DCAResponse{Success: true, Code: 200}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); a.runTarget(ctx, task, host) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("storage retry did not stop")
		}
	})
	require.Eventually(t, func() bool { return calls.Load() == 1 }, 5*time.Second, time.Millisecond)
	select {
	case <-done:
		t.Fatal("worker abandoned pending finalization")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown blocked on storage retry")
	}
	_, err = a.db.Exec("DROP TRIGGER fail_storage")
	require.NoError(t, err)
	require.NoError(t, a.init())
	var state string
	require.NoError(t, a.db.db.Get(&state, "SELECT state FROM openapi_task_targets WHERE task_id=?", task.ID))
	require.Equal(t, "unconfirmed", state)
	_, _, err = a.claim(context.Background())
	require.ErrorIs(t, err, sql.ErrNoRows, "queued work must remain paused after restart")
	require.EqualValues(t, 1, calls.Load(), "startup reconciliation must not replay the action")
}
