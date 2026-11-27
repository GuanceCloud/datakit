// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package cmds

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/sensitive"
)

func TestBugreport_collectGitRepos(t *testing.T) {
	// Create a temporary directory for testing
	tmpDir, err := os.MkdirTemp("", "test-gitrepos")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create a test Git repo config file
	testConfContent := `[[inputs.example]]
token = """
fixture-first
fixture-second"""
password="secret"
# endpoint = "https://example.invalid?token=fixture-old,fixture-tail&site=east"
script = '''get https://example.invalid?token=fixture-script,fixture-tail
next command'''
fragment = "https://example.invalid?token=fixture-head,fixture-tail#section"
endpoints = ["https://example.invalid/path?token=fixture-left,fixture-right&site=west"]
`
	testConfPath := filepath.Join(tmpDir, "test.conf")
	if err = os.WriteFile(testConfPath, []byte(testConfContent), 0o644); err != nil {
		t.Fatalf("Failed to write test config: %v", err)
	}

	// Create a non-conf file to ensure it's skipped
	testNonConfPath := filepath.Join(tmpDir, "test.txt")
	if err = os.WriteFile(testNonConfPath, []byte("test"), 0o644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	// Save original GitReposDir and restore it later
	originalGitReposDir := datakit.GitReposDir
	datakit.GitReposDir = tmpDir
	defer func() {
		datakit.GitReposDir = originalGitReposDir
	}()

	// Create datakitInfo instance
	info := &datakitInfo{}
	if err = info.init(); err != nil {
		t.Fatalf("Failed to init datakitInfo: %v", err)
	}
	defer info.clean()

	// Test collectGitRepos
	if err = info.collectGitRepos(); err != nil {
		t.Errorf("collectGitRepos failed: %v", err)
	}

	// Verify the file was copied and sanitized
	gitreposDir := filepath.Join(info.tmpDir, "gitrepos")
	copiedFile := filepath.Join(gitreposDir, "test.conf.copy")

	if _, err = os.Stat(copiedFile); os.IsNotExist(err) {
		t.Errorf("Expected copied file %s to exist", copiedFile)
	}

	// Read the copied file and verify sensitive information is sanitized
	content, err := os.ReadFile(copiedFile)
	if err != nil {
		t.Fatalf("Failed to read copied file: %v", err)
	}

	contentStr := string(content)
	require.NotContains(t, contentStr, "fixture-")
	require.Contains(t, contentStr, "https://example.invalid/path?token=******&site=west")
	require.Contains(t, contentStr, "https://example.invalid?token=******&site=east")
	require.Contains(t, contentStr, "https://example.invalid?token=******#section")
	require.Contains(t, contentStr, "next command")
	original, err := os.ReadFile(testConfPath)
	require.NoError(t, err)
	require.Equal(t, testConfContent, string(original))

	if strings.Contains(contentStr, "secret") {
		t.Errorf("Password should be sanitized, but found: %s", contentStr)
	}

	if !strings.Contains(contentStr, "******") {
		t.Errorf("Expected sanitized content to contain ******, but got: %s", contentStr)
	}
}

func TestBugreport_collectLog_externals(t *testing.T) {
	// Create a temporary directory for testing
	tmpDir, err := os.MkdirTemp("", "test-externals")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Create externals directory
	externalsDir := filepath.Join(tmpDir, "externals")
	if err = os.Mkdir(externalsDir, 0o755); err != nil {
		t.Fatalf("Failed to create externals dir: %v", err)
	}

	// Create test log files
	testLogContent := `Test log content`
	testLogPath := filepath.Join(externalsDir, "test.log")
	if err = os.WriteFile(testLogPath, []byte(testLogContent), 0o644); err != nil {
		t.Fatalf("Failed to write test log: %v", err)
	}

	// Create a non-log file to ensure it's skipped
	testNonLogPath := filepath.Join(externalsDir, "test.txt")
	if err = os.WriteFile(testNonLogPath, []byte("test"), 0o644); err != nil {
		t.Fatalf("Failed to write test file: %v", err)
	}

	// Save original InstallDir and restore it later
	originalInstallDir := datakit.InstallDir
	datakit.InstallDir = tmpDir
	defer func() {
		datakit.InstallDir = originalInstallDir
	}()

	// Create datakitInfo instance
	info := &datakitInfo{}
	if err = info.init(); err != nil {
		t.Fatalf("Failed to init datakitInfo: %v", err)
	}
	defer info.clean()

	// Test collectLog with externals
	if err = info.collectLog(); err != nil {
		t.Errorf("collectLog failed: %v", err)
	}

	// Verify the log file was copied
	externalsLogDir := filepath.Join(info.tmpDir, "log", "externals")
	copiedFile := filepath.Join(externalsLogDir, "test.log")

	if _, err := os.Stat(copiedFile); os.IsNotExist(err) {
		t.Errorf("Expected copied log file %s to exist", copiedFile)
	}

	// Read the copied file and verify content
	content, err := os.ReadFile(copiedFile)
	if err != nil {
		t.Fatalf("Failed to read copied log file: %v", err)
	}

	if string(content) != testLogContent {
		t.Errorf("Expected log content to be %q, but got %q", testLogContent, string(content))
	}
}

func TestBugreportWorkspaceEndpoints(t *testing.T) {
	const token = "tkn_12c6abcd01234567890123456789f153"
	const preview = "tkn_12c6******f153"
	const endpoint = "https://example.invalid?site=local&token=" + token
	endpoints := endpoint + ",https://other.invalid?token=" + token
	for _, name := range []string{"ENV_DATAWAY", "ENV_AGGREGATOR_ENDPOINTS"} {
		t.Setenv(name, endpoints)
	}
	info := &datakitInfo{tmpDir: t.TempDir()}
	require.NoError(t, info.collectInfo())
	envs, err := os.ReadFile(filepath.Join(info.tmpDir, "basic", "info"))
	require.NoError(t, err)
	for _, name := range []string{"ENV_DATAWAY", "ENV_AGGREGATOR_ENDPOINTS"} {
		require.Contains(t, string(envs), name+"="+strings.ReplaceAll(endpoints, token, preview))
	}
	require.NotContains(t, string(envs), token)

	src := filepath.Join(t.TempDir(), "pull_config.json")
	dst := filepath.Join(t.TempDir(), "pull_config.json")
	data, err := json.Marshal(map[string]any{"SiteURL": endpoint, "UpdateTime": 123})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(src, data, 0o600))
	require.NoError(t, copyPipelinePullConfig(src, dst))
	copied, err := os.ReadFile(dst)
	require.NoError(t, err)
	require.JSONEq(t, `{"SiteURL":"https://example.invalid?site=local&token=tkn_12c6******f153","UpdateTime":123}`, string(copied))
}

