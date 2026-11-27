// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package installer

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
	dl "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/downloader"
)

func downloadTestArchive(t *testing.T, name, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}))
	_, err := tw.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gw.Close())
	return buf.Bytes()
}

func TestDownloadFilesInvalidProxy(t *testing.T) {
	old := dl.CurDownloading
	t.Cleanup(func() { dl.CurDownloading = old })
	args := &InstallerArgs{Proxy: "http://fixture-user:fixture-value@localhost:invalid"}
	require.EqualError(t, args.DownloadFiles(t.TempDir()), "invalid HTTP proxy configuration")
}

func TestDownloadFilesUpgrader(t *testing.T) {
	artifacttest.Trust(t)
	const version = "2.16.1"
	platform := runtime.GOOS + "-" + runtime.GOARCH
	versionedPath := "/datakit/dk_upgrader-" + platform + "-" + version + ".tar.gz"
	legacyPath := "/datakit/dk_upgrader-" + platform + ".tar.gz"
	datakitArchive := downloadTestArchive(t, "datakit", "datakit")
	dataArchive := downloadTestArchive(t, "data/resource.txt", "resources")
	versionedArchive := downloadTestArchive(t, "dk_upgrader", "versioned upgrader")
	legacyArchive := downloadTestArchive(t, "dk_upgrader", "legacy upgrader")

	for _, tc := range []struct {
		name            string
		versionedStatus int
		legacyStatus    int
		wantPaths       []string
		wantContent     string
		wantError       string
		corrupt         bool
	}{
		{
			name: "versioned-only", versionedStatus: http.StatusOK, legacyStatus: http.StatusNotFound,
			wantPaths: []string{versionedPath}, wantContent: "versioned upgrader",
		},
		{
			name: "legacy-only", versionedStatus: http.StatusNotFound, legacyStatus: http.StatusOK,
			wantPaths: []string{versionedPath, legacyPath}, wantContent: "legacy upgrader",
		},
		{
			name: "prefer-versioned", versionedStatus: http.StatusOK, legacyStatus: http.StatusOK,
			wantPaths: []string{versionedPath}, wantContent: "versioned upgrader",
		},
		{
			name: "both-missing", versionedStatus: http.StatusNotFound, legacyStatus: http.StatusNotFound,
			wantPaths: []string{versionedPath, legacyPath}, wantError: "HTTP 404",
		},
		{
			name: "forbidden", versionedStatus: http.StatusForbidden, legacyStatus: http.StatusOK,
			wantPaths: []string{versionedPath}, wantError: "HTTP 403",
		},
		{
			name: "server-error", versionedStatus: http.StatusInternalServerError, legacyStatus: http.StatusOK,
			wantPaths: []string{versionedPath}, wantError: "HTTP 500",
		},
		{
			name: "fallback-error", versionedStatus: http.StatusNotFound, legacyStatus: http.StatusInternalServerError,
			wantPaths: []string{versionedPath, legacyPath}, wantError: "HTTP 500",
		},
		{
			name: "corrupt-versioned", versionedStatus: http.StatusOK, legacyStatus: http.StatusOK, corrupt: true,
			wantPaths: []string{versionedPath}, wantError: "gzip.NewReader",
		},
	} {
		for _, downloadOnly := range []bool{false, true} {
			if downloadOnly && tc.corrupt {
				continue // Download-only does not extract or validate the archive.
			}
			t.Run(fmt.Sprintf("%s/download-only=%t", tc.name, downloadOnly), func(t *testing.T) {
				dir := t.TempDir()
				t.Chdir(dir)
				oldDir, oldDownloading := upgrader.InstallDir, dl.CurDownloading
				upgrader.InstallDir = filepath.Join(dir, "upgrader")
				t.Cleanup(func() {
					upgrader.InstallDir, dl.CurDownloading = oldDir, oldDownloading
				})

				var mu sync.Mutex
				var paths []string
				handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					assert.Equal(t, "fixture-download-token", r.URL.Query().Get("token"))
					var body []byte
					status := http.StatusOK
					switch r.URL.Path {
					case "/datakit/datakit-" + platform + "-" + version + ".tar.gz":
						body = datakitArchive
					case "/datakit/data.tar.gz":
						body = dataArchive
					case versionedPath:
						status, body = tc.versionedStatus, versionedArchive
						if tc.corrupt {
							body = []byte("invalid gzip archive")
						}
					case legacyPath:
						status, body = tc.legacyStatus, legacyArchive
					default:
						assert.False(t, downloadOnly, "download-only must not fetch install-time resources")
						status = http.StatusNotFound
					}
					if strings.HasPrefix(r.URL.Path, "/datakit/dk_upgrader-") &&
						(r.Header.Get("X-Test-Artifact-Metadata") == "" || status != http.StatusOK) {
						mu.Lock()
						paths = append(paths, r.URL.Path)
						mu.Unlock()
					}
					if status != http.StatusOK {
						http.Error(w, http.StatusText(status), status)
						return
					}
					_, err := w.Write(body)
					assert.NoError(t, err)
				})
				server := httptest.NewServer(artifacttest.SignedHandler(t, handler, func(name string, _ []byte) artifact.Identity {
					identity := artifact.Identity{Kind: "datakit", Version: version, OS: runtime.GOOS, Arch: runtime.GOARCH}
					if strings.HasPrefix(name, "dk_upgrader") {
						identity.Kind = "upgrader"
					}
					if name == "data.tar.gz" {
						return artifact.Identity{}
					}
					return identity
				}))
				defer server.Close()

				args := DefaultInstallArgs()
				args.DistBaseURL = server.URL + "/datakit?token=fixture-download-token"
				args.DataKitVersion = version
				args.FlagDownloadOnly = downloadOnly
				require.NoError(t, args.UpdateDownloadURLs())
				// Optional APM resources are outside this fixture and must not touch the host.
				args.DistDatakitAPMInjectURL = ""
				if downloadOnly {
					args.DistDatakitAPMInjectURL = server.URL + "/unexpected-install-time-resource"
				}
				to := filepath.Join(dir, "datakit")
				if downloadOnly {
					to = ""
				}
				err := args.DownloadFiles(to)
				mu.Lock()
				assert.Equal(t, tc.wantPaths, paths)
				mu.Unlock()
				if tc.wantError != "" {
					require.ErrorContains(t, err, tc.wantError)
					require.NotContains(t, err.Error(), "fixture-download-token")
					return
				}
				require.NoError(t, err)
				if downloadOnly {
					for _, suffix := range []string{artifact.ManifestSuffix, artifact.SignatureSuffix} {
						_, err := os.Stat(filepath.Join(dir, "data.tar.gz"+suffix))
						require.True(t, os.IsNotExist(err))
					}
					require.FileExists(t, filepath.Join(dir, "data.tar.gz"))
					name := filepath.Base(tc.wantPaths[len(tc.wantPaths)-1])
					got, err := os.ReadFile(filepath.Join(dir, name))
					require.NoError(t, err)
					want := versionedArchive
					if tc.wantContent == "legacy upgrader" {
						want = legacyArchive
					}
					assert.Equal(t, want, got)
				} else {
					got, err := os.ReadFile(filepath.Join(upgrader.InstallDir, "dk_upgrader"))
					require.NoError(t, err)
					assert.Equal(t, tc.wantContent, string(got))
				}
			})
		}
	}
}

