// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2024-present Guance, Inc.

package io

import (
	"bytes"
	stdio "io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils"
	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/dataway"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestFeedAwsLambda(t *testing.T) {
	output := &awsLambdaOutput{cache: map[point.Category]*SafeSlice[[]*point.Point, *point.Point]{
		point.Metric: NewSafeSlice[[]*point.Point](256),
	}}
	wg := &sync.WaitGroup{}
	for i := 0; i < 1000; i++ {
		wg.Add(1)
		go func() {
			err := output.Write(&feedData{
				cat: point.Metric,
				pts: make([]*point.Point, 100),
			})
			assert.NoError(t, err)
			wg.Done()
		}()
	}
	wg.Wait()
}

func TestAWSLambdaShutdownDrain(t *testing.T) {
	for _, scenario := range []string{"after-exit", "during-upload", "body-timeout", "retry-after"} {
		t.Run(scenario, func(t *testing.T) {
			oldExit, oldIO, oldLog := datakit.Exit, defIO, log
			datakit.Exit = cliutils.NewSem()
			var logs bytes.Buffer
			core := zapcore.NewCore(zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()), zapcore.Lock(zapcore.AddSync(&logs)), zap.WarnLevel)
			log = logger.DefaultSLogger("lambda-upload-test")
			log.SetSugar(zap.New(core).Sugar())
			t.Cleanup(func() { datakit.Exit, defIO, log = oldExit, oldIO, oldLog })
			var requests, accepted atomic.Int32
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := stdio.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.NotEmpty(t, body)
				requests.Add(1)
				switch scenario {
				case "during-upload":
					datakit.Exit.Close()
					time.Sleep(20 * time.Millisecond)
				case "body-timeout":
					w.Header().Set("Content-Length", "100")
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
					<-r.Context().Done()
					return
				case "retry-after":
					w.Header().Set("Retry-After", "300")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				accepted.Add(1)
			}))
			defer ts.Close()
			dw := dataway.NewDefaultDataway()
			dw.RetryDelay = 0
			require.NoError(t, dw.Init(dataway.WithURLs(ts.URL)))
			for _, ep := range dw.GetEndpoints() {
				defer ep.CloseIdleConnections()
			}
			defIO = getIO()
			defIO.dw = dw
			output := &awsLambdaOutput{cache: map[point.Category]*SafeSlice[[]*point.Point, *point.Point]{
				point.Logging: NewSafeSlice[[]*point.Point](16),
			}}
			require.NoError(t, output.Write(&feedData{cat: point.Logging, pts: point.RandPoints(1)}))
			if scenario == "body-timeout" || scenario == "retry-after" {
				output.cache[point.Metric] = NewSafeSlice[[]*point.Point](16)
				require.NoError(t, output.Write(&feedData{cat: point.Metric, pts: point.RandPoints(1)}))
			}
			if scenario != "during-upload" {
				datakit.Exit.Close()
			}
			start := time.Now()
			output.flush()
			assert.Less(t, time.Since(start), 3*time.Second, "shutdown must bound response reads and Retry-After waits")
			assert.EqualValues(t, 1, requests.Load(), "the final batch must be sent after exit")
			if scenario == "after-exit" || scenario == "during-upload" {
				assert.EqualValues(t, 1, accepted.Load())
				assert.Zero(t, logs.Len(), "a healthy final upload must not be reported as canceled")
			} else {
				assert.Positive(t, logs.Len(), "failed final uploads must remain observable")
			}
			for _, cache := range output.cache {
				assert.Empty(t, cache.Reset(true))
			}
		})
	}
}
