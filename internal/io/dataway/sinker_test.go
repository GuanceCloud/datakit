// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"strings"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/compact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/endpoint"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/promscrape"
)

func TestWriteSinkerTagOrder(t *testing.T) {
	t.Cleanup(metricsReset)
	t.Cleanup(compact.MetricsReset)
	var pts []*point.Point
	scraper, err := promscrape.NewPromScraper(
		promscrape.WithExtraTags(map[string]string{"region": "west"}),
		promscrape.WithCallback(func(batch []*point.Point) error {
			pts = append(pts, batch...)
			return nil
		}))
	require.NoError(t, err)
	// Reverse labels explicitly so reproduction does not depend on map iteration.
	require.NoError(t, scraper.ParserStream(strings.NewReader(`
sample_value{host="node-a",env="prod blue",category="z-custom"} 1
sample_value{category="z-custom",env="prod blue",host="node-a"} 2
sample_value{host="node-b",env="prod blue",category="z-custom"} 3
`)))
	require.Len(t, pts, 3)
	var originalKVs []point.KVs
	for _, pt := range pts {
		originalKVs = append(originalKVs, append(point.KVs(nil), pt.KVs()...))
	}

	for _, tc := range []struct{ version, env string }{{"v1", "prod blue"}, {"v2", "prod+blue"}} {
		t.Run(tc.version, func(t *testing.T) {
			dw := NewDefaultDataway(WithGlobalTags(map[string]string{"host": "global-host", "region": "west"}))
			dw.EnableSinker = true
			dw.SinkerHeaderVersion = tc.version
			dw.GlobalCustomerKeys = []string{"env", "category"}
			// The callback consumes real bodies without HTTP or DNS watcher registration.
			dw.eps = []*endpoint.EndPoint{{}}
			dec := point.GetDecoder(point.WithDecEncoding(point.Protobuf))
			defer point.PutDecoder(dec)
			batches := 0
			got := map[string][]any{}
			require.NoError(t, dw.Write(
				compact.WithCategory(point.Metric), compact.WithPoints(pts),
				compact.WithHTTPEncoding(point.Protobuf), compact.WithCompression(compact.CompressionIdentity),
				compact.WithBodyCallback(func(w *compact.Writer, b *compact.Body) error {
					defer compact.PutBody(b)
					batches++
					decoded, err := dec.Decode(b.Buf())
					require.NoError(t, err)
					header := w.HTTPHeaders[dw.sinkHeaderKey()]
					for _, pt := range decoded {
						got[header] = append(got[header], pt.Get("value"))
					}
					return nil
				})))
			assert.Equal(t, 2, batches)
			// The built-in category must remain after the conflicting point tag.
			prefix := "category=z-custom,env=" + tc.env
			assert.Equal(t, map[string][]any{
				prefix + ",host=node-a,region=west,category=metric": {1.0, 2.0},
				prefix + ",host=node-b,region=west,category=metric": {3.0},
			}, got)
			for i, pt := range pts {
				assert.Equal(t, originalKVs[i], pt.KVs(), "grouping must not reorder the original point")
			}
		})
	}
}
