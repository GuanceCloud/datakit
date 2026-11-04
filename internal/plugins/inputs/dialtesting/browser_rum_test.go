// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/GuanceCloud/cliutils/dialtesting/browserdial/chrome"
	"github.com/GuanceCloud/cliutils/dialtesting/browserdial/evidence"
	"github.com/GuanceCloud/cliutils/dialtesting/browserdial/lightpanda"
	"github.com/GuanceCloud/cliutils/dialtesting/browserdial/runner"
	"github.com/GuanceCloud/cliutils/dialtesting/browserdial/script"
	"github.com/stretchr/testify/require"
)

type rumTestEngine struct {
	runner.Engine
	t          *testing.T
	context    runner.SyntheticsContext
	configured bool
	fail       bool
}

func (e *rumTestEngine) ConfigureBrowser(_ context.Context, config runner.BrowserConfig) error {
	e.context = config.Synthetics
	e.configured = true
	return nil
}

func (e *rumTestEngine) Navigate(context.Context, string) error {
	require.True(e.t, e.configured, "RUM context must be configured before navigation")
	if e.fail {
		return errors.New("first attempt failed")
	}
	return nil
}

func (*rumTestEngine) Close(context.Context) error            { return nil }
func (*rumTestEngine) URL(context.Context) (string, error)    { return "https://example.com", nil }
func (*rumTestEngine) Title(context.Context) (string, error)  { return "test", nil }
func (*rumTestEngine) ConsoleEvents() []evidence.ConsoleEvent { return nil }
func (*rumTestEngine) NetworkEvents() []evidence.NetworkEvent { return nil }
func (*rumTestEngine) CaptureDOM(context.Context) (evidence.DomSnapshot, error) {
	return evidence.DomSnapshot{}, nil
}

func TestBrowserRUMRunnerCorrelation(t *testing.T) {
	for _, taskID := range []string{"task-public-id", ""} {
		t.Run("task="+taskID, func(t *testing.T) {
			var engines []*rumTestEngine
			result := runner.RunScript(context.Background(), script.Script{
				Steps: []script.Step{{Action: "goto", URL: "https://example.com"}},
			}, runner.Options{
				SyntheticsTestID: taskID,
				RetryCount:       1,
				EngineFactory: func(_ context.Context, options runner.EngineOptions) (runner.Engine, error) {
					e := &rumTestEngine{t: t, fail: len(engines) == 0}
					engines = append(engines, e)
					require.NotEmpty(t, options.RunID)
					return e, nil
				},
			})
			require.True(t, result.Success, "%+v", result.Error)
			require.Len(t, engines, 2)
			require.Len(t, result.RetryRecords, 2)
			for i, e := range engines {
				require.Equal(t, taskID, e.context.TestID)
				require.Equal(t, result.RetryRecords[i].BrowserRunID, e.context.ResultID)
				initScript, err := e.context.InitScript()
				require.NoError(t, err)
				if taskID == "" {
					require.Empty(t, initScript)
				} else {
					require.NotEmpty(t, initScript)
				}
			}
			require.Equal(t, result.RunID, engines[1].context.ResultID)
			if taskID != "" {
				require.NotEqual(t, engines[0].context.ResultID, engines[1].context.ResultID)
			}
		})
	}
}

