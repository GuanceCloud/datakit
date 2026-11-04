// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
)

type cloudBenchmarkFeeder struct {
	total, duplicates, feeds int
	ids                      []bool
	peak                     uint64
}

func (f *cloudBenchmarkFeeder) Feed(_ point.Category, pts []*point.Point, _ ...dkio.FeedOption) error {
	defer datakit.PutbackPoints(pts...)
	f.feeds++
	if f.feeds == 1 || f.feeds%20 == 0 {
		var mem runtime.MemStats
		runtime.ReadMemStats(&mem)
		f.peak = max(f.peak, mem.HeapAlloc)
	}
	for _, pt := range pts {
		i, err := strconv.Atoi(pt.Get("gcp_insert_id").(string))
		if err != nil || i < 0 || i >= len(f.ids) {
			return fmt.Errorf("unexpected benchmark ID")
		}
		if f.ids[i] {
			f.duplicates++
		}
		f.ids[i] = true
		f.total++
	}
	return nil
}
func (*cloudBenchmarkFeeder) FeedLastError(string, ...metrics.LastErrorOption) {}

func BenchmarkCloudLoggingWindow(b *testing.B) {
	for _, tc := range []struct{ n, payload, sources int }{{50000, 1024, 1}, {500000, 1024, 1}, {50000, 16384, 1}, {50000, 1024, 1000}} {
		b.Run(fmt.Sprintf("%d-%dB-%dsources", tc.n, tc.payload, tc.sources), func(b *testing.B) {
			body := strings.Repeat("x", tc.payload)
			var requests atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				var req cloudLoggingListRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					w.WriteHeader(400)
					return
				}
				first, _ := strconv.Atoi(req.PageToken)
				end := min(first+1000, tc.n)
				_, _ = io.WriteString(w, `{"entries":[`)
				for i := first; i < end; i++ {
					if i > first {
						_, _ = io.WriteString(w, ",")
					}
					_, _ = fmt.Fprintf(w, `{"timestamp":"2026-11-03T00:00:00Z","insertId":"%d","textPayload":%q,"resource":{"labels":{"container_name":"source-%d"}}}`, i, body, i%tc.sources)
				}
				_, _ = io.WriteString(w, `]`)
				if end < tc.n {
					_, _ = fmt.Fprintf(w, `,"nextPageToken":"%d"`, end)
				}
				_, _ = io.WriteString(w, `}`)
			}))
			defer srv.Close()
			dir := b.TempDir()
			b.ReportAllocs()
			b.SetBytes(int64(tc.n * tc.payload))
			b.ResetTimer()
			var peak uint64
			for i := 0; i < b.N; i++ {
				feeder := &cloudBenchmarkFeeder{ids: make([]bool, tc.n)}
				ipt := newInput()
				ipt.GCPProjectID = "p"
				ipt.GCPClusterName = "c"
				ipt.GCPClusterLocation = "r"
				ipt.GCPCloudLoggingStateFile = filepath.Join(dir, fmt.Sprint(i))
				ipt.Feeder = feeder
				collector, err := newGCPCloudLoggingCollector(ipt, srv.Client(), nil)
				if err != nil {
					b.Fatal(err)
				}
				c := collector.(*gcpCloudLoggingCollector)
				c.endpoint = srv.URL
				c.collect()
				if feeder.total != tc.n || feeder.duplicates != 0 {
					b.Fatalf("got %d logs, %d duplicates", feeder.total, feeder.duplicates)
				}
				var mem runtime.MemStats
				runtime.ReadMemStats(&mem)
				peak = max(peak, feeder.peak, mem.HeapAlloc)
			}
			b.StopTimer()
			b.ReportMetric(float64(peak)/(1<<20), "peak-heap-MiB")
			b.ReportMetric(float64(requests.Load())/float64(b.N), "requests/op")
		})
	}
}
