// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPipelineDebugCloudBilling(t *testing.T) {
	for _, tc := range []struct {
		name     string
		dataType string
		data     string
		script   string
	}{
		{
			name:     "plain text",
			dataType: "text/plain",
			data:     `{"cost":12.5}`,
			script:   `json(_, cost, "cost")`,
		},
		{
			name:     "line protocol",
			dataType: "application/lineprotocol",
			data:     `cloud_bill,provider=aliyun cost=12.5 1700000000000000000`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			category := point.CloudBilling.String()
			reqBody := &pipelineDebugRequest{
				Pipeline: map[string]map[string]string{
					category: {"cloud_bill": base64.StdEncoding.EncodeToString([]byte(tc.script + "\nadd_key(cost, cost * 2)"))},
				},
				Category:   category,
				ScriptName: "cloud_bill",
				DataType:   tc.dataType,
				Data:       []string{base64.StdEncoding.EncodeToString([]byte(tc.data))},
			}
			body, err := json.Marshal(reqBody)
			require.NoError(t, err)
			resp, err := apiPipelineDebugHandler(httptest.NewRecorder(),
				httptest.NewRequest(http.MethodPost, "/v1/pipeline/debug", bytes.NewReader(body)))
			require.NoError(t, err)
			result, ok := resp.(*pipelineDebugResponse)
			require.True(t, ok)
			require.Empty(t, result.PlErrors)
			require.Len(t, result.PLResults, 1)
			require.Nil(t, result.PLResults[0].RunError)
			pt := result.PLResults[0].Point
			require.NotNil(t, pt)
			assert.Equal(t, "cloud_bill", pt.Name)
			assert.Equal(t, float64(25), pt.Fields["cost"])
			if tc.dataType == "application/lineprotocol" {
				assert.Equal(t, "aliyun", pt.Tags["provider"])
				assert.Equal(t, int64(1700000000), pt.Time)
			}
		})
	}
}

func TestDecodePipelineScriptSizeLimit(t *testing.T) {
	const limit = 10 * 1024 * 1024
	for _, size := range []int{1024*1024 + 1, limit, limit + 1} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			script := strings.Repeat("x", size)
			decoded, err := decodePipeline(map[string]string{
				"billing": base64.StdEncoding.EncodeToString([]byte(script)),
			})
			if size > limit {
				require.EqualError(t, err, "script size exceeds 10MiB limit")
				assert.Nil(t, decoded)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, script, decoded["billing.p"])
		})
	}
}
