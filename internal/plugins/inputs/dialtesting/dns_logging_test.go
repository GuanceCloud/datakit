// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type dnsRejectedTokenSender struct{ emptySender }

func (*dnsRejectedTokenSender) checkToken(string, string, string) (bool, error) { return false, nil }

func TestDNSRunErrorsDoNotLogSecrets(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		timeout string
		message string
	}{
		{"token rejected after valid initialization", "1s", "invalid token"},
		{"initialization failure", "61s", "DNS task execution failed"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var logs bytes.Buffer
			core := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&logs), zap.DebugLevel)
			previousLogger, previousWorker := l.Sugar(), dialWorker
			l.SetSugar(zap.New(core).Sugar())
			dialWorker = &worker{sender: &dnsRejectedTokenSender{}}
			t.Cleanup(func() { l.SetSugar(previousLogger); dialWorker = previousWorker })
			raw, err := json.Marshal(map[string]any{
				"external_id": "dns-log-test", "status": "OK", "frequency": "1m",
				"domain": "example.com", "dns_server": "127.0.0.1", "timeout": scenario.timeout,
				"access_key": "log-ak-secret", "post_url": "http://example.invalid?token=log-token-secret",
				"certificate":  map[string]any{"certificate": "log-client-certificate", "private_key": "log-private-key-secret"},
				"doh":          map[string]any{"url": "https://example.invalid/dns-query", "headers": map[string]string{"Authorization": "log-auth-secret"}},
				"config_vars":  []any{map[string]any{"name": "PASSWORD", "value": "log-config-secret", "secure": true}},
				"success_when": []any{map[string]any{"response_time": "1s"}},
			})
			require.NoError(t, err)
			task, err := dt.NewTask(string(raw), &dt.DNSTask{})
			require.NoError(t, err)
			if scenario.timeout == "1s" {
				require.NoError(t, task.CheckTask())
			}
			protectedRun(newDialer(task, defaultInput()))
			require.Contains(t, logs.String(), scenario.message)
			require.Contains(t, logs.String(), "dns-log-test")
			for _, secret := range []string{"log-ak-secret", "log-token-secret", "log-private-key-secret", "log-auth-secret", "log-config-secret"} {
				require.NotContains(t, logs.String(), secret)
				require.Equal(t, "DNS task execution failed", taskErrorForLog(task, errors.New("template failed: "+secret)))
			}
		})
	}
}
