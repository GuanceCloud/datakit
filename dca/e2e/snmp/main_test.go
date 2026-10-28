// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build integration && (linux || darwin)

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	dkfilter "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/filter"
)

func TestFixturePullReturnsDatawayDocument(t *testing.T) {
	recorder := httptest.NewRecorder()
	newFixtureHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/datakit/pull?token=e2e-local&filters=true", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &fields))
	require.Contains(t, fields, "filters")
	require.NotContains(t, fields, "errorCode")
	require.NotContains(t, fields, "content")
	// Decode with the real collector's contract, including its duration unit.
	var document dkfilter.Filters
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &document))
	require.NotNil(t, document.Filters)
	require.Empty(t, document.Filters)
	require.Equal(t, 30*time.Second, document.PullInterval)
}

func TestFixtureConsoleSuccessDoesNotReportAuthenticationFailure(t *testing.T) {
	handler := newFixtureHandler()
	for _, code := range []string{"manager", "viewer", "invalid"} {
		t.Run(code, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/auth-token/get?auth_code="+code, nil))
			var response map[string]any
			require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
			if code == "invalid" {
				require.Equal(t, false, response["success"])
				require.Equal(t, "auth.failed", response["errorCode"])
			} else {
				require.Equal(t, true, response["success"])
				require.NotContains(t, response, "errorCode")
			}
		})
	}
}

func TestFixtureUnknownRouteIsNotCachedAsSuccessfulData(t *testing.T) {
	recorder := httptest.NewRecorder()
	newFixtureHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/v1/unknown-pull-endpoint", nil))
	require.Equal(t, http.StatusNotFound, recorder.Code)
}