func TestBugreportMainConfigCopy(t *testing.T) {
	oldDir, oldMain := datakit.ConfdDir, datakit.MainConfPath
	t.Cleanup(func() { datakit.ConfdDir, datakit.MainConfPath = oldDir, oldMain })
	datakit.ConfdDir = t.TempDir()
	datakit.MainConfPath = filepath.Join(datakit.ConfdDir, datakit.StrDefaultConfFile)

	const token = "tkn_12c6abcd01234567890123456789f153"
	const conf = `[dataway]
urls = [
  'https://a.invalid?%74oken=` + token + `&site=west',
  "https://b.invalid?to\u006ben=` + token + `&site=east",
]
[git_repos]
password = "private-password"
`
	require.NoError(t, os.WriteFile(datakit.MainConfPath, []byte(conf), 0o600))
	info := &datakitInfo{tmpDir: t.TempDir()}
	require.NoError(t, info.collectConfig())
	data, err := os.ReadFile(filepath.Join(info.tmpDir, "config", "datakit.conf.copy"))
	require.NoError(t, err)
	require.Contains(t, string(data), "https://a.invalid?%74oken=******&site=west")
	require.Contains(t, string(data), "https://b.invalid?token=******&site=east")
	require.Contains(t, string(data), `password = "******"`)
	require.NotContains(t, string(data), token)
	require.NotContains(t, string(data), "private-password")
	original, err := os.ReadFile(datakit.MainConfPath)
	require.NoError(t, err)
	require.Equal(t, conf, string(original))

	// A malformed main config must not fall back to a raw copy.
	require.NoError(t, os.WriteFile(datakit.MainConfPath, []byte(conf+"["), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(datakit.ConfdDir, "cpu.conf"), []byte("[[inputs.cpu]]\ntoken = '''sample\ncredential'''"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(datakit.ConfdDir, "bad.conf"), []byte("token = '''unterminated"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(datakit.ConfdDir, "large.conf"), []byte("#"+strings.Repeat("x", ws.MaxCollectorConfigSize)), 0o600))
	info.tmpDir = t.TempDir()
	require.NoError(t, info.collectConfig())
	require.NoFileExists(t, filepath.Join(info.tmpDir, "config", "bad.conf.copy"))
	require.NoFileExists(t, filepath.Join(info.tmpDir, "config", "large.conf.copy"))
	require.NoFileExists(t, filepath.Join(info.tmpDir, "config", "datakit.conf.copy"))
	data, err = os.ReadFile(filepath.Join(info.tmpDir, "config", "cpu.conf.copy"))
	require.NoError(t, err)
	require.Contains(t, string(data), "******")
	require.NotContains(t, string(data), "sample")
	require.NotContains(t, string(data), "credential")
}

func TestBugreportInvalidMainConfig(t *testing.T) {
	oldDir, oldMain := datakit.ConfdDir, datakit.MainConfPath
	t.Cleanup(func() { datakit.ConfdDir, datakit.MainConfPath = oldDir, oldMain })
	datakit.ConfdDir = t.TempDir()
	datakit.MainConfPath = filepath.Join(datakit.ConfdDir, datakit.StrDefaultConfFile)
	for _, content := range []string{"enable_pprof = true\nenable_pprof = false", `enable_pprof = "wrong type"`} {
		require.NoError(t, os.WriteFile(datakit.MainConfPath, []byte(content), 0o600))
		info := &datakitInfo{tmpDir: t.TempDir()}
		require.NoError(t, info.collectConfig())
		require.NoFileExists(t, filepath.Join(info.tmpDir, "config", "datakit.conf.copy"))
	}
}

func TestBugreport_sensitiveKey(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected bool
	}{
		{
			name:     "contains substring",
			input:    "password123",
			expected: true,
		},
		{
			name:     "case insensitive",
			input:    "PASSWORD123",
			expected: true,
		},
		{
			name:     "does not contain",
			input:    "user123",
			expected: false,
		},
		{
			name:     "token key",
			input:    "token123",
			expected: true,
		},
		{
			name:     "secret key",
			input:    "OSS_ACCESS_KEY_SECRET",
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := sensitive.IsSensitiveKey(tt.input)
			if result != tt.expected {
				t.Errorf("IsSensitiveKey(%q) = %v, want %v", tt.input, result, tt.expected)
			}
		})
	}
}

