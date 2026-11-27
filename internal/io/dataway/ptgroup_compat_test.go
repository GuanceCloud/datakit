// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/endpoint"
)

func TestSinkerHeaderCompatibility(t *testing.T) {
	for _, tc := range []struct{ version, want string }{
		{"v1", "a=,=% 中,a==x,category=custom,empty="},
		{"v2", "a%3D=x,a=%2C%3D%25+%E4%B8%AD,category=custom,empty="},
	} {
		t.Run(tc.version, func(t *testing.T) {
			dw := NewDefaultDataway(WithGlobalTags(map[string]string{"a": "configured"}))
			dw.EnableSinker = true
			dw.eps = []*endpoint.EndPoint{{}}
			dw.SinkerHeaderVersion = tc.version
			dw.GlobalCustomerKeys = []string{"a", "a=", "category", "empty", "value", "measurement", "source", "class"}
			pt := point.NewPoint("sample", point.NewKVs(map[string]any{"value": 1}).
				AddTag("a", ",=% 中").AddTag("a=", "x").AddTag("category", "custom").AddTag("empty", ""))
			for _, cat := range []struct {
				category point.Category
				suffix   string
			}{
				{point.Metric, ",category=metric,measurement=sample"},
				{point.SecurityLogging, ",category=security_logging,source=sample"},
				{point.Logging, ",category=logging,source=sample"},
				{point.Object, ",category=object,class=sample"},
				{point.Tracing, ",category=tracing"},
			} {
				groups := dw.GroupPointsBySinkHeader(cat.category, []*point.Point{pt})
				require.Len(t, groups, 1)
				require.Equal(t, tc.want+cat.suffix, groups[0].HeaderValue)
				require.Equal(t, dw.sinkHeaderKey(), groups[0].HeaderKey)
			}
		})
	}
}