func TestDownloadFilesRejectsUntrustedTLS(t *testing.T) {
	artifacttest.Trust(t)
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	args := DefaultInstallArgs()
	args.DistBaseURL, args.DataKitVersion = server.URL, "2.18.0"
	require.NoError(t, args.UpdateDownloadURLs())
	err := args.DownloadFiles(t.TempDir())
	require.ErrorContains(t, err, "certificate signed by unknown authority")
}

func TestDownloadFilesVerifiesAllRequiredPackagesBeforeReplacing(t *testing.T) {
	artifacttest.Trust(t)
	args := DefaultInstallArgs()
	args.DataKitVersion, args.FlagDKUpgrade, args.FlagUpgraderEnabled = "2.18.0", true, 1
	dkPayload := downloadTestArchive(t, "datakit", "new")
	upgraderPayload := downloadTestArchive(t, "dk_upgrader", "new upgrader")
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload := dkPayload
		if strings.Contains(r.URL.Path, "dk_upgrader-") {
			payload = upgraderPayload
			if r.Header.Get("X-Test-Artifact-Metadata") == "" {
				payload = []byte("replaced upgrader package")
			}
		}
		_, _ = w.Write(payload)
	})
	server := httptest.NewServer(artifacttest.SignedHandler(t, handler, func(name string, _ []byte) artifact.Identity {
		if strings.HasPrefix(name, "dk_upgrader-") {
			return args.ArtifactIdentity("upgrader")
		}
		return args.ArtifactIdentity("datakit")
	}))
	defer server.Close()
	args.DistBaseURL = server.URL
	require.NoError(t, args.UpdateDownloadURLs())
	dir := t.TempDir()
	installed := filepath.Join(dir, "datakit")
	require.NoError(t, os.WriteFile(installed, []byte("old"), 0o755))
	require.Error(t, args.DownloadFiles(dir))
	content, err := os.ReadFile(installed)
	require.NoError(t, err)
	require.Equal(t, "old", string(content))
}
