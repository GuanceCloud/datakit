// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	T "testing"
	"time"

	"github.com/GuanceCloud/cliutils/metrics"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
)

func BenchmarkGroup(b *T.B) {
	r := point.NewRander(point.WithFixedTags(true), point.WithRandText(3))

	pts := r.Rand(1000)

	dw := &Dataway{
		URLs: []string{
			"https://fake-dataway.com?token=tkn_xxxxxxxxxx",
		},
		GlobalCustomerKeys: []string{"source"},
		EnableSinker:       true,
	}

	assert.NoError(b, dw.Init())

	b.Run("one-tpgrouper", func(b *T.B) {
		ptg := getGrouper()
		defer putGrouper(ptg)
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			dw.doGroupPoints(ptg, point.Logging, pts)
		}
	})

	b.Run("multiple-tpgrouper", func(b *T.B) {
		b.ResetTimer()
		ptg := getGrouper()
		for i := 0; i < b.N; i++ {
			ptg.safe = true
			dw.doGroupPoints(ptg, point.Logging, pts)
			ptg.reset()
		}
		putGrouper(ptg)
	})

	b.Run("multiple-tpgrouper-unsafe", func(b *T.B) {
		b.ResetTimer()
		ptg := getGrouper()
		for i := 0; i < b.N; i++ {
			ptg.safe = false
			dw.doGroupPoints(ptg, point.Logging, pts)
			ptg.reset()
		}
		putGrouper(ptg)
	})
}

func TestSinkHeader(t *T.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK) // mocked dataway fail
	}))

	defer ts.Close()
	time.Sleep(time.Second)

	t.Run("new-line", func(t *T.T) {
		cli := http.Client{}
		req, err := http.NewRequest(http.MethodPost, ts.URL, nil)
		assert.NoError(t, err)
		req.Header.Set(HeaderXGlobalTags, "tag1=123,tag2=12\n3")

		_, err = cli.Do(req)
		assert.Error(t, err)
		t.Logf("got error: %s", err)
	})

	t.Run("encoded-new-line", func(t *T.T) {
		cli := http.Client{}
		req, err := http.NewRequest(http.MethodPost, ts.URL, nil)
		assert.NoError(t, err)
		req.Header.Set(HeaderXGlobalTags, "tag1=123,tag2="+url.QueryEscape("12\n3"))

		_, err = cli.Do(req)
		assert.NoError(t, err)
	})

	t.Run("cjk", func(t *T.T) {
		cli := http.Client{}
		req, err := http.NewRequest(http.MethodPost, ts.URL, nil)
		assert.NoError(t, err)
		req.Header.Set(HeaderXGlobalTags, "tag1=123,tag2=中")

		_, err = cli.Do(req)
		assert.NoError(t, err)
	})

	t.Run("space", func(t *T.T) {
		cli := http.Client{}
		req, err := http.NewRequest(http.MethodPost, ts.URL, nil)
		assert.NoError(t, err)
		req.Header.Set(HeaderXGlobalTags, "tag1=123,tag2=中 二")

		_, err = cli.Do(req)
		assert.NoError(t, err)
	})

	t.Run("emoji", func(t *T.T) {
		cli := http.Client{}
		req, err := http.NewRequest(http.MethodPost, ts.URL, nil)
		assert.NoError(t, err)
		req.Header.Set(HeaderXGlobalTags, "tag1=123,tag2=🙂")

		_, err = cli.Do(req)
		assert.NoError(t, err)
	})
}

