// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dialtesting

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	dt "github.com/GuanceCloud/cliutils/dialtesting"
	"github.com/stretchr/testify/require"
)

func TestBrowserResourceConfiguration(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		name := "disabled by default"
		config := "[browser]\nengine = 'chrome'\nengine_path = '/opt/browser/chrome-headless-shell'\n"
		if enabled {
			name = "explicitly enabled"
			config += "load_images = true\nload_fonts = true\n"
		}
		t.Run(name, func(t *testing.T) {
			ipt := defaultInput()
			_, err := toml.Decode(config, ipt)
			require.NoError(t, err)
			require.Equal(t, enabled, ipt.Browser.LoadImages)
			require.Equal(t, enabled, ipt.Browser.LoadFonts)
			task, err := dt.NewTask(`{"name":"resource-config"}`, &dt.BrowserTask{})
			require.NoError(t, err)
			options := map[string]string{}
			require.NoError(t, ipt.applyBrowserOptions(task, options))
			require.Equal(t, "/opt/browser/chrome-headless-shell", options["chrome_path"])
			require.Empty(t, options["lightpanda_path"])
			value := "false"
			if enabled {
				value = "true"
			}
			require.Equal(t, value, options["browser_load_images"])
			require.Equal(t, value, options["browser_load_fonts"])
		})
	}

	t.Run("environment initializes configuration and preserves invalid values", func(t *testing.T) {
		ipt := defaultInput()
		ipt.Browser = nil
		ipt.ReadEnv(map[string]string{
			"ENV_INPUT_DIALTESTING_BROWSER_LOAD_IMAGES": "true",
			"ENV_INPUT_DIALTESTING_BROWSER_LOAD_FONTS":  "true",
		})
		require.NotNil(t, ipt.Browser)
		require.True(t, ipt.Browser.LoadImages)
		require.True(t, ipt.Browser.LoadFonts)
		ipt.ReadEnv(map[string]string{
			"ENV_INPUT_DIALTESTING_BROWSER_LOAD_IMAGES": "invalid",
			"ENV_INPUT_DIALTESTING_BROWSER_LOAD_FONTS":  "invalid",
		})
		require.True(t, ipt.Browser.LoadImages)
		require.True(t, ipt.Browser.LoadFonts)
		ipt.ReadEnv(map[string]string{
			"ENV_INPUT_DIALTESTING_BROWSER_LOAD_IMAGES": "false",
			"ENV_INPUT_DIALTESTING_BROWSER_LOAD_FONTS":  "false",
		})
		require.False(t, ipt.Browser.LoadImages)
		require.False(t, ipt.Browser.LoadFonts)
	})

	for _, name := range []string{"chrome", " CHROMIUM "} {
		engine, err := normalizeBrowserEngine(name)
		require.NoError(t, err)
		require.Equal(t, "chrome", engine)
	}
	require.Contains(t, defaultInput().SampleConfig(), "load_images = false")
	require.Contains(t, defaultInput().SampleConfig(), "load_fonts = false")
}

func TestBrowserSandboxConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		allow        bool
	}{
		{name: "default permits compatibility mode", allow: true},
		{name: "strict sandbox", config: "allow_no_sandbox = false", allow: false},
		{name: "explicit compatibility mode", config: "allow_no_sandbox = true", allow: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := defaultInput()
			_, err := toml.Decode("[browser]\nengine = 'chrome'\n"+tc.config, ipt)
			require.NoError(t, err)
			require.Equal(t, tc.allow, ipt.Browser.AllowNoSandbox)
			task, err := dt.NewTask(`{"advance_options":{"allow_no_sandbox":true}}`, &dt.BrowserTask{})
			require.NoError(t, err)
			options := map[string]string{}
			require.NoError(t, ipt.applyBrowserOptions(task, options))
			require.Equal(t, fmt.Sprint(tc.allow), options[browserAllowNoSandboxOption])

			var encoded strings.Builder
			require.NoError(t, toml.NewEncoder(&encoded).Encode(struct {
				Browser *BrowserDialConfig `toml:"browser"`
			}{Browser: ipt.Browser}))
			reloaded := defaultInput()
			_, err = toml.Decode(encoded.String(), reloaded)
			require.NoError(t, err)
			require.Equal(t, tc.allow, reloaded.Browser.AllowNoSandbox)
		})
	}
	ipt := defaultInput()
	ipt.Browser = nil
	ipt.ReadEnv(map[string]string{"ENV_INPUT_DIALTESTING_BROWSER_ENGINE": "chrome"})
	ipt.ReadEnv(map[string]string{"ENV_INPUT_DIALTESTING_BROWSER_ALLOW_NO_SANDBOX": "invalid"})
	require.True(t, ipt.Browser.AllowNoSandbox)
	ipt.ReadEnv(map[string]string{"ENV_INPUT_DIALTESTING_BROWSER_ALLOW_NO_SANDBOX": "false"})
	ipt.ReadEnv(map[string]string{"ENV_INPUT_DIALTESTING_BROWSER_ALLOW_NO_SANDBOX": "invalid"})
	require.False(t, ipt.Browser.AllowNoSandbox)
	ipt.ReadEnv(map[string]string{"ENV_INPUT_DIALTESTING_BROWSER_ALLOW_NO_SANDBOX": "true"})
	require.True(t, ipt.Browser.AllowNoSandbox)
}

// Run with a local Chrome/Headless Shell binary to verify the complete path
// from input configuration through BrowserTask and the runner to HTTP requests.
func TestChromeBrowserResourceLoading(t *testing.T) {
	executable := os.Getenv("DATAKIT_TEST_CHROME_PATH")
	if executable == "" {
		t.Skip("set DATAKIT_TEST_CHROME_PATH to run the browser integration test")
	}
	image, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		images bool
		fonts  bool
	}{
		{name: "default"},
		{name: "images only", images: true},
		{name: "fonts only", fonts: true},
		{name: "both", images: true, fonts: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var images, fonts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/image.png":
					images.Add(1)
					w.Header().Set("Content-Type", "image/png")
					_, err := w.Write(image)
					if err != nil {
						t.Errorf("write test image: %v", err)
					}
				case "/font.woff2":
					fonts.Add(1)
					http.NotFound(w, r)
				default:
					w.Header().Set("Content-Type", "text/html")
					_, err := w.Write([]byte(`<img src="/image.png"><script>window.fontDone = new FontFace('probe', 'url(/font.woff2)').load().catch(() => null);</script>`))
					if err != nil {
						t.Errorf("write test page: %v", err)
					}
				}
			}))
			t.Cleanup(server.Close)
			payload, err := json.Marshal(&dt.BrowserTask{
				Task:          &dt.Task{Name: tc.name},
				BrowserConfig: "timeout_ms: 10000\nsteps:\n  - action: goto\n    url: " + server.URL + "\n  - action: eval\n    value: 'window.fontDone'\n",
			})
			require.NoError(t, err)
			task, err := dt.NewTask(string(payload), &dt.BrowserTask{})
			require.NoError(t, err)
			ipt := defaultInput()
			ipt.DisableInternalNetworkTask = false
			ipt.Browser = &BrowserDialConfig{Engine: "chrome", EnginePath: executable, LoadImages: tc.images, LoadFonts: tc.fonts}
			options := map[string]string{}
			require.NoError(t, ipt.applyBrowserOptions(task, options))
			task.SetOption(options)
			require.NoError(t, task.Run())
			reasons, success := task.CheckResult()
			require.True(t, success, "browser failed: %v", reasons)
			require.Equal(t, tc.images, images.Load() > 0)
			require.Equal(t, tc.fonts, fonts.Load() > 0)
		})
	}
}

