// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package promsd

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const testTargetGroupsJSON = `[
  {
    "targets": ["127.0.0.1:19090"],
    "labels": {"context_path": "/ai-dm"}
  }
]`

func TestHTTPSDDiscoverTargetGroups(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(resp http.ResponseWriter, _ *http.Request) {
		resp.Header().Set("Content-Type", "application/json")
		if _, err := resp.Write([]byte(testTargetGroupsJSON)); err != nil {
			t.Errorf("write HTTP SD response: %s", err)
		}
	}))
	defer server.Close()

	sd := &HTTPSD{ServiceURL: server.URL, logger: logger.SLogger("promsd-test-http")}
	groups, err := sd.discoverTargetGroups(t.Context())
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, []string{"127.0.0.1:19090"}, groups[0].Targets)
	assert.Equal(t, "/ai-dm", groups[0].Labels["context_path"])
	assertDiscoveredTargetURL(t, relabelMetricsPathConfig(t, "context_path"), groups[0].Targets[0], groups[0].Labels,
		"http://127.0.0.1:19090/ai-dm/actuator/prometheus")
}

func TestFileSDReadTargetGroups(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "targets.json")
	require.NoError(t, os.WriteFile(path, []byte(testTargetGroupsJSON), 0o600))

	groups, err := readTargetGroups([]string{path})
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, []string{"127.0.0.1:19090"}, groups[0].Targets)
	assert.Equal(t, "/ai-dm", groups[0].Labels["context_path"])
	assertDiscoveredTargetURL(t, relabelMetricsPathConfig(t, "context_path"), groups[0].Targets[0], groups[0].Labels,
		"http://127.0.0.1:19090/ai-dm/actuator/prometheus")
}

func relabelMetricsPathConfig(t *testing.T, sourceLabel string) *ScrapeConfig {
	t.Helper()

	cfg := &ScrapeConfig{
		Scheme:      "http",
		MetricsPath: "/actuator/prometheus",
		RelabelConfigs: []*RelabelConfig{
			{
				SourceLabels: []string{sourceLabel},
				Regex:        strptr("(.+)"),
				TargetLabel:  "__metrics_path__",
				Replacement:  strptr("$1/actuator/prometheus"),
			},
		},
	}
	require.NoError(t, cfg.setupRelabelConfigs())
	return cfg
}

func assertDiscoveredTargetURL(
	t *testing.T,
	cfg *ScrapeConfig,
	address string,
	labels map[string]string,
	wantURL string,
) {
	t.Helper()

	prepared, keep, err := prepareTarget(cfg, address, labels, mustParseParams(t, cfg.Params))
	require.NoError(t, err)
	require.True(t, keep)
	assert.Equal(t, wantURL, prepared.URL)
}

func TestElectionResumesUnchangedTarget(t *testing.T) {
	var discoveries, scrapes atomic.Int32
	firstScrape := make(chan struct{})
	canceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/targets":
			discoveries.Add(1)
			_, _ = fmt.Fprintf(w, `[{"targets":[%q]}]`, r.Host)
		case "/metrics":
			if scrapes.Add(1) == 1 {
				close(firstScrape)
				<-r.Context().Done()
				close(canceled)
				return
			}
			_, _ = fmt.Fprintln(w, "# TYPE active_value gauge\nactive_value 1")
		}
	}))
	defer server.Close()
	defer server.CloseClientConnections()

	ipt := inputs.AllInputs[inputName]().(*Input)
	ipt.HTTPSD = &HTTPSD{ServiceURL: server.URL + "/targets", RefreshInterval: time.Minute}
	ipt.Scrape = &ScrapeConfig{Scheme: "http", MetricsPath: "/metrics", Interval: 100 * time.Millisecond}
	feeder := dkio.NewMockedFeeder()
	ipt.feeder = feeder

	require.NoError(t, ipt.Pause())
	done := make(chan struct{})
	go func() {
		defer close(done)
		ipt.Run()
	}()
	defer func() {
		ipt.Terminate()
		<-done
	}()

	assert.Never(t, func() bool { return discoveries.Load() > 0 }, time.Second, 10*time.Millisecond,
		"discovery started before the first election win")
	require.NoError(t, ipt.Resume())
	select {
	case <-firstScrape:
	case <-time.After(3 * time.Second):
		t.Fatal("first election win did not start scraping")
	}

	require.NoError(t, ipt.Pause())
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("losing the election did not cancel the active scrape")
	}

	require.NoError(t, ipt.Resume())
	_, err := feeder.NPoints(1, 3*time.Second)
	require.NoError(t, err, "the unchanged target should produce metrics after re-election")
}
