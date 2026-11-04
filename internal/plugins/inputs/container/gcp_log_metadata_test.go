// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/constants"
	"github.com/GuanceCloud/pipeline-go/lang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline/plval"
)

func metadataTestPoint(t *testing.T, ipt *Input, body string, tags map[string]string) *point.Point {
	t.Helper()
	var entry cloudLogEntry
	require.NoError(t, json.Unmarshal([]byte(body), &entry))
	c := &gcpCloudLoggingCollector{ipt: ipt}
	return c.buildLogPoint(&entry, time.Unix(100, 0), "original body", &logConfig{
		Source: "app", Service: "service", Tags: tags,
	}, &containerLogInfo{})
}

func TestCloudLogMetadataSelection(t *testing.T) {
	ipt := newInput()
	body := `{"trace":"projects/p/traces/abc","spanId":"00001234","traceSampled":false,
		"labels":{"app":"<orders>&","private":"excluded"},"resource":{"labels":{"app":"resource"}},
		"httpRequest":{"requestUrl":"https://example.test/?x=1&y=<2>","status":200,"cacheHit":false,
		"requestSize":9007199254740993,"responseSize":"9223372036854775807","future":"unknown"}}`
	disabled := metadataTestPoint(t, ipt, body, nil)
	assert.Nil(t, disabled.KVs().Get("gcp_trace"))
	ipt.GCPCloudLoggingMetadataEnabled = true
	empty := metadataTestPoint(t, ipt, body, nil)
	assert.Equal(t, "projects/p/traces/abc", empty.Get("gcp_trace"))
	assert.Equal(t, "00001234", empty.Get("gcp_span_id"))
	assert.Equal(t, false, empty.Get("gcp_trace_sampled"))
	assert.Nil(t, empty.KVs().Get("gcp_log_labels"))
	assert.Nil(t, empty.KVs().Get("gcp_http_request"))
	ipt.GCPCloudLoggingLabelKeys = []string{"APP", "app", "app"}
	ipt.GCPCloudLoggingHTTPFields = []string{"requestUrl", "status", "cacheHit", "requestSize", "responseSize", "future"}
	pt := metadataTestPoint(t, ipt, body, nil)
	assert.Equal(t, `{"app":"<orders>&"}`, pt.Get("gcp_log_labels"))
	assert.Equal(t, `{"requestUrl":"https://example.test/?x=1&y=<2>","status":200,"cacheHit":false,"requestSize":9007199254740993,"responseSize":"9223372036854775807"}`, pt.Get("gcp_http_request"))
	assert.Equal(t, "original body", pt.Get("message"))
	assert.Equal(t, disabled.Name(), pt.Name())
	assert.Equal(t, disabled.Time(), pt.Time())
	for _, kv := range disabled.KVs() {
		assert.Equal(t, kv, pt.KVs().Get(kv.Key))
	}
	for _, key := range []string{"gcp_trace", "gcp_span_id", "gcp_trace_sampled", "gcp_log_labels", "gcp_http_request"} {
		assert.False(t, pt.KVs().Get(key).IsTag)
	}
	for _, missing := range []string{`{}`, `{"trace":null,"spanId":null,"traceSampled":null,"labels":null,"httpRequest":null}`} {
		pt := metadataTestPoint(t, ipt, missing, nil)
		assert.Equal(t, disabled.KVs(), pt.KVs())
	}
}

func TestCloudLogMetadataInvalidMembers(t *testing.T) {
	ipt := newInput()
	ipt.GCPCloudLoggingMetadataEnabled = true
	ipt.GCPCloudLoggingLabelKeys = []string{"good", "bad", "null"}
	ipt.GCPCloudLoggingHTTPFields = []string{"requestUrl", "cacheHit", "status", "requestSize", "responseSize"}
	pt := metadataTestPoint(t, ipt, `{"trace":42,"spanId":[],"traceSampled":"false",
		"labels":{"good":"kept","bad":123,"null":null},
		"httpRequest":{"requestUrl":"https://example.test","cacheHit":"false","status":2147483648,
		"requestSize":9223372036854775808,"responseSize":"9007199254740993"}}`, nil)
	assert.Equal(t, "original body", pt.Get("message"))
	assert.Equal(t, `{"good":"kept"}`, pt.Get("gcp_log_labels"))
	assert.Equal(t, `{"requestUrl":"https://example.test","responseSize":"9007199254740993"}`, pt.Get("gcp_http_request"))
	assert.JSONEq(t, `{"trace":["invalid_type"],"span_id":["invalid_type"],"trace_sampled":["invalid_type"],"labels":["invalid_type"],"http_request":["invalid_type"]}`, pt.Get(cloudLogMetadataOmitted).(string))
	pt = metadataTestPoint(t, ipt, `{"labels":[],"httpRequest":true,"traceSampled":false}`, nil)
	assert.Equal(t, false, pt.Get("gcp_trace_sampled"))
	assert.JSONEq(t, `{"labels":["invalid_type"],"http_request":["invalid_type"]}`, pt.Get(cloudLogMetadataOmitted).(string))
}

