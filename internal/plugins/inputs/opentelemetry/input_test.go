// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/workerpool"
)

func TestRegisterAndTerminate(t *testing.T) {
	for _, tc := range []struct {
		name       string
		http, grpc bool
		threads    int
	}{
		{"http", true, false, 1},
		{"grpc", false, true, 1},
		{"both", true, true, 1},
		{"invalid worker", true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 2 {
				ipt := defaultInput()
				if tc.http {
					ipt.HTTPConfig = &httpConfig{}
				}
				if tc.grpc {
					ipt.ReadEnv(map[string]string{"ENV_INPUT_OTEL_GRPC": `{"addr":"127.0.0.1:0"}`})
					require.NotNil(t, ipt.GRPCConfig)
				}
				ipt.WPConfig = &workerpool.WorkerPoolConfig{Threads: tc.threads}
				ipt.RegHTTPHandler()
				ipt.Terminate()
				ipt.exit()
				select {
				case <-ipt.semStop.Wait():
				default:
					t.Fatal("Terminate did not signal the input to stop")
				}
				require.Equal(t, tc.http && tc.threads > 0, ipt.workerPool != nil)
				if tc.http {
					require.Same(t, ipt, ipt.HTTPConfig.input)
				}
			}
		})
	}
}
