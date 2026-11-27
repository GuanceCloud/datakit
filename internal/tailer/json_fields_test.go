// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package tailer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/metrics"
)

type capturedJSONFeed struct {
	category     point.Category
	points       []*point.Point
	storageIndex string
	feedSource   string
}

type jsonCaptureFeeder struct {
	feeds []capturedJSONFeed
}

func newJSONTestFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.log")
	file, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	return path
}

func (f *jsonCaptureFeeder) Feed(cat point.Category, points []*point.Point, opts ...dkio.FeedOption) error {
	feedData := dkio.GetFeedData()
	for _, opt := range opts {
		if opt != nil {
			opt(feedData)
		}
	}

	f.feeds = append(f.feeds, capturedJSONFeed{
		category:     cat,
		points:       points,
		storageIndex: feedData.GetStorageIndex(),
		feedSource:   feedData.GetFeedSource(),
	})
	return nil
}

func (*jsonCaptureFeeder) FeedLastError(string, ...metrics.LastErrorOption) {}

func TestSingleJSONAsFields(t *testing.T) {
	feeder := &jsonCaptureFeeder{}
	single, err := NewTailerSingle(newJSONTestFile(t),
		WithSource("testing"),
		WithStorageIndex("configured"),
		WithExtraTags(map[string]string{"host": "collector-host"}),
		WithJSONAsFields(true),
		WithFeeder(feeder),
	)
	require.NoError(t, err)

	single.feedToIO([][]byte{
		[]byte(`{"host":"json-host","status":1,"value":1,"http.status":200,"time":123,"storage_index":"a"}`),
		[]byte(`{"value":2,"storage_index":"b"}`),
		[]byte(`{"value":3,"storage_index":"a"}`),
		[]byte(`not-json`),
		[]byte(`{}`),
	})

	require.Len(t, feeder.feeds, 1)
	assert.Equal(t, "configured", feeder.feeds[0].storageIndex)
	assert.Equal(t, "logging.testing.configured", feeder.feeds[0].feedSource)

	require.Len(t, feeder.feeds[0].points, 5)
	first := feeder.feeds[0].points[0]
	assert.Empty(t, first.GetTag("host"))
	assert.Equal(t, "json-host", first.Get("host"))
	assert.Empty(t, first.GetTag("status"))
	assert.Equal(t, int64(1), first.Get("status"))
	assert.Equal(t, int64(1), first.Get("value"))
	assert.Equal(t, int64(200), first.Get("http_status"))
	assert.Nil(t, first.Get("http.status"))
	assert.Equal(t, int64(123), first.Get("json_time"))
	assert.Equal(t, "a", first.Get("json_storage_index"))
	assert.Nil(t, first.Get("storage_index"))
	assert.Nil(t, first.Get("message"))

	assert.Equal(t, "b", feeder.feeds[0].points[1].Get("json_storage_index"))
	assert.Equal(t, "not-json", feeder.feeds[0].points[3].Get("message"))
	assert.Equal(t, "{}", feeder.feeds[0].points[4].Get("message"))
}

func TestSingleJSONFieldsBypassFieldWhitelist(t *testing.T) {
	feeder := &jsonCaptureFeeder{}
	single, err := NewTailerSingle(newJSONTestFile(t),
		WithSource("testing"),
		WithFieldWhitelist([]string{"no_collector_field_matches"}),
		WithJSONAsFields(true),
		WithFeeder(feeder),
	)
	require.NoError(t, err)

	single.feedToIO([][]byte{
		[]byte(`{"value":1}`),
		[]byte(`plain text`),
	})

	require.Len(t, feeder.feeds, 1)
	require.Len(t, feeder.feeds[0].points, 1)
	assert.Equal(t, int64(1), feeder.feeds[0].points[0].Get("value"))
}