func TestGroupPoint(t *T.T) {
	t.Run("mal-formmed-key-value", func(t *T.T) {
		metricsReset()
		dw := NewDefaultDataway()
		dw.GlobalCustomerKeys = []string{"nr", "cjk"}
		dw.EnableSinker = true
		dw.GZip = true
		dw.SinkerHeaderVersion = "v2"

		assert.NoError(t, dw.Init(WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx")))

		ptr := point.NewRander()
		pts := ptr.Rand(100)
		for i := 0; i < 100; i++ {
			pts[i].SetTag("nr", strings.Join([]string{"a", "b", "c"}, "\n"))
			pts[i].SetTag("cjk", "中")
		}

		ptg := getGrouper()
		defer putGrouper(ptg)
		dw.groupPoints(ptg, point.Logging, pts)
		res := groupedPointSlices(ptg)

		for k := range res {
			t.Logf("key: %s, pts: %d", k, len(res[k]))
		}

		assert.Len(t, res["cjk=中,nr=a\nb\nc"], 100)
	})

	t.Run("duplicate-keys", func(t *T.T) {
		metricsReset()

		dw := NewDefaultDataway()
		dw.GlobalCustomerKeys = []string{"category"}
		dw.EnableSinker = true
		dw.GZip = true

		assert.NoError(t, dw.Init(WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx")))

		pts := []*point.Point{
			point.NewPoint("some",
				append(point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("category", "system", point.WithKVTagSet(true)))),
		}

		ptg := getGrouper()
		defer putGrouper(ptg)
		dw.groupPoints(ptg, point.Security, pts)
		res := groupedPointSlices(ptg)

		for k := range res {
			t.Logf("key: %s, pts: %d", k, len(res[k]))
		}

		assert.Len(t, res["category=system,category=security"], 1)
	})

	t.Run("customer-keys", func(t *T.T) {
		metricsReset()

		dw := NewDefaultDataway()
		dw.GlobalCustomerKeys = []string{
			"class",
			"tag2",
			"t1", "t2", "t3", "t4",
			"t5", "t6", "t7", "t8",
		}
		dw.EnableSinker = true
		dw.GZip = true

		assert.NoError(t, dw.Init(WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx")))

		pts := []*point.Point{
			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("t2", "v1", point.WithKVTagSet(true)),
					point.NewKV("t3", "v1", point.WithKVTagSet(true)),
					point.NewKV("t4", "v1", point.WithKVTagSet(true)),
					point.NewKV("t5", "v1", point.WithKVTagSet(true)),
					point.NewKV("t6", "v1", point.WithKVTagSet(true)),
					point.NewKV("t7", "v1", point.WithKVTagSet(true)),
					point.NewKV("t8", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag1", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("message", "ns1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some", point.NewKVs(map[string]any{"f1": false})), // no tags
		}

		ptg := getGrouper()
		defer putGrouper(ptg)
		dw.groupPoints(ptg, point.Object, pts)
		res := groupedPointSlices(ptg)

		for k := range res {
			t.Logf("key: %s, pts: %d", k, len(res[k]))
		}

		assert.Len(t, res["t1=v1,t2=v1,t3=v1,t4=v1,t5=v1,t6=v1,t7=v1,t8=v1,class=some"], 1)
		assert.Len(t, res["t1=v1,class=some"], 1)
		assert.Len(t, res["t1=v1,tag2=new-value,class=some"], 1)
		assert.Len(t, res["tag2=new-value,class=some"], 1)
		assert.Len(t, res["class=some"], 1)

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)
		mfs, err := reg.Gather()
		assert.NoError(t, err)
		t.Logf("metrics:\n%s", metrics.MetricFamily2Text(mfs))
	})

	t.Run("random-pts-on-logging", func(t *T.T) {
		metricsReset()

		dw := NewDefaultDataway()

		dw.GlobalCustomerKeys = []string{"source"}
		dw.EnableSinker = true
		dw.GZip = true

		assert.NoError(t, dw.Init(
			WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx"),
			WithGlobalTags(map[string]string{
				"tag1": "value1",
				"tag2": "value2",
			})))

		r := point.NewRander(point.WithFixedTags(true), point.WithRandText(3))

		pts := r.Rand(10)

		ptg := getGrouper()
		defer putGrouper(ptg)
		dw.groupPoints(ptg, point.Logging, pts)
		res := groupedPointSlices(ptg)

		for k, arr := range res {
			assert.Len(t, arr, 1)
			t.Logf("header value: %q", k)
		}

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)
		mfs, err := reg.Gather()
		assert.NoError(t, err)
		t.Logf("metrics:\n%s", metrics.MetricFamily2Text(mfs))
	})

	t.Run("basic", func(t *T.T) {
		metricsReset()
		dw := NewDefaultDataway()

		dw.GlobalCustomerKeys = []string{"namespace", "app"}
		dw.EnableSinker = true
		dw.GZip = true

		assert.NoError(t, dw.Init(
			WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx"),
			WithGlobalTags(map[string]string{
				"tag1": "value1",
				"tag2": "value2",
			})))

		pts := []*point.Point{
			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),

					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag1", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),

					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some", point.NewKVs(map[string]any{"f1": false})), /* no tags */
		}

		ptg := getGrouper()
		defer putGrouper(ptg)
		dw.groupPoints(ptg, point.Metric, pts)
		res := groupedPointSlices(ptg)

		for k, arr := range res {
			t.Logf("header value: %q, pts: %d", k, len(arr))
		}

		assert.Len(t, res["tag1=new-value"], 1)
		assert.Len(t, res["tag2=new-value"], 1)
		assert.Len(t, res[""], 2)

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)
		mfs, err := reg.Gather()
		assert.NoError(t, err)
		t.Logf("metrics:\n%s", metrics.MetricFamily2Text(mfs))
	})

	t.Run("no-global-tags", func(t *T.T) {
		metricsReset()

		dw := NewDefaultDataway()
		dw.EnableSinker = true
		dw.GlobalCustomerKeys = []string{"namespace", "app"}
		dw.GZip = true

		assert.NoError(t, dw.Init(WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx")))

		pts := []*point.Point{
			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag1", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f3": false}),
					point.NewKV("t2", "v4", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("namespace", "ns1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some" /* no tags */, point.NewKVs(map[string]any{"f1": false})),
		}

		ptg := getGrouper()
		defer putGrouper(ptg)

		dw.groupPoints(ptg, point.Logging, pts)
		res := groupedPointSlices(ptg)
		assert.Len(t, res["namespace=ns1"], 1)
		assert.Len(t, res[""], 4)

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)
		mfs, err := reg.Gather()
		assert.NoError(t, err)
		t.Logf("metrics:\n%s", metrics.MetricFamily2Text(mfs))
	})

	t.Run("no-global-tags-on-object", func(t *T.T) {
		metricsReset()
		dw := NewDefaultDataway()
		dw.GlobalCustomerKeys = []string{"class"}
		dw.EnableSinker = true
		dw.GZip = true

		assert.NoError(t, dw.Init(WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx")))

		pts := []*point.Point{
			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag1", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("namespace", "ns1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some", point.NewKVs(map[string]any{"f1": false})), /* no tags */
		}

		ptg := getGrouper()
		defer putGrouper(ptg)
		dw.groupPoints(ptg, point.Object, pts)
		res := groupedPointSlices(ptg)

		for k := range res {
			t.Logf("key: %s", k)
		}

		assert.Len(t, res["class=some"], 5)

		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)
		mfs, err := reg.Gather()
		assert.NoError(t, err)
		t.Logf("metrics:\n%s", metrics.MetricFamily2Text(mfs))
	})

	t.Run("no-global-tags-no-customer-tag-keys", func(t *T.T) {
		metricsReset()
		dw := NewDefaultDataway()

		dw.EnableSinker = true
		dw.GZip = true

		assert.NoError(t, dw.Init(WithURLs("https://fake-dataway.com?token=tkn_xxxxxxxxxx")))

		pts := []*point.Point{
			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag1", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("t1", "v1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some",
				append(
					point.NewKVs(map[string]any{"f1": false}),
					point.NewKV("namespace", "ns1", point.WithKVTagSet(true)),
					point.NewKV("tag2", "new-value", point.WithKVTagSet(true)),
				)),

			point.NewPoint("some", point.NewKVs(map[string]any{"f1": false})), /* no tags */
		}

		ptg := getGrouper()
		defer putGrouper(ptg)

		dw.groupPoints(ptg, point.Object, pts)
		res := groupedPointSlices(ptg)
		assert.Len(t, res[""], 5)

		metricsReset()
		reg := prometheus.NewRegistry()
		reg.MustRegister(Metrics()...)
		mfs, err := reg.Gather()
		assert.NoError(t, err)
		t.Logf("metrics:\n%s", metrics.MetricFamily2Text(mfs))
	})
}

// Keep compatibility assertions independent of the mutable group representation.
func groupedPointSlices(g *ptGrouper) map[string][]*point.Point {
	result := make(map[string][]*point.Point, len(g.groupedPts))
	for key, group := range g.groupedPts {
		result[key] = group.points
	}
	return result
}
