// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"fmt"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/endpoint"
)

func sinkerLoadGlobals() map[string]string {
	return map[string]string{
		"host": "node-000", "host_ip": "192.0.2.10", "env": "production",
		"region": "region-01", "cloud": "private-cloud", "idc": "datacenter-01",
		"clusterZone": "cluster-zone-01", "cluster_name_k8s": "benchmark-cluster", "mwType": "kubernetes",
	}
}

func sinkerLoadPoints(n, hosts int, reorder bool) []*point.Point {
	pts := make([]*point.Point, n)
	for i := range pts {
		var kvs point.KVs
		// Use a fixed order; optionally permute that order without changing values.
		for _, tag := range [][2]string{
			{"host", fmt.Sprintf("application-%03d.example.test", i%hosts)},
			{"host_ip", "192.0.2.10"},
			{"env", "production"},
			{"region", "region-01"},
			{"cloud", "private-cloud"},
			{"idc", "datacenter-01"},
			{"clusterZone", "cluster-zone-01"},
			{"cluster_name_k8s", "benchmark-cluster"},
			{"mwType", "kubernetes"},
			{"controller_namespace", "ingress-nginx"},
			{"controller_class", "nginx"},
			{"controller_pod", "ingress-nginx-controller-0001"},
			{"namespace", "application"},
			{"ingress", fmt.Sprintf("ingress-%03d", i%31)},
			{"service", fmt.Sprintf("service-%03d", i%23)},
			{"status", "200"},
			{"method", "GET"},
			{"path", fmt.Sprintf("/api/resource/%d", i%17)},
			{"le", fmt.Sprintf("%g", float64(i%15)/10)},
		} {
			kvs = kvs.AddTag(tag[0], tag[1])
		}
		kvs = kvs.Set("nginx_ingress_controller_request_duration_seconds_bucket", float64(1000+i))
		if reorder && i%2 == 0 {
			for a, b := 0, len(kvs)-1; a < b; a, b = a+1, b-1 {
				kvs[a], kvs[b] = kvs[b], kvs[a]
			}
		}
		pts[i] = point.NewPoint("ingress", kvs, append(point.DefaultMetricOptions(), point.WithTimestamp(1794296000000000000))...)
	}
	return pts
}

func sinkerLoadDW(enabled bool) *Dataway {
	dw := NewDefaultDataway()
	dw.EnableSinker = enabled
	dw.GlobalCustomerKeys = []string{"category"}
	WithGlobalTags(sinkerLoadGlobals())(dw)
	dw.contentEncoding = point.Protobuf
	dw.eps = []*endpoint.EndPoint{{}}
	return dw
}

func TestSinkerLoadPacketCounts(t *testing.T) {
	t.Cleanup(metricsReset)
	t.Cleanup(compact.MetricsReset)
	for _, enabled := range []bool{false, true} {
		dw, pts := sinkerLoadDW(enabled), sinkerLoadPoints(1050, 14, true)
		packets, total := 0, 0
		require.NoError(t, dw.Write(compact.WithCategory(point.Metric), compact.WithPoints(pts),
			compact.WithBodyCallback(func(_ *compact.Writer, body *compact.Body) error {
				packets++
				total += int(body.Npts())
				compact.PutBody(body)
				return nil
			})))
		want := 1
		if enabled {
			want = 14
		}
		require.Equal(t, want, packets)
		require.Equal(t, len(pts), total)
	}
}

func BenchmarkSinkerLoad(b *testing.B) {
	b.Cleanup(metricsReset)
	b.Cleanup(compact.MetricsReset)
	if l.Level().String() != "info" {
		b.Skip("set LOGGER_LEVEL=info LOGGER_PATH=/dev/null for performance measurements")
	}

	for _, tc := range []struct {
		name    string
		enabled bool
	}{
		{"off_h14", false}, {"on_h14", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			dw := sinkerLoadDW(tc.enabled)
			pts := sinkerLoadPoints(1050, 14, false)
			var packets, wire, points int64
			callback := compact.WithBodyCallback(func(_ *compact.Writer, body *compact.Body) error {
				defer compact.PutBody(body)
				packets++
				points += int64(body.Npts())
				z := compact.GetZipper()
				buf, err := z.Zip(body.Buf())
				if err != nil {
					compact.PutZipper(z)
					return err
				}
				wire += int64(len(buf))
				compact.PutZipper(z)
				return nil
			})
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := dw.Write(compact.WithCategory(point.Metric), compact.WithPoints(pts), callback); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if points != int64(b.N*len(pts)) {
				b.Fatal("point count mismatch")
			}
			b.ReportMetric(float64(packets)/float64(b.N), "packets/op")
			b.ReportMetric(float64(wire)/float64(b.N), "wire-B/op")
			b.ReportMetric(float64(points)/b.Elapsed().Seconds(), "points/s")
		})
	}
}
