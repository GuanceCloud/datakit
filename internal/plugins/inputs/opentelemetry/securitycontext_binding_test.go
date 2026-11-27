// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package opentelemetry

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	collectorlogs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/collector/logs/v1"
	logs "github.com/GuanceCloud/tracing-protos/opentelemetry-gen-go/logs/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// Unmodified examples/log-records from beacon-security-spec PR #8 (d9d76e5a41d9).
type beaconLogExample struct {
	TimeUnixNano uint64            `json:"time_unix_nano,string"`
	Body         string            `json:"body"`
	Attributes   map[string]string `json:"attributes"`
}

func newBeaconTestReceiver(t *testing.T) (*httptest.Server, *categoryCaptureFeeder) {
	t.Helper()
	ipt := defaultInput()
	capture := &categoryCaptureFeeder{points: make(map[point.Category][]*point.Point)}
	ipt.feeder = capture
	cfg := &httpConfig{input: ipt, StatusCodeOK: http.StatusOK}
	mux := http.NewServeMux()
	mux.HandleFunc("/otel/v1/logs", cfg.handleOTELLogging)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, capture
}

func postBeaconExample(t *testing.T, server *httptest.Server, file string) beaconLogExample {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "log-records", file+".json"))
	require.NoError(t, err)
	var example beaconLogExample
	require.NoError(t, json.Unmarshal(data, &example))
	rec := &logs.LogRecord{
		TimeUnixNano: example.TimeUnixNano, EventName: example.Attributes["event.name"],
		Body: stringValue(example.Body), SeverityText: "INFO", SeverityNumber: logs.SeverityNumber_SEVERITY_NUMBER_INFO,
	}
	for k, v := range example.Attributes {
		rec.Attributes = append(rec.Attributes, stringKeyValue(k, v))
	}
	wire, err := proto.Marshal(&collectorlogs.ExportLogsServiceRequest{
		ResourceLogs: []*logs.ResourceLogs{securityContextResourceLogs(rec)},
	})
	require.NoError(t, err)
	resp, err := server.Client().Post(server.URL+"/otel/v1/logs", "application/x-protobuf", bytes.NewReader(wire))
	require.NoError(t, err)
	buf, err := io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var result collectorlogs.ExportLogsServiceResponse
	require.NoError(t, proto.Unmarshal(buf, &result))
	require.Zero(t, result.GetPartialSuccess().GetRejectedLogRecords(), file)

	return example
}

func TestBeaconLogBindingHTTP(t *testing.T) {
	t.Run("findings", func(t *testing.T) {
		server, capture := newBeaconTestReceiver(t)
		for i, file := range []string{"finding", "finding-occurrence"} {
			example := postBeaconExample(t, server, file)
			points := capture.points[point.SecurityLogging]
			require.Len(t, points, i+1)
			pt := points[i]
			require.Equal(t, "beacon_security", pt.Name())
			require.Equal(t, int64(example.TimeUnixNano), pt.Time().UnixNano())
			require.Equal(t, example.Attributes["event_id"], pt.Get("event_id"))
			require.Equal(t, example.Attributes["event_id"], pt.Get("occurrence_id"))
			require.Equal(t, example.Body, pt.Get("message"))
		}
	})
	for _, file := range []string{"sbom-inventory", "sbom-empty"} {
		t.Run(file, func(t *testing.T) {
			server, capture := newBeaconTestReceiver(t)
			example := postBeaconExample(t, server, file)
			points := capture.points[point.CustomObject]
			require.Len(t, points, 1)
			pt := points[0]
			require.Equal(t, "tracing_service", pt.Name())
			require.Equal(t, int64(example.TimeUnixNano), pt.Time().UnixNano())
			require.JSONEq(t, example.Body, pt.Get(securityContextObjectFieldDependencies).(string))
			var ids []string
			require.NoError(t, json.Unmarshal([]byte(pt.Get(securityContextObjectFieldEventIDs).(string)), &ids))
			require.Equal(t, []string{example.Attributes["event_id"]}, ids)
		})
	}
	t.Run("out-of-order and retried parts", func(t *testing.T) {
		server, capture := newBeaconTestReceiver(t)
		second := postBeaconExample(t, server, "sbom-part-1")
		postBeaconExample(t, server, "sbom-part-1")
		require.Empty(t, capture.points[point.CustomObject])
		first := postBeaconExample(t, server, "sbom-part-0")
		// Retry an acknowledged round: both parts retain their original timestamp and ID.
		postBeaconExample(t, server, "sbom-part-0")
		postBeaconExample(t, server, "sbom-part-1")
		pts := capture.points[point.CustomObject]
		require.Len(t, pts, 1)
		require.Equal(t, int64(first.TimeUnixNano), pts[0].Time().UnixNano())
		var ids []string
		require.NoError(t, json.Unmarshal([]byte(pts[0].Get(securityContextObjectFieldEventIDs).(string)), &ids))
		require.Equal(t, []string{first.Attributes["event_id"], second.Attributes["event_id"]}, ids)
		var inventory struct{ Dependencies []struct{ Name string } }
		require.NoError(t, json.Unmarshal([]byte(pts[0].Get(securityContextObjectFieldDependencies).(string)), &inventory))
		require.Len(t, inventory.Dependencies, 2)
		require.Equal(t, "org.example:part-0", inventory.Dependencies[0].Name)
		require.Equal(t, "org.example:part-1", inventory.Dependencies[1].Name)
	})
}