func TestCloudLogMetadataLimits(t *testing.T) {
	ipt := newInput()
	ipt.GCPCloudLoggingMetadataEnabled = true
	ipt.GCPCloudLoggingLabelKeys = []string{"large", "small"}
	ipt.GCPCloudLoggingHTTPFields = []string{"requestUrl", "status"}
	large := strings.Repeat("界", 1400)
	pt := metadataTestPoint(t, ipt, string(metadataJSON(map[string]any{
		"trace": large, "spanId": "kept", "labels": map[string]any{"large": large, "small": "kept"},
		"httpRequest": map[string]any{"requestUrl": large, "status": 200},
	})), nil)
	assert.Nil(t, pt.KVs().Get("gcp_trace"))
	assert.Equal(t, "kept", pt.Get("gcp_span_id"))
	assert.Equal(t, `{"small":"kept"}`, pt.Get("gcp_log_labels"))
	assert.Equal(t, `{"status":200}`, pt.Get("gcp_http_request"))
	assert.JSONEq(t, `{"trace":["item_too_large"],"labels":["item_too_large"],"http_request":["item_too_large"]}`, pt.Get(cloudLogMetadataOmitted).(string))

	labels := map[string]string{}
	ipt.GCPCloudLoggingLabelKeys = nil
	for i := 0; i < 40; i++ {
		key := fmt.Sprintf("key%02d", i)
		ipt.GCPCloudLoggingLabelKeys = append(ipt.GCPCloudLoggingLabelKeys, key)
		labels[key] = strings.Repeat("\"\\\n界", 200)
	}
	body := string(metadataJSON(map[string]any{"labels": labels, "traceSampled": false}))
	pt = metadataTestPoint(t, ipt, body, nil)
	assert.JSONEq(t, `{"labels":["total_too_large"]}`, pt.Get(cloudLogMetadataOmitted).(string))
	var retained map[string]string
	require.NoError(t, json.Unmarshal([]byte(pt.Get("gcp_log_labels").(string)), &retained))
	require.NotEmpty(t, retained)
	assert.Less(t, len(retained), len(labels))
	for key, value := range retained {
		assert.Equal(t, labels[key], value)
	}
	metadata := map[string]any{}
	for _, key := range []string{"gcp_log_labels", "gcp_trace_sampled", cloudLogMetadataOmitted} {
		metadata[key] = pt.Get(key)
	}
	assert.LessOrEqual(t, len(metadataJSON(metadata)), 16384)
	ipt.GCPCloudLoggingMetadataEnabled = false
	baseline := metadataTestPoint(t, ipt, body, nil)
	assert.LessOrEqual(t, pt.PBSize()-baseline.PBSize(), 16384)
	assert.Equal(t, "original body", pt.Get("message"))
}

func TestCloudLogMetadataFieldConflict(t *testing.T) {
	ipt := newInput()
	ipt.GCPCloudLoggingMetadataEnabled = true
	ipt.GCPCloudLoggingLabelKeys = []string{"key"}
	pt := metadataTestPoint(t, ipt, `{"trace":"new","labels":{"key":"new"},"spanId":"kept"}`,
		map[string]string{"gcp_trace": "existing", "gcp_log_labels": "existing labels"})
	assert.Equal(t, "existing", pt.Get("gcp_trace"))
	assert.True(t, pt.KVs().Get("gcp_trace").IsTag)
	assert.Equal(t, "existing labels", pt.Get("gcp_log_labels"))
	assert.Equal(t, "kept", pt.Get("gcp_span_id"))
	assert.JSONEq(t, `{"trace":["field_conflict"],"labels":["field_conflict"]}`, pt.Get(cloudLogMetadataOmitted).(string))
}

func TestCloudLogMetadataItemBoundary(t *testing.T) {
	ipt := newInput()
	ipt.GCPCloudLoggingMetadataEnabled = true
	ipt.GCPCloudLoggingLabelKeys = []string{"key"}
	// Encoded scalar includes "gcp_trace":"", and label includes "key":"".
	for _, extra := range []int{0, 1} {
		trace := strings.Repeat("a", 4096-len(`"gcp_trace":""`)+extra)
		label := strings.Repeat("b", 4096-len(`"key":""`)+extra)
		pt := metadataTestPoint(t, ipt, string(metadataJSON(map[string]any{
			"trace": trace, "labels": map[string]string{"key": label},
		})), nil)
		if extra == 0 {
			assert.Equal(t, trace, pt.Get("gcp_trace"))
			assert.Equal(t, `{"key":"`+label+`"}`, pt.Get("gcp_log_labels"))
			assert.Nil(t, pt.KVs().Get(cloudLogMetadataOmitted))
		} else {
			assert.Nil(t, pt.KVs().Get("gcp_trace"))
			assert.Nil(t, pt.KVs().Get("gcp_log_labels"))
			assert.JSONEq(t, `{"trace":["item_too_large"],"labels":["item_too_large"]}`, pt.Get(cloudLogMetadataOmitted).(string))
		}
	}
}

