package exporter

import (
	"encoding/json"
	"testing"
)

func TestSummarySeparatesCacheBytesFromEntries(t *testing.T) {
	cur := &summarySnapshot{cacheEntries: map[string]float64{"l7flow/conn_map": 7}, cacheBytes: map[string]float64{"l7flow/decoder_state": 1024}}
	pt := buildSummaryPoint(cur, nil, nil)
	if pt.Get("cache_entries_total") != int64(7) || pt.Get("cache_bytes_total") != int64(1024) {
		t.Fatalf("mixed cache units: %s", pt.LineProto())
	}
}

func TestSummaryRetainsRawCountersWithoutCountingThemAsCacheEntries(t *testing.T) {
	cur := &summarySnapshot{cacheEntries: map[string]float64{
		"netflow/connection_state": 7, "netflow/update_fail_socket_admission": 300000000,
		"conntrack/evidence_update_fail_2_total": 9000000, "l7flow/loss_epoch": 12,
	}}
	pt := buildSummaryPoint(cur, cur, nil)
	if got := pt.Get("cache_entries_total"); got != int64(7) {
		t.Fatalf("cumulative failures counted as live entries: %v", got)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(pt.Get("message").(string)), &doc); err != nil {
		t.Fatal(err)
	}
	entries := doc["cache"].(map[string]any)["entries"].(map[string]any)
	if entries["netflow/update_fail_socket_admission"] != float64(300000000) {
		t.Fatal("legacy raw counter removed")
	}
}
func TestSummaryWarnsOnlyOnNewMapOrOutputFailures(t *testing.T) {
	prev := &summarySnapshot{cacheEntries: map[string]float64{"netflow/update_fail_socket_admission": 100},
		outputDropped: map[string]float64{"netflow/full": 1000}}
	cur := &summarySnapshot{cacheEntries: map[string]float64{"netflow/update_fail_socket_admission": 103},
		outputDropped: map[string]float64{"netflow/full": 1007}}
	pt := buildSummaryPoint(cur, prev, nil)
	if pt.Get("status") != "warn" || pt.Get("map_update_failures_delta") != int64(3) || pt.Get("output_dropped_points_delta") != int64(7) {
		t.Fatalf("new failure hidden: %s", pt.LineProto())
	}
	pt = buildSummaryPoint(cur, cur, nil)
	if pt.Get("status") != "info" || pt.Get("map_update_failures_delta") != int64(0) || pt.Get("output_dropped_points_delta") != int64(0) {
		t.Fatalf("historical failure reported as new: %s", pt.LineProto())
	}
}
func TestSummaryWarnsOnPerfReadErrorWithoutLostSamples(t *testing.T) {
	cur := &summarySnapshot{perfReadErrTotal: map[string]float64{"netflow/tcp_lifecycle": 1}}
	if pt := buildSummaryPoint(cur, nil, nil); pt.Get("status") != "warn" {
		t.Fatalf("reader failure shown as healthy: %s", pt.LineProto())
	}
}