func TestSocketJSONAsFields(t *testing.T) {
	feeder := &jsonCaptureFeeder{}
	socket, err := NewSocketLogging(
		WithSource("testing"),
		WithStorageIndex("configured"),
		WithJSONAsFields(true),
		WithFeeder(feeder),
	)
	require.NoError(t, err)

	socket.feedMessages([]socketMessage{
		{content: []byte(`{"collector_source_ip":"json-ip","value":1,"storage_index":"a"}`), sourceIP: "collector-ip"},
		{content: []byte(`plain text`)},
	})

	require.Len(t, feeder.feeds, 1)
	assert.Equal(t, "configured", feeder.feeds[0].storageIndex)
	require.Len(t, feeder.feeds[0].points, 2)
	first := feeder.feeds[0].points[0]
	assert.Empty(t, first.GetTag(collectorSourceIPTag))
	assert.Equal(t, "json-ip", first.Get(collectorSourceIPTag))
	assert.Equal(t, int64(1), first.Get("value"))
	assert.Equal(t, "a", first.Get("json_storage_index"))
	assert.Nil(t, first.Get("storage_index"))
	assert.Nil(t, first.Get("message"))
	assert.Equal(t, "plain text", feeder.feeds[0].points[1].Get("message"))
}

func TestLogOutputCategories(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outputs logtail.Outputs
		cats    []point.Category
	}{
		{"default", logtail.LoggingOnly, []point.Category{point.Logging}},
		{"security", logtail.SecurityOnly, []point.Category{point.SecurityLogging}},
		{"both", logtail.Both, []point.Category{point.Logging, point.SecurityLogging}},
	} {
		for _, input := range []string{"logging", "socketLog"} {
			t.Run(tc.name+"/"+input, func(t *testing.T) {
				capture := &jsonCaptureFeeder{}
				opts := []Option{WithSource("audit"), WithStorageIndex("archive"), WithOutputs(tc.outputs), WithFeeder(capture)}
				if input == "logging" {
					single, err := NewTailerSingle(newJSONTestFile(t), opts...)
					require.NoError(t, err)
					defer single.file.Close() //nolint:errcheck
					single.feedToIO([][]byte{[]byte("audit record")})
				} else {
					sk, err := NewSocketLogging(opts...)
					require.NoError(t, err)
					sk.feed([][]byte{[]byte("audit record")})
				}
				require.Len(t, capture.feeds, len(tc.cats))
				for i, cat := range tc.cats {
					feed := capture.feeds[i]
					require.Equal(t, cat, feed.category)
					require.Len(t, feed.points, 1)
					pt := feed.points[0]
					require.Equal(t, "audit record", pt.Get("message"))
					name := dkio.FeedSource(input, "audit")
					if cat == point.Logging {
						require.Equal(t, "archive", feed.storageIndex)
						name = dkio.FeedSource(name, "archive")
						pt.Set("message", "changed by logging pipeline")
					} else {
						require.Empty(t, feed.storageIndex)
					}
					require.Equal(t, name, feed.feedSource)
					require.Equal(t, capture.feeds[0].points[0].Time(), pt.Time())
				}
			})
		}
	}
}

func TestFileLogOutputCategoryChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	file, err := os.Create(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, file.Close()) }()
	_, err = file.WriteString("startup\n")
	require.NoError(t, err)

	capture := &jsonCaptureFeeder{}
	opts := []Option{WithSource("audit"), WithFromBeginning(true), WithFeeder(capture)}
	single, err := NewTailerSingle(path, opts...)
	require.NoError(t, err)
	defer single.closeFile()
	require.NoError(t, single.readOnce())
	single.handleConfigUpdate(append(opts, WithOutputs(logtail.SecurityOnly)))
	_, err = file.WriteString("after config\n")
	require.NoError(t, err)
	require.NoError(t, single.readOnce())

	require.Len(t, capture.feeds, 2)
	require.Equal(t, point.Logging, capture.feeds[0].category)
	require.Len(t, capture.feeds[0].points, 1)
	require.Equal(t, "startup", capture.feeds[0].points[0].Get("message"))
	require.Equal(t, point.SecurityLogging, capture.feeds[1].category)
	require.Len(t, capture.feeds[1].points, 1)
	require.Equal(t, "after config", capture.feeds[1].points[0].Get("message"))
}