func TestChromeSandboxTaskPolicy(t *testing.T) {
	executable := os.Getenv("DATAKIT_TEST_CHROME_PATH")
	if executable == "" {
		t.Skip("set DATAKIT_TEST_CHROME_PATH to verify task sandbox policy")
	}
	t.Setenv("CHROME_SANDBOX_TEST_BINARY", executable)
	wrapper := filepath.Join(t.TempDir(), "chrome-headless-shell")
	fixture := `#!/bin/sh
case " $* " in
  *" --no-sandbox "*) exec "$CHROME_SANDBOX_TEST_BINARY" "$@" ;;
  *) echo 'No usable sandbox!' >&2; exit 1 ;;
esac
`
	require.NoError(t, os.WriteFile(wrapper, []byte(fixture), 0o755))
	var visits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		visits.Add(1)
		_, _ = w.Write([]byte("<title>sandbox policy ready</title>"))
	}))
	defer server.Close()
	for _, tc := range []struct {
		name, config, env string
		success           bool
	}{
		{name: "default permits fallback", success: true},
		{name: "configuration requires sandbox", config: "allow_no_sandbox = false"},
		{name: "environment requires sandbox", env: "false"},
		{name: "environment enables fallback", config: "allow_no_sandbox = false", env: "true", success: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt := defaultInput()
			_, err := toml.Decode("[browser]\nengine = 'chrome'\n"+tc.config, ipt)
			require.NoError(t, err)
			ipt.Browser.EnginePath = wrapper
			ipt.DisableInternalNetworkTask = false
			if tc.env != "" {
				ipt.ReadEnv(map[string]string{"ENV_INPUT_DIALTESTING_BROWSER_ALLOW_NO_SANDBOX": tc.env})
			}
			task, err := dt.NewTask("", &dt.BrowserTask{
				Task: &dt.Task{Name: "sandbox policy"},
				BrowserConfig: "timeout_ms: 5000\nsteps:\n- action: goto\n  url: " + server.URL +
					"\n- action: assert_title\n  equals: sandbox policy ready\n",
			})
			require.NoError(t, err)
			options := map[string]string{}
			require.NoError(t, ipt.applyBrowserOptions(task, options))
			task.SetOption(options)
			before := visits.Load()
			require.NoError(t, task.Run())
			reasons, success := task.CheckResult()
			require.Equal(t, tc.success, success, "task result: %v", reasons)
			if !tc.success {
				require.Equal(t, before, visits.Load(), "strict mode must not load the page without a sandbox")
			}
		})
	}
}