func TestCloudLogMetadataConfiguration(t *testing.T) {
	ipt := newInput()
	assert.False(t, ipt.GCPCloudLoggingMetadataEnabled)
	assert.Equal(t, 4096, ipt.GCPCloudLoggingMetadataMaxItemBytes)
	assert.Equal(t, 16384, ipt.GCPCloudLoggingMetadataMaxTotalBytes)
	_, err := toml.Decode(`gcp_cloud_logging_metadata_enabled = true
gcp_cloud_logging_label_keys = ["app"]
gcp_cloud_logging_http_fields = ["status"]
gcp_cloud_logging_metadata_max_item_bytes = 512
gcp_cloud_logging_metadata_max_total_bytes = 4096`, ipt)
	require.NoError(t, err)
	assert.True(t, ipt.GCPCloudLoggingMetadataEnabled)
	assert.Equal(t, []string{"app"}, ipt.GCPCloudLoggingLabelKeys)
	assert.Equal(t, []string{"status"}, ipt.GCPCloudLoggingHTTPFields)
	assert.Equal(t, 512, ipt.GCPCloudLoggingMetadataMaxItemBytes)
	assert.Equal(t, 4096, ipt.GCPCloudLoggingMetadataMaxTotalBytes)
	ipt.ReadEnv(map[string]string{
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_METADATA_ENABLED":         "false",
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_LABEL_KEYS":               `["env"]`,
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_HTTP_FIELDS":              `[]`,
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_METADATA_MAX_ITEM_BYTES":  "1024",
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_METADATA_MAX_TOTAL_BYTES": "8192",
	})
	assert.False(t, ipt.GCPCloudLoggingMetadataEnabled)
	assert.Equal(t, []string{"env"}, ipt.GCPCloudLoggingLabelKeys)
	assert.Empty(t, ipt.GCPCloudLoggingHTTPFields)
	assert.Equal(t, 1024, ipt.GCPCloudLoggingMetadataMaxItemBytes)
	assert.Equal(t, 8192, ipt.GCPCloudLoggingMetadataMaxTotalBytes)
	ipt.readCloudLogMetadataEnv(map[string]string{
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_LABEL_KEYS":              `[1]`,
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_METADATA_ENABLED":        "invalid",
		"ENV_INPUT_CONTAINER_GCP_CLOUD_LOGGING_METADATA_MAX_ITEM_BYTES": "invalid",
	})
	assert.Equal(t, []string{"env"}, ipt.GCPCloudLoggingLabelKeys)
	assert.Equal(t, 1024, ipt.GCPCloudLoggingMetadataMaxItemBytes)
	for _, limits := range [][4]int{{0, -1, 4096, 16384}, {999999, 999999, 65536, 262144}, {1, 1, 1, 2048}} {
		ipt.GCPCloudLoggingMetadataMaxItemBytes, ipt.GCPCloudLoggingMetadataMaxTotalBytes = limits[0], limits[1]
		ipt.normalizeCloudLogMetadataLimits()
		assert.Equal(t, limits[2], ipt.GCPCloudLoggingMetadataMaxItemBytes)
		assert.Equal(t, limits[3], ipt.GCPCloudLoggingMetadataMaxTotalBytes)
	}
}

func TestCloudLogMetadataPipeline(t *testing.T) {
	original, _ := plval.GetManager()
	t.Cleanup(func() { plval.SetManager(original) })
	manager := plval.NewScriptManager(nil, nil)
	manager.SetJITCheck(func(string) bool { return false })
	require.NoError(t, manager.LoadScriptWithCatChecked(point.Logging, constants.NSDefault,
		map[string]string{"metadata.p": `add_key(trace_copy, gcp_trace); add_key(sampled_copy, gcp_trace_sampled); json(gcp_http_request, status, http_status); add_key(pipeline_ran, true)`}, nil))
	plval.SetManager(manager)
	ipt := newInput()
	ipt.GCPCloudLoggingMetadataEnabled = true
	ipt.GCPCloudLoggingHTTPFields = []string{"status"}
	pt := metadataTestPoint(t, ipt, `{"trace":"original-trace","traceSampled":false,"httpRequest":{"status":201}}`, nil)
	result, err := pipeline.RunPl(point.Logging, []*point.Point{pt}, &lang.LogOption{ScriptMap: map[string]string{"app": "metadata.p"}})
	require.NoError(t, err)
	require.Len(t, result.Pts(), 1)
	out := result.Pts()[0]
	assert.Equal(t, "original-trace", out.Get("trace_copy"))
	assert.Equal(t, false, out.Get("sampled_copy"))
	assert.Equal(t, float64(201), out.Get("http_status"))
	assert.Equal(t, true, out.Get("pipeline_ran"))
	assert.Equal(t, "original body", out.Get("message"))
	assert.Equal(t, "original-trace", out.Get("gcp_trace"))
}
