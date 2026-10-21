// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package ddtrace ddtrace apm telemetry
package ddtrace

import (
	"encoding/json"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_getConfigTags(t *testing.T) {
	tests := []struct {
		name     string
		configs  []Configuration
		expected map[string]string
	}{
		{
			name:     "empty-configs",
			configs:  nil,
			expected: map[string]string{},
		},
		{
			name:     "empty-slice",
			configs:  []Configuration{},
			expected: map[string]string{},
		},
		{
			name: "old-name-trace_tags",
			configs: []Configuration{
				{Name: "trace_tags", Value: "env:prod,team:backend"},
			},
			expected: map[string]string{"env": "prod", "team": "backend"},
		},
		{
			name: "new-name-DD_TRACE_TAGS",
			configs: []Configuration{
				{Name: "DD_TRACE_TAGS", Value: "env:prod,team:backend"},
			},
			expected: map[string]string{"env": "prod", "team": "backend"},
		},
		{
			name: "both-old-and-new-names",
			configs: []Configuration{
				{Name: "trace_tags", Value: "env:staging"},
				{Name: "DD_TRACE_TAGS", Value: "team:backend"},
			},
			expected: map[string]string{"env": "staging", "team": "backend"},
		},
		{
			name: "empty-value",
			configs: []Configuration{
				{Name: "DD_TRACE_TAGS", Value: ""},
			},
			expected: map[string]string{},
		},
		{
			name: "dash-value",
			configs: []Configuration{
				{Name: "DD_TRACE_TAGS", Value: "-"},
			},
			expected: map[string]string{},
		},
		{
			name: "non-string-value",
			configs: []Configuration{
				{Name: "DD_TRACE_TAGS", Value: 12345},
			},
			expected: map[string]string{},
		},
		{
			name: "value-with-colon",
			configs: []Configuration{
				{Name: "DD_TRACE_TAGS", Value: "url:http://example.com:8080"},
			},
			expected: map[string]string{"url": "http://example.com:8080"},
		},
		{
			name: "other-config-names-ignored",
			configs: []Configuration{
				{Name: "dd.trace.enable", Value: "true"},
				{Name: "DD_SERVICE", Value: "myapp"},
			},
			expected: map[string]string{},
		},
		{
			name: "malformed-pair-no-colon",
			configs: []Configuration{
				{Name: "DD_TRACE_TAGS", Value: "env:prod,nocolon,team:backend"},
			},
			expected: map[string]string{"env": "prod", "team": "backend"},
		},
		{
			name: "single-tag",
			configs: []Configuration{
				{Name: "trace_tags", Value: "env:production"},
			},
			expected: map[string]string{"env": "production"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := getConfigTags(tt.configs)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func Test_parseTelemetryRequest(t *testing.T) {
	om := Manager{
		OBS:    map[string]*jvmTelemetry{},
		OBChan: make(chan *jvmTelemetry, 10),
	}
	header := http.Header{
		"Dd-Telemetry-Request-Type": []string{"no_use"},
		"Dd-Telemetry-Api-Version":  []string{"v2"},
	}
	tests := []struct {
		name               string
		requestType        RequestType
		requestTypePayload []byte
		object             interface{}
	}{
		{
			name:        "app-started",
			requestType: RequestTypeAppStarted,
			object: AppStarted{
				Configuration: []Configuration{
					{Name: "dd.trace.enable", Value: true, Origin: "default"},
				},
				Products: Products{
					AppSec: ProductDetails{Enabled: true},
				},
			},
		},
		{
			name:        "generate-metrics",
			requestType: RequestTypeGenerateMetrics,
			object: Metrics{
				Namespace: "none",
				Series: []Series{
					{
						Metric: "spans_created",
						Points: [][2]float64{
							{11, 1}, {12, 3},
						},
						Tags:      []string{"type:datadog"},
						Common:    false,
						Namespace: "",
					},
					{
						Metric: "spans_finished",
						Points: [][2]float64{
							{11, 1}, {12, 3},
						},
						Tags:      []string{"type:http"},
						Common:    false,
						Namespace: "",
					},
				},
			},
		},
		{
			name:        "app-integrations-change",
			requestType: RequestTypeAppIntegrationsChange,
			object: &IntegrationsChange{
				Integrations: []Integration{
					{Name: "mysql", Enabled: true},
				},
			},
		},
	}
	commonBody := &Body{
		APIVersion: "v2",
		TracerTime: 0,
		RuntimeID:  "a-b-c-d",
		SeqID:      0,
		Debug:      false,
		Payload:    nil,
		Application: Application{
			ServiceName:     "tmall",
			Env:             "-",
			ServiceVersion:  "v1.0.1",
			TracerVersion:   "1.30.1-guance",
			LanguageName:    "jvm",
			LanguageVersion: "jdk-1.8",
			RuntimeName:     "",
			RuntimeVersion:  "",
			RuntimePatches:  "",
		},
		Host: Host{
			Hostname:   "test_hostname",
			OS:         "linux",
			KernelName: "linux",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			commonBody.RequestType = tt.requestType
			commonBody.Payload = tt.object
			bts, _ := json.Marshal(commonBody)
			om.parseTelemetryRequest(header, bts)
		})
	}

	// check object.
	isbreak, mastBreak := 0, 0
	for {
		select {
		case ob := <-om.OBChan:
			t.Logf("get ob fields len=%d", len(ob.fields))
			isbreak++
		default:
			t.Logf("none")
			mastBreak++
		}
		if isbreak >= len(tests) || mastBreak > 3 {
			break
		}
	}

	if ob, ok := om.OBS[commonBody.Application.ServiceName+commonBody.RuntimeID]; ok && ob != nil {
		assert.Equal(t, ob.tags["hostname"], commonBody.Host.Hostname)
		assert.Equal(t, ob.tags["os"], commonBody.Host.OS)
		assert.Equal(t, ob.tags["kernel_name"], commonBody.Host.KernelName)
		assert.Equal(t, ob.tags["service"], commonBody.Application.ServiceName)
		assert.Equal(t, ob.tags["service_version"], commonBody.Application.ServiceVersion)

		assert.NotEmpty(t, ob.fields["app_started"])
		assert.NotEmpty(t, ob.fields["app_integrations_change"])

		assert.Equal(t, ob.fields["spans_created_type_datadog"], float64(4))
		assert.Equal(t, ob.fields["spans_finished_type_http"], float64(4))
	} else {
		t.Errorf("can find telemetry")
	}
}

func TestTelemetryConcurrentPointAndUpdates(t *testing.T) {
	om := Manager{
		OBS:    map[string]*jvmTelemetry{},
		OBChan: make(chan *jvmTelemetry, 1),
	}
	header := http.Header{
		"Dd-Telemetry-Request-Type": []string{"app-started"},
		"Dd-Telemetry-Api-Version":  []string{"v2"},
	}
	body := Body{
		APIVersion:  "v2",
		RuntimeID:   "runtime-1",
		RequestType: RequestTypeAppStarted,
		Application: Application{
			ServiceName:  "service",
			LanguageName: "jvm",
		},
		Payload: AppStarted{
			Configuration: []Configuration{{Name: "trace_tags", Value: "team:backend"}},
		},
	}
	data, err := json.Marshal(body)
	require.NoError(t, err)
	om.parseTelemetryRequest(header, data)
	ob := om.OBS["serviceruntime-1"]
	require.NotNil(t, ob)

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 200; i++ {
			om.parseTelemetryRequest(header, data)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 200; i++ {
			ob.toPoint()
		}
	}()
	close(start)
	wg.Wait()
	assert.NotNil(t, ob.toPoint())
}
