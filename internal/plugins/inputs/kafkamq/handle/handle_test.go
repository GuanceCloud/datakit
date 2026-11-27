// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package handle

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
)

func TestSecurityLoggingResponseDecodeError(t *testing.T) {
	const marker = "private-test-record"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-category", point.SSecurityLogging)
		w.Header().Set("Content-Type", point.LineProtocol.HTTPContentType())
		_, _ = io.WriteString(w, "audit message=\""+marker+"\"\ninvalid "+marker)
	}))
	defer server.Close()

	var logs bytes.Buffer
	core := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.AddSync(&logs), zap.DebugLevel)
	original := log
	log = logger.DefaultSLogger("sl-response-test")
	log.SetSugar(zap.New(core).Sugar())
	t.Cleanup(func() { log = original })

	(&Handle{Endpoint: server.URL, IsResponsePoint: true}).sendToRemote(nil)
	require.Contains(t, logs.String(), httpapi.ErrInvalidLinePoint.ErrCode)
	require.NotContains(t, logs.String(), marker)
}
