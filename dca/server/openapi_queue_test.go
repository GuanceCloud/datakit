// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOpenAPIQueueSerializesSameHostAcrossTasks(t *testing.T) {
	a, router := newTestOpenAPI(t)
	require.NoError(t, a.db.Insert(newTestDataKit("node-1")))
	require.NoError(t, a.db.Insert(newTestDataKit("node-2")))
	for index, targets := range []string{`[{"host_id":"node-1"}]`, `[{"host_id":"node-1"},{"host_id":"node-2"}]`} {
		body := `{"operation":"create","input":"cpu","file_name":"cpu.conf","content":"[[inputs.cpu]]","targets":` + targets + `}`
		req := httptest.NewRequest("POST", "/openapi/v1/tasks", strings.NewReader(body))
		setOpenAPITestHeaders(req, "workspace-1")
		req.Header.Set("Idempotency-Key", []string{"first", "second"}[index])
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, 202, rec.Code, rec.Body.String())
	}
	// Even submissions in the same millisecond retain insertion order.
	_, err := a.db.Exec("UPDATE openapi_tasks SET created_at=1")
	require.NoError(t, err)
	first, host, err := a.claim(context.Background())
	require.NoError(t, err)
	require.Equal(t, "first", first.IdempotencyKey)
	require.Equal(t, "node-1", host)
	second, otherHost, err := a.claim(context.Background())
	require.NoError(t, err)
	require.Equal(t, "second", second.IdempotencyKey)
	require.Equal(t, "node-2", otherHost, "independent hosts need not wait for the whole earlier task")
	_, _, err = a.claim(context.Background())
	require.ErrorIs(t, err, sql.ErrNoRows, "a second task cannot run on node-1 concurrently")
	require.NoError(t, a.targetState(context.Background(), first.ID, host, "succeeded", "succeeded", "not_requested", ""))
	next, nextHost, err := a.claim(context.Background())
	require.NoError(t, err)
	require.Equal(t, second.ID, next.ID)
	require.Equal(t, "node-1", nextHost)
}