func TestUploadBugReportViaDataway(t *testing.T) {
	t.Run("do not use dataway by default", func(t *testing.T) {
		if shouldUploadBugReportViaDataway(DebugOptions{}) {
			t.Fatalf("expected shouldUploadBugReportViaDataway to return false")
		}
	})

	t.Run("use dataway when dataway flag is set", func(t *testing.T) {
		if !shouldUploadBugReportViaDataway(DebugOptions{BugreportDatawayEnabled: true}) {
			t.Fatalf("expected shouldUploadBugReportViaDataway to return true")
		}
	})

	t.Run("oss wins over dataway", func(t *testing.T) {
		if shouldUploadBugReportViaDataway(DebugOptions{
			BugreportOSS:            "host:bucket:ak:sk",
			BugreportDatawayEnabled: true,
		}) {
			t.Fatalf("expected shouldUploadBugReportViaDataway to return false")
		}
	})

	t.Run("do not use oss by default", func(t *testing.T) {
		if shouldUploadBugReportViaOSS(DebugOptions{}) {
			t.Fatalf("expected shouldUploadBugReportViaOSS to return false")
		}
	})

	t.Run("use oss when oss flag is set", func(t *testing.T) {
		if !shouldUploadBugReportViaOSS(DebugOptions{BugreportOSS: "host:bucket:ak:sk"}) {
			t.Fatalf("expected shouldUploadBugReportViaOSS to return true")
		}
	})

	t.Run("use custom dataway URLs", func(t *testing.T) {
		urls := bugReportDatawayURLs(DebugOptions{
			BugreportDataway: " http://dataway-1 , http://dataway-2 ",
		})
		if len(urls) != 2 {
			t.Fatalf("expected 2 custom dataway URLs, got %d", len(urls))
		}
		if urls[0] != "http://dataway-1?token=bugreport-default" || urls[1] != "http://dataway-2?token=bugreport-default" {
			t.Fatalf("unexpected custom dataway URLs: %#v", urls)
		}
	})

	t.Run("keep existing custom dataway token", func(t *testing.T) {
		urls := bugReportDatawayURLs(DebugOptions{
			BugreportDataway: "http://dataway-1?token=tkn_custom",
		})
		if len(urls) != 1 {
			t.Fatalf("expected 1 custom dataway URL, got %d", len(urls))
		}
		if urls[0] != "http://dataway-1?token=tkn_custom" {
			t.Fatalf("unexpected custom dataway URL: %s", urls[0])
		}
	})

	const zipContent = "fake-zip-content"

	tmpFileName := ""
	if tmpFile, err := os.CreateTemp(t.TempDir(), "bugreport-*.zip"); err != nil {
		t.Fatalf("create temp zip file: %v", err)
	} else {
		tmpFileName = tmpFile.Name()
		defer func() {
			if err := os.RemoveAll(tmpFileName); err != nil {
				t.Errorf("remove temp zip file failed: %v", err)
			}
		}()
		if _, err := tmpFile.WriteString(zipContent); err != nil {
			t.Fatalf("write temp zip file: %v", err)
		}
		if err := tmpFile.Close(); err != nil {
			t.Fatalf("close temp zip file: %v", err)
		}
	}

	originalCfg := config.Cfg
	config.Cfg = config.DefaultConfig()
	defer func() {
		config.Cfg = originalCfg
	}()

	t.Run("dataway ok", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != datakit.BugReportUpload {
				t.Fatalf("unexpected upload path: %s", r.URL.Path)
			}

			if r.Header.Get("Host-Name") == "" {
				t.Fatalf("expected Host-Name header to be set")
			}

			if body, err := io.ReadAll(r.Body); err != nil {
				t.Fatalf("read request body: %v", err)
			} else {
				defer r.Body.Close()
				if string(body) != zipContent {
					t.Fatalf("unexpected request body: %q", string(body))
				}
			}

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"content":"https://example.com/bugreport.zip"}`))
		}))
		defer ts.Close()
		config.Cfg.Dataway.URLs = []string{ts.URL + "?token=tkn_11111111111111111111"}
		if err := config.Cfg.SetHostname(); err != nil {
			t.Fatalf("set hostname: %v", err)
		}

		if _, err := uploadBugReportViaDataway(tmpFileName, DebugOptions{}); err != nil {
			t.Fatalf("uploadBugReportViaDataway failed: %v", err)
		}
	})

	t.Run("custom dataway ok without config dataway", func(t *testing.T) {
		originalDatawayCfg := config.Cfg.Dataway
		defer func() {
			config.Cfg.Dataway = originalDatawayCfg
		}()

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != datakit.BugReportUpload {
				t.Fatalf("unexpected upload path: %s", r.URL.Path)
			}
			if got := r.URL.Query().Get("token"); got != defaultBugReportDatawayToken {
				t.Fatalf("unexpected token: %s", got)
			}

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"content":"2026-04-22/host-a/dkbr_xxx.zip"}`))
		}))
		defer ts.Close()

		config.Cfg.Dataway = nil
		if _, err := uploadBugReportViaDataway(tmpFileName, DebugOptions{
			BugreportDataway: ts.URL,
		}); err != nil {
			t.Fatalf("uploadBugReportViaDataway failed: %v", err)
		}
	})

	t.Run("use config dataway without token", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.URL.Query().Get("token"); got != defaultBugReportDatawayToken {
				t.Fatalf("unexpected token: %s", got)
			}

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"content":"2026-04-22/host-a/dkbr_xxx.zip"}`))
		}))
		defer ts.Close()

		config.Cfg.Dataway.URLs = []string{ts.URL}
		if err := config.Cfg.SetHostname(); err != nil {
			t.Fatalf("set hostname: %v", err)
		}

		if _, err := uploadBugReportViaDataway(tmpFileName, DebugOptions{}); err != nil {
			t.Fatalf("uploadBugReportViaDataway failed: %v", err)
		}
	})

	t.Run("dataway failed", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("upload failed on server"))
		}))
		defer ts.Close()

		config.Cfg.Dataway.URLs = []string{ts.URL + "?token=tkn_11111111111111111111"}
		if err := config.Cfg.SetHostname(); err != nil {
			t.Fatalf("set hostname: %v", err)
		}

		if _, err := uploadBugReportViaDataway(tmpFileName, DebugOptions{}); err == nil {
			t.Fatalf("expected uploadBugReportViaDataway to fail")
		} else if !strings.Contains(err.Error(), "all-retry-failed") {
			t.Fatalf("expected wrapped retry error, got: %v", err)
		}
	})

	t.Run("dataway not support bugreport", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte("<html>DataWay Endpoint</html>"))
		}))
		defer ts.Close()

		config.Cfg.Dataway.URLs = []string{ts.URL + "?token=tkn_11111111111111111111"}
		if err := config.Cfg.SetHostname(); err != nil {
			t.Fatalf("set hostname: %v", err)
		}

		if _, err := uploadBugReportViaDataway(tmpFileName, DebugOptions{}); err == nil {
			t.Fatalf("expected uploadBugReportViaDataway to fail")
		} else {
			if !strings.Contains(err.Error(), "dataway does not support uploading bugreport") {
				t.Fatalf("expected unsupported bugreport error, got: %v", err)
			}
			if strings.Contains(err.Error(), "DataWay Endpoint") {
				t.Fatalf("expected error not to contain response body, got: %v", err)
			}
		}
	})
}