func TestChromeBrowserEngineSwitch(t *testing.T) {
	executable := os.Getenv("DATAKIT_TEST_CHROME_PATH")
	if executable == "" {
		t.Skip("set DATAKIT_TEST_CHROME_PATH to verify switching the node engine")
	}
	temporary := t.TempDir()
	t.Setenv("TMPDIR", temporary)
	cancelEntered := make(chan struct{})
	var cancelVisits atomic.Int32
	retryEntered := make(chan struct{})
	var retryVisits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cancel" && cancelVisits.Add(1) == 1 {
			close(cancelEntered)
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/backoff" && retryVisits.Add(1) == 1 {
			close(retryEntered)
			_, _ = w.Write([]byte("<title>first attempt failed</title>"))
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<title>engine switch ready</title>"))
	}))
	defer server.Close()
	ipt := defaultInput()
	ipt.DisableInternalNetworkTask = false
	ipt.Browser = &BrowserDialConfig{Engine: "chrome", EnginePath: executable}
	for _, requested := range []string{"", "lightpanda", "chrome"} {
		t.Run("task_engine_"+requested, func(t *testing.T) {
			browserTask := &dt.BrowserTask{
				Task: &dt.Task{Name: "switch to Chrome"},
				BrowserConfig: "timeout_ms: 10000\nsteps:\n- action: goto\n  url: " + server.URL +
					"\n- action: assert_title\n  equals: engine switch ready\n",
				AdvanceOptions: &dt.BrowserAdvanceOption{Engine: requested},
			}
			task, err := dt.NewTask("", browserTask)
			require.NoError(t, err)
			options := map[string]string{}
			require.NoError(t, ipt.applyBrowserOptions(task, options))
			require.Equal(t, "chrome", task.(*dt.BrowserTask).AdvanceOptions.Engine)
			require.Equal(t, executable, options["chrome_path"])
			task.SetOption(options)
			ids := make(map[string]bool)
			for round := 0; round < 3; round++ {
				require.NoError(t, task.Run())
				reasons, success := task.CheckResult()
				require.True(t, success, "task failed: %v", reasons)
				tags, fields := task.GetResults()
				require.EqualValues(t, 1, fields["success"])
				require.Equal(t, "chrome", tags["browser_engine"])
				id := fields["browser_run_id"].(string)
				require.NotEmpty(t, id)
				require.False(t, ids[id], "each execution must have a new result ID")
				ids[id] = true
			}
		})
	}
	t.Run("stopped task can run again", func(t *testing.T) {
		browserTask := &dt.BrowserTask{
			Task: &dt.Task{Name: "stop and recover"},
			BrowserConfig: "timeout_ms: 8000\nsteps:\n- action: goto\n  url: " + server.URL +
				"/cancel\n- action: assert_title\n  equals: engine switch ready\n",
			RetryOptions: &dt.BrowserRetryOption{Enabled: true, Count: 1, IntervalSec: 5},
		}
		task, err := dt.NewTask("", browserTask)
		require.NoError(t, err)
		options := map[string]string{}
		require.NoError(t, ipt.applyBrowserOptions(task, options))
		task.SetOption(options)
		done := make(chan error, 1)
		go func() { done <- task.Run() }()
		select {
		case <-cancelEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("task did not reach the cancellation fixture")
		}
		task.(*dt.BrowserTask).Stop()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(8 * time.Second):
			t.Fatal("stopped task did not finish")
		}
		_, success := task.CheckResult()
		require.False(t, success)
		require.EqualValues(t, 1, cancelVisits.Load(), "a stopped task must not retry")
		require.NoError(t, task.Run())
		reasons, success := task.CheckResult()
		require.True(t, success, "task did not recover: %v", reasons)
	})
	t.Run("stop during retry wait", func(t *testing.T) {
		browserTask := &dt.BrowserTask{
			Task: &dt.Task{Name: "stop retry wait"},
			BrowserConfig: "timeout_ms: 8000\nsteps:\n- action: goto\n  url: " + server.URL +
				"/backoff\n- action: assert_title\n  equals: engine switch ready\n  timeout_ms: 100\n",
			RetryOptions: &dt.BrowserRetryOption{Enabled: true, Count: 1, IntervalSec: 5},
		}
		task, err := dt.NewTask("", browserTask)
		require.NoError(t, err)
		options := map[string]string{}
		require.NoError(t, ipt.applyBrowserOptions(task, options))
		task.SetOption(options)
		done := make(chan error, 1)
		go func() { done <- task.Run() }()
		select {
		case <-retryEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("first attempt did not start")
		}
		// A finished browser and the still-running task identify the retry wait.
		require.Eventually(t, func() bool {
			entries, err := os.ReadDir(temporary)
			if err != nil {
				return false
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), "chromedp-runner") {
					return false
				}
			}
			return true
		}, 3*time.Second, 50*time.Millisecond)
		task.(*dt.BrowserTask).Stop()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(2 * time.Second):
			t.Fatal("retry wait did not stop promptly")
		}
		require.EqualValues(t, 1, retryVisits.Load())
		_, success := task.CheckResult()
		require.False(t, success)
		require.NoError(t, task.Run())
		reasons, success := task.CheckResult()
		require.True(t, success, "task did not recover: %v", reasons)
	})
	require.Eventually(t, func() bool {
		entries, err := os.ReadDir(temporary)
		return err == nil && len(entries) == 0
	}, 3*time.Second, 100*time.Millisecond, "task scripts and browser profiles must be removed")
}
