package exporter

import "testing"

func TestSummarySeparatesCacheBytesFromEntries(t *testing.T) {
	cur := &summarySnapshot{cacheEntries: map[string]float64{"l7flow/conn_map": 7}, cacheBytes: map[string]float64{"l7flow/decoder_state": 1024}}
	pt := buildSummaryPoint(cur, nil, nil)
	if pt.Get("cache_entries_total") != int64(7) || pt.Get("cache_bytes_total") != int64(1024) {
		t.Fatalf("mixed cache units: %s", pt.LineProto())
	}
}