// These integration tests use explicitly supplied binaries; ordinary unit tests
// never download a browser or depend on a browser installed on the runner.
func TestBrowserRUMIntegration(t *testing.T) {
	for _, engineName := range []string{"chrome", "pooled-chrome", "lightpanda"} {
		t.Run(engineName, func(t *testing.T) {
			browserPath := os.Getenv("DATAKIT_TEST_CHROME")
			if engineName == "lightpanda" {
				browserPath = os.Getenv("DATAKIT_TEST_LIGHTPANDA")
			}
			if browserPath == "" {
				t.Skip("set DATAKIT_TEST_CHROME or DATAKIT_TEST_LIGHTPANDA to run browser integration tests")
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			options := runner.EngineOptions{ChromePath: browserPath, LightpandaPath: browserPath, StartupTimeout: 10 * time.Second}
			factory := runner.EngineFactory(chrome.NewEngine)
			if engineName == "lightpanda" {
				factory = lightpanda.NewEngine
			} else if engineName == "pooled-chrome" {
				pool, err := chrome.NewPool(ctx, 2, options)
				require.NoError(t, err)
				defer pool.Close()
				factory = pool.Factory
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				_, err := fmt.Fprint(w, `<!doctype html><html><head><script>
window.firstContext = {
  enabled: window._DATAFLUX_SYNTHETICS_BROWSER === true,
  test_id: window._GUANCE_SYNTHETICS_PUBLIC_ID || "",
  result_id: window._GUANCE_SYNTHETICS_RESULT_ID || ""
};
</script></head><body>RUM test</body></html>`)
				if err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			// Different ports provide distinct origins for the navigation check.
			other := httptest.NewServer(server.Config.Handler)
			defer other.Close()
			// Keep another execution alive while creating and reusing targets.
			// Its context must not change when the other execution is configured.
			retained, err := factory(ctx, options)
			require.NoError(t, err)
			defer func() { require.NoError(t, retained.Close(context.Background())) }()
			configurator, ok := retained.(runner.BrowserConfigurator)
			require.True(t, ok)
			require.NoError(t, configurator.ConfigureBrowser(ctx, runner.BrowserConfig{
				Synthetics: runner.SyntheticsContext{TestID: "retained-task", ResultID: "retained-run"},
			}))
			require.NoError(t, retained.Navigate(ctx, server.URL))
			for _, correlation := range []runner.SyntheticsContext{
				{TestID: `task-";window.injected=true;//</script>` + "\u2028中文", ResultID: "run-first"},
				{TestID: "task-second", ResultID: "run-second"},
				{},
			} {
				func() {
					e, err := factory(ctx, options)
					require.NoError(t, err)
					defer func() { require.NoError(t, e.Close(context.Background())) }()
					configurator, ok := e.(runner.BrowserConfigurator)
					require.True(t, ok)
					require.NoError(t, configurator.ConfigureBrowser(ctx, runner.BrowserConfig{Synthetics: correlation}))
					for _, target := range []string{server.URL, server.URL, other.URL} {
						require.NoError(t, e.Navigate(ctx, target))
						observed, err := e.Eval(ctx, "window.firstContext")
						require.NoError(t, err)
						var actual struct {
							Enabled bool `json:"enabled"`
							runner.SyntheticsContext
						}
						require.NoError(t, json.Unmarshal([]byte(observed), &actual))
						require.Equal(t, correlation, actual.SyntheticsContext)
						require.Equal(t, correlation.TestID != "", actual.Enabled)
						injected, err := e.Eval(ctx, "window.injected === true")
						require.NoError(t, err)
						require.Equal(t, "false", injected)
					}
				}()
				observed, err := retained.Eval(ctx, "window.firstContext")
				require.NoError(t, err)
				require.JSONEq(t, `{"enabled":true,"test_id":"retained-task","result_id":"retained-run"}`, observed)
			}
		})
	}
}

func TestBrowserRUMTaskRetries(t *testing.T) {
	for _, engineName := range []string{"chrome", "lightpanda"} {
		t.Run(engineName, func(t *testing.T) { testBrowserRUMTaskRetries(t, engineName) })
	}
}

func testBrowserRUMTaskRetries(t *testing.T, engineName string) {
	t.Helper()
	browserPath := os.Getenv("DATAKIT_TEST_CHROME")
	optionName := "chrome_path"
	if engineName == "lightpanda" {
		browserPath = os.Getenv("DATAKIT_TEST_LIGHTPANDA")
		optionName = "lightpanda_path"
	}
	if browserPath == "" {
		t.Skip("set DATAKIT_TEST_CHROME or DATAKIT_TEST_LIGHTPANDA to verify DataKit retry result serialization")
	}
	var ids []string
	var mu sync.Mutex
	visits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/record" {
			mu.Lock()
			ids = append(ids, r.URL.Query().Get("id"))
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path != "/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		visits++
		title := "first attempt"
		if visits > 1 {
			title = "success"
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html")
		_, err := fmt.Fprintf(w, `<html><head><script>
if (window._DATAFLUX_SYNTHETICS_BROWSER && window._GUANCE_SYNTHETICS_PUBLIC_ID === "task-retries") {
fetch("/record?id=" + encodeURIComponent(window._GUANCE_SYNTHETICS_RESULT_ID))
  .then(() => document.body.setAttribute("data-rum-ready", "true"));
}
</script><title>%s</title></head><body></body></html>`, title)
		if err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	browserTask := &dt.BrowserTask{
		Task:           &dt.Task{ExternalID: "task-retries", Name: "RUM retry", Frequency: "1m"},
		BrowserConfig:  fmt.Sprintf("timeout_ms: 10000\nsteps:\n- action: goto\n  url: %s\n- action: wait_for_selector\n  selector: '[data-rum-ready]'\n- action: assert_title\n  equals: success\n  timeout_ms: 100\n", server.URL),
		AdvanceOptions: &dt.BrowserAdvanceOption{Engine: engineName},
		RetryOptions:   &dt.BrowserRetryOption{Enabled: true, Count: 1, IntervalSec: 5},
	}
	task, err := dt.NewTask("", browserTask)
	require.NoError(t, err)
	task.SetOption(map[string]string{optionName: browserPath})
	require.NoError(t, task.Run())
	_, fields := task.GetResults()
	require.Equal(t, int64(1), fields["success"])
	var records []struct {
		BrowserRunID string `json:"browser_run_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(fields["retry_records"].(string)), &records))
	require.Len(t, records, 2)
	require.NotEmpty(t, records[0].BrowserRunID)
	require.NotEqual(t, records[0].BrowserRunID, records[1].BrowserRunID)
	require.Equal(t, fields["browser_run_id"], records[1].BrowserRunID)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{records[0].BrowserRunID, records[1].BrowserRunID}, ids)
}
