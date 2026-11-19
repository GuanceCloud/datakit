// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dataway

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	T "testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func TestUsageTraceUpstreamError(t *T.T) {
	const token = "test-usage-token"
	body := []byte(`{"token":"test-usage-token"}`)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, token, r.URL.Query().Get("token"))
		b, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, body, b)
		http.Error(w, string(b), http.StatusForbidden)
	}))
	defer ts.Close()

	dw := NewDefaultDataway()
	require.NoError(t, dw.Init(WithURLs(ts.URL+"?token="+token)))
	err := dw.UsageTrace(body)
	require.ErrorContains(t, err, "403")
	require.NotContains(t, err.Error(), token)
}

func TestNTP(t *T.T) {
	t.Run(`basic`, func(t *T.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.NotEmpty(t, r.URL.Query().Get("token"))

			n := ntpResp{
				TimestampSec: time.Now().Unix(),
			}
			j, err := json.Marshal(n)
			assert.NoError(t, err)

			w.WriteHeader(200)
			w.Write(j)
		}))

		dw := NewDefaultDataway()
		dw.NTP = &ntp{
			Interval:   time.Second,
			SyncOnDiff: time.Second,
		}

		assert.NoError(t, dw.Init(WithURLs(fmt.Sprintf("%s?token=tkn_xxxxxxxx", ts.URL))))

		diff, err := dw.doTimeDiff()

		assert.NoErrorf(t, err, "dataway: %+#v", dw)

		assert.Equal(t, int64(0), diff)
	})
}

func TestDWAPIs(t *T.T) {
	t.Run("apis-without-sink-headers", func(t *T.T) {
		dw := NewDefaultDataway()
		dw.EnableSinker = true

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Emptyf(t, r.Header.Get(HeaderXGlobalTags), "failed on request %s", r.URL.Path)
			assert.Emptyf(t, r.Header.Get(HeaderXGlobalTagsV2), "failed on request %s", r.URL.Path)

			body, err := io.ReadAll(r.Body)
			defer r.Body.Close()
			assert.NoError(t, err)
			t.Logf("%s %s => body: %d", r.Method, r.URL.Path, len(body))
			w.WriteHeader(200)
		}))

		assert.NoError(t, dw.Init(
			WithURLs(fmt.Sprintf("%s?token=tkn_11111111111111111111", ts.URL)),
			WithGlobalTags(map[string]string{
				"tag1": "value1",
				"tag2": "value2",
			})))

		_, err := dw.Pull("some-args")
		assert.NoError(t, err)

		buf := bytes.NewBuffer([]byte(`some log`))
		_, err = dw.UploadLog(buf, "some-host")
		assert.NoError(t, err)

		_, err = dw.DeleteObjectLabels("", nil)
		assert.NoError(t, err)

		_, err = dw.UpsertObjectLabels("", nil)
		assert.NoError(t, err)

		dw.DatawayList()

		buf = bytes.NewBuffer([]byte("some txt"))
		_, err = dw.ElectionHeartbeat("", "", buf)
		assert.NoError(t, err)

		buf = bytes.NewBuffer([]byte("some txt"))
		_, err = dw.Election("", "", buf)
		assert.NoError(t, err)

		_, err = dw.DQLQuery(nil)
		assert.NoError(t, err)

		_, err = dw.WorkspaceQuery(nil)
		assert.NoError(t, err)

		t.Cleanup(func() {
			ts.Close()
		})
	})

	t.Run("upload-bugreport", func(t *T.T) {
		dw := NewDefaultDataway()

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "/v1/write/bugreport", r.URL.Path)
			assert.Equal(t, "some-host", r.Header.Get("Host-Name"))
			assert.Equal(t, "application/zip", r.Header.Get("Content-Type"))

			body, err := io.ReadAll(r.Body)
			defer r.Body.Close()
			assert.NoError(t, err)
			assert.Equal(t, "bugreport-content", string(body))

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))

		assert.NoError(t, dw.Init(
			WithURLs(fmt.Sprintf("%s?token=tkn_11111111111111111111", ts.URL)),
		))

		buf := bytes.NewBufferString("bugreport-content")
		_, err := dw.UploadBugReport(buf, "some-host")
		assert.NoError(t, err)

		t.Cleanup(func() {
			ts.Close()
		})
	})

	t.Run("apis-without-sink-headers-v2", func(t *T.T) {
		dw := NewDefaultDataway()
		dw.EnableSinker = true
		dw.SinkerHeaderVersion = "v2"
		dw.NTP = &ntp{
			Interval:   time.Second,
			SyncOnDiff: time.Second,
		}

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Emptyf(t, r.Header.Get(HeaderXGlobalTags), "failed on request %s", r.URL.Path)
			assert.Emptyf(t, r.Header.Get(HeaderXGlobalTagsV2), "failed on request %s", r.URL.Path)

			if r.URL.Path == "/v1/ntp" {
				n := ntpResp{
					TimestampSec: time.Now().Unix(),
				}
				j, err := json.Marshal(n)
				assert.NoError(t, err)
				w.WriteHeader(200)
				_, _ = w.Write(j)
				return
			}

			w.WriteHeader(200)
			_, _ = w.Write([]byte("ok"))
		}))

		assert.NoError(t, dw.Init(
			WithURLs(fmt.Sprintf("%s?token=tkn_11111111111111111111", ts.URL)),
			WithGlobalTags(map[string]string{
				"tag1": "value1",
				"tag2": "12\n3",
			})))

		_, err := dw.Pull("some-args")
		assert.NoError(t, err)

		_, err = dw.doTimeDiff()
		assert.NoError(t, err)

		t.Cleanup(func() {
			ts.Close()
		})
	})
}

func TestReplayAssetAPIsRegisteredInDatawayList(t *T.T) {
	assert.Contains(t, datawayAPIs, datakit.SessionReplayAssetUpload)
	assert.Contains(t, datawayAPIs, datakit.SessionReplayAssetCheck)
	assert.Contains(t, datawayAPIs, datakit.SessionReplayAssetGet)
}
