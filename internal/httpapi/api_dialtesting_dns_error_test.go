// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func captureDNSDebugLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previousLogger, previousMock := l.Sugar(), defDialtestingMock
	core := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&logs), zap.DebugLevel)
	l.SetSugar(zap.New(core).Sugar())
	defDialtestingMock = &prodDialtestingMock{}
	t.Cleanup(func() { l.SetSugar(previousLogger); defDialtestingMock = previousMock })
	return &logs
}

func TestDNSDebugInitializationRedactsAuthorization(t *testing.T) {
	const secret = "synthetic-dns-auth-credential"
	config := map[string]any{
		"status": "OK", "domain": "example.com", "dns_server": "resolver.invalid", "protocol": "doh",
		"doh": map[string]any{"url": "https://resolver.invalid/dns-query", "headers": map[string]string{
			"Authorization": `Bearer {{ index "` + secret + `" 999 }}`,
		}},
		"success_when": []any{map[string]any{"response_time": "1s"}},
	}
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	task, err := dt.NewTask(string(raw), &dt.DNSTask{})
	require.NoError(t, err)
	require.NoError(t, task.CheckTask(), "static validation passes before the template is executed")
	for _, mode := range []string{"sync", "async"} {
		t.Run(mode, func(t *testing.T) {
			logs := captureDNSDebugLogs(t)
			manager := newDialtestingDebugManager(testDialtestingDebugConfig())
			previousManager := defaultDialtestingDebugManager
			defaultDialtestingDebugManager = manager
			t.Cleanup(func() { manager.close(); defaultDialtestingDebugManager = previousManager })
			body, err := json.Marshal(&dialtestingDebugRequest{
				RequestID: "f885f759-6886-4267-85a4-6376acecd485", TaskType: "dns", Task: config,
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/v1/dialtesting/debug", bytes.NewReader(body))
			req.Header.Set(dialtestingDebugOwnerHeader, "dns-error-test-owner")
			var result interface{}
			if mode == "sync" {
				result, err = apiDebugDialtestingHandler(nil, req)
				require.Equal(t, ErrInvalidRequest.ErrCode, dialtestingDebugErrorCode(t, err))
			} else {
				result, err = apiCreateDialtestingDebugRun(nil, req)
				require.Equal(t, ErrDialtestingInvalidTask.ErrCode, dialtestingDebugErrorCode(t, err))
			}
			require.Nil(t, result)
			require.ErrorContains(t, err, "invalid DNS task configuration")
			require.Contains(t, logs.String(), "DNS task initialization failed")
			require.NotContains(t, err.Error(), secret)
			require.NotContains(t, logs.String(), secret)
		})
	}
}

type dnsDebugRunErrorMock struct{ prodDialtestingMock }

func (*dnsDebugRunErrorMock) debugRun(dt.ITask) error {
	return errors.New("template execution failed: synthetic-dns-run-credential")
}

func TestDNSDebugExecutionErrorRedactsCredentials(t *testing.T) {
	logs := captureDNSDebugLogs(t)
	prepared, err := prepareDialtestingDebug(context.Background(), &dialtestingDebugRequest{
		TaskType: "dns", Task: map[string]any{
			"status": "OK", "domain": "example.com", "dns_server": "resolver.invalid",
			"success_when": []any{map[string]any{"response_time": "1s"}},
		},
	}, "dns-error-test")
	require.NoError(t, err)
	defDialtestingMock = &dnsDebugRunErrorMock{}
	result, err := executeDialtestingDebug(prepared, "dns-error-test")
	require.Nil(t, result)
	require.ErrorContains(t, err, "DNS task run failed")
	require.Contains(t, logs.String(), "DNS task run failed")
	require.NotContains(t, err.Error(), "synthetic-dns-run-credential")
	require.NotContains(t, logs.String(), "synthetic-dns-run-credential")
}
