// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"context"
	"net"
	"os"
	"testing"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTCPConnectionDebugOutcomes(t *testing.T) {
	previousMock, previousPolicy := defDialtestingMock, DialtestingDisableInternalNetworkTask
	defDialtestingMock, DialtestingDisableInternalNetworkTask = &prodDialtestingMock{}, false
	t.Cleanup(func() {
		defDialtestingMock, DialtestingDisableInternalNetworkTask = previousMock, previousPolicy
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, listener.Close()) })
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	closedAddress := closed.Addr().String()
	require.NoError(t, closed.Close())
	for actual, address := range map[string]string{
		"established": listener.Addr().String(),
		"refused":     closedAddress,
		"timeout":     os.Getenv("TCP_CONNECTION_DROP_ADDRESS"),
	} {
		t.Run(actual, func(t *testing.T) {
			if address == "" {
				t.Skip("set TCP_CONNECTION_DROP_ADDRESS to verify the debug wrapper with real packet loss")
			}
			host, port, err := net.SplitHostPort(address)
			require.NoError(t, err)
			for _, expected := range []string{"established", "refused", "timeout"} {
				t.Run(expected, func(t *testing.T) {
					prepared, err := prepareDialtestingDebug(context.Background(), &dialtestingDebugRequest{
						TaskType: dt.ClassTCP,
						Task: map[string]interface{}{
							"host": host, "port": port, "timeout": "100ms",
							"success_when": []interface{}{map[string]interface{}{
								"connection": []interface{}{map[string]string{"op": "eq", "target": expected}},
							}},
						},
					}, "tcp-connection-test")
					require.NoError(t, err)
					result, err := executeDialtestingDebug(prepared, "tcp-connection-test")
					require.NoError(t, err)
					assert.Equal(t, actual, result.Fields["connection_status"])
					if expected == actual {
						assert.Equal(t, "success", result.Status)
						assert.Equal(t, "OK", result.Fields["status"])
						assert.Equal(t, int64(1), result.Fields["success"])
						assert.Empty(t, result.ErrorMessage)
					} else {
						assert.Equal(t, "fail", result.Status)
						assert.Equal(t, int64(-1), result.Fields["success"])
						assert.NotEmpty(t, result.ErrorMessage)
					}
				})
			}
		})
	}
}

func TestTCPConnectionDebugReviewRegressions(t *testing.T) {
	previousMock, previousPolicy := defDialtestingMock, DialtestingDisableInternalNetworkTask
	defDialtestingMock, DialtestingDisableInternalNetworkTask = &prodDialtestingMock{}, false
	t.Cleanup(func() {
		defDialtestingMock, DialtestingDisableInternalNetworkTask = previousMock, previousPolicy
	})
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	host, port, err := net.SplitHostPort(closed.Addr().String())
	require.NoError(t, err)
	require.NoError(t, closed.Close())
	for _, tc := range []struct {
		name, logic, target string
		messageRule         map[string]string
		empty, success      bool
	}{
		{name: "empty connection", logic: "and", empty: true},
		{name: "empty connection OR", logic: "or", empty: true},
		{name: "missing response AND", logic: "and", target: "refused"},
		{name: "missing response AND is_not", logic: "and", target: "refused", messageRule: map[string]string{"is_not": "ERROR"}},
		{name: "missing response OR", logic: "or", target: "established"},
		{name: "matching connection OR", logic: "or", target: "refused", success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			messageRule := tc.messageRule
			if messageRule == nil {
				messageRule = map[string]string{"not_contains": "ERROR"}
			}
			connection := []interface{}{}
			if !tc.empty {
				connection = append(connection, map[string]string{"op": "eq", "target": tc.target})
			}
			prepared, err := prepareDialtestingDebug(context.Background(), &dialtestingDebugRequest{
				TaskType: dt.ClassTCP,
				Task: map[string]interface{}{
					"host": host, "port": port, "timeout": "1s", "message": "ping",
					"success_when_logic": tc.logic,
					"success_when": []interface{}{map[string]interface{}{
						"connection":       connection,
						"response_message": []interface{}{messageRule},
					}},
				},
			}, "tcp-review-regression")
			require.NoError(t, err)
			result, err := executeDialtestingDebug(prepared, "tcp-review-regression")
			require.NoError(t, err)
			assert.Equal(t, "refused", result.Fields["connection_status"])
			assert.Equal(t, tc.success, result.Status == "success")
			assert.Equal(t, tc.success, result.Fields["success"] == int64(1))
			assert.NotContains(t, result.Fields, "message_error")
			if !tc.success {
				assert.NotEmpty(t, result.ErrorMessage)
				if tc.empty {
					assert.NotContains(t, result.ErrorMessage, "response message unavailable")
				} else {
					assert.Contains(t, result.ErrorMessage, "response message unavailable")
				}
			}
		})
	}
}
