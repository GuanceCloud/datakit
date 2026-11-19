// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package rum

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	T "testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/dataway"
)

func TestLimitReaderClose(t *T.T) {
	r := io.NopCloser(strings.NewReader("hello world!!!!!"))

	lr := newLimitReader(r, 10)

	c, err := io.ReadAll(lr)

	assert.Error(t, err)
	assert.Len(t, c, 10)
	assert.ErrorIs(t, err, errLimitReader)

	t.Log(err, len(c), string(c), errors.Is(err, errLimitReader))
}

func buildSessionReplayRequest() (string, []byte) {
	var (
		appID      = "web_abcdefghijklmn"
		viewID     = "8a5fcfb3-9f18-4658-8898-5adcc9684abd"
		appENV     = "production"
		appVersion = "1.0.0"
		sessionID  = "f4b0ba4f-6176-462d-9569-2db109d7b9g9"
	)

	buf := bytes.NewBuffer(nil)
	w := multipart.NewWriter(buf)

	fields := map[string]string{
		"records_count":     "429",
		"index_in_view":     "0",
		"source":            "browser",
		"sdk_version":       "v3.1.0",
		"start":             strconv.FormatInt(time.Now().Add(time.Hour*-1).UnixMilli(), 10),
		"end":               strconv.FormatInt(time.Now().UnixMilli(), 10),
		"app_id":            appID,
		"view_id":           viewID,
		"creation_reason":   "init",
		"session_id":        sessionID,
		"env":               appENV,
		"service":           "session-replay",
		"version":           appVersion,
		"raw_segment_size":  "51897",
		"has_full_snapshot": "true",
		"sdk_name":          "df_web_rum_sdk",
	}

	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			log.Fatal(err)
		}
	}

	wp, err := w.CreateFormFile("segment", "segment")
	if err != nil {
		log.Fatal(err)
	}

	fileBytes, err := os.ReadFile("./testdata/session_replay.dat")
	if err != nil {
		log.Fatal(err)
	}

	if _, err := wp.Write(fileBytes); err != nil {
		log.Fatal(err)
	}

	if err := w.Close(); err != nil {
		log.Fatal(err)
	}

	return w.FormDataContentType(), buf.Bytes()
}

func TestZipInject(t *T.T) {
	t.Run(`clean-path`, func(t *T.T) {
		cases := []string{
			"../a/../b",
			"./a//../b",
			"./a//./b",
			"./a/../..",
			"a/../../../../../b/..",
		}

		for _, c := range cases {
			t.Logf("%s -> %s", c, filepath.Clean(c))
		}
	})

	t.Run(`join-path`, func(t *T.T) {
		t.Logf("%s", filepath.Join("/a/b/c", "/d/e"))
		t.Logf("%s", filepath.Join("a/b/c", "/d/e"))
	})
}

func TestEnvVariableHandler(t *testing.T) {
	const token = "test-workspace-3396"
	const body = `{"content":{"a":"b"}}`
	for _, appID := range []string{"", "web_123", "web & mobile+#1"} {
		t.Run(appID, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, url.Values{"token": {token}, "scope": {"rum"}, "app_id": {appID}}, r.URL.Query())
				_, _ = io.WriteString(w, body)
			}))
			defer server.Close()

			dw := dataway.NewDefaultDataway()
			dw.URLs = []string{server.URL + "?token=" + token}
			require.NoError(t, dw.Init())
			useTestDataway(t, dw)

			router := gin.New()
			wrapper := &httpapi.HandlerWrapper{WrappedResponse: true}
			router.GET("/v1/env_variable", wrapper.RawHTTPWrapper(nil, defaultInput().handleEnvVariable))
			resp := httptest.NewRecorder()
			params := url.Values{"app_id": {appID}, "scope": {"caller"}, "token": {"caller"}}
			req := httptest.NewRequest(http.MethodGet, "/v1/env_variable?"+params.Encode(), nil)
			router.ServeHTTP(resp, req)
			require.Equal(t, http.StatusOK, resp.Code)
			require.Equal(t, body, resp.Body.String())
		})
	}
}

func TestRUMDatawayErrors(t *testing.T) {
	const token = "test-workspace-3396"
	for _, failure := range []string{"upstream response", "transport", "request construction"} {
		t.Run(failure, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "upstream detail "+token, http.StatusForbidden)
			}))
			defer server.Close()

			dw := dataway.NewDefaultDataway()
			dw.MaxRetryCount = 1
			dw.URLs = []string{server.URL + "?token=" + token}
			require.NoError(t, dw.Init())
			useTestDataway(t, dw)

			ipt := defaultInput()
			router := gin.New()
			wrapper := &httpapi.HandlerWrapper{WrappedResponse: true}
			router.GET("/v1/env_variable", wrapper.RawHTTPWrapper(nil, ipt.handleEnvVariable))
			router.POST(datakit.SessionReplayAssetCheck, wrapper.RawHTTPWrapper(nil, ipt.handleReplayAssetsCheck))

			switch failure {
			case "transport":
				server.Close()
			case "request construction":
				for _, path := range []string{datakit.EnvVariable, datakit.SessionReplayAssetCheck} {
					dw.GetEndpoints()[0].CategoryURL[path] = "://invalid?token=" + token
				}
			}
			for _, req := range []*http.Request{
				httptest.NewRequest(http.MethodGet, "/v1/env_variable?app_id=web_123", nil),
				httptest.NewRequest(http.MethodPost, datakit.SessionReplayAssetCheck, strings.NewReader(`{"appid":"web_123","files":["logo.png"]}`)),
			} {
				resp := httptest.NewRecorder()
				router.ServeHTTP(resp, req)
				require.Equal(t, http.StatusBadGateway, resp.Code)
				require.JSONEq(t, `{"error_code":"datakit.rumUpstreamRequestFailed","message":"RUM upstream request failed"}`, resp.Body.String())
				require.NotContains(t, resp.Body.String(), token)
				require.NotContains(t, resp.Body.String(), server.URL)
			}
		})
	}
}
