// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package exporter

import (
	"strings"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
)

func BenchmarkEncodedBatchBudget(b *testing.B) {
	for _, width := range []int{64, 30 << 10} {
		name := "ordinary"
		if width > 100 {
			name = "large_fields"
		}
		b.Run(name, func(b *testing.B) {
			pts := make([]*point.Point, 64)
			for i := range pts {
				pts[i] = point.NewPoint("benchmark", point.NewKVs(map[string]any{"id": i, "message": strings.Repeat("x", width)}))
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := EncodePoints(pts); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
