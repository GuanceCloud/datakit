// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package upgrader

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
	"go.uber.org/atomic"
)

func TestUpgradeCITestingVersions(t *testing.T) {
	artifacttest.Trust(t)
	for _, tc := range []struct {
		current, target, wantError string
	}{
		{current: "2.18.0-testing_testing", target: "2.19.0-testing_testing"},
		{current: "2.18.0-testing_testing-z", target: "2.18.0-testing_testing-a"},
		{current: "2.18.0-testing_testing", target: "2.18.0"},
		{current: "2.17.0", target: "2.18.0-testing_testing"},
		{current: "2.18.0-testing_testing", target: "2.17.0-testing_testing", wantError: "downgrade"},
		{current: "2.18.0", target: "2.18.0-testing_testing", wantError: "downgrade"},
		{current: "local", target: "2.18.0-testing_testing", wantError: "cannot compare"},
	} {
		t.Run(tc.current+" to "+tc.target, func(t *testing.T) {
			svc := &commandService{installed: true, running: true}
			useCommandService(t, svc)
			extension := ".sh"
			if runtime.GOOS == "windows" {
				extension = ".ps1"
			}
			server := httptest.NewServer(signedUpgradeHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/ping":
					_ = json.NewEncoder(w).Encode(map[string]any{"content": map[string]string{"version": tc.current, "commit": "current"}})
				case "/datakit-v2/version":
					_ = json.NewEncoder(w).Encode(map[string]string{"version": tc.target, "commit": "new"})
				case "/datakit-v2/install-" + tc.target + extension:
					_, _ = w.Write([]byte("exit 0\n"))
				default:
					http.NotFound(w, r)
				}
			})))
			defer server.Close()
			u := &upgraderImpl{upgradeStatus: atomic.NewInt32(0), c: &MainConfig{
				DatakitAPIListen: server.Listener.Addr().String(), InstallerBaseURL: server.URL, InstallDir: t.TempDir(),
			}}
			err := u.upgrade()
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
			require.True(t, svc.running)
		})
	}
}

func TestUpgradeRejectsUntrustedReleaseBeforeStoppingService(t *testing.T) {
	artifacttest.Trust(t)
	for _, scenario := range []string{"downgrade", "missing signature", "invalid script signature"} {
		t.Run(scenario, func(t *testing.T) {
			svc := &commandService{installed: true, running: true}
			useCommandService(t, svc)
			version := "2.19.0"
			if scenario == "downgrade" {
				version = "2.17.0"
			}
			handler := signedUpgradeHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/ping" {
					_, _ = w.Write([]byte(`{"content":{"version":"2.18.0","commit":"current"}}`))
					return
				}
				if r.URL.Path == "/datakit-v2/version" {
					_, _ = w.Write([]byte(`{"version":"` + version + `","commit":"new"}`))
					return
				}
				_, _ = w.Write([]byte("exit 0\n"))
			}))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if scenario == "missing signature" && strings.HasSuffix(r.URL.Path, artifact.SignatureSuffix) {
					http.NotFound(w, r)
					return
				}
				if scenario == "invalid script signature" && strings.Contains(r.URL.Path, "/install-") && strings.HasSuffix(r.URL.Path, artifact.SignatureSuffix) {
					_, _ = w.Write([]byte("invalid"))
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer server.Close()
			u := &upgraderImpl{upgradeStatus: atomic.NewInt32(0), c: &MainConfig{
				DatakitAPIListen: server.Listener.Addr().String(), InstallerBaseURL: server.URL, InstallDir: t.TempDir(),
			}}
			err := u.upgrade()
			require.Error(t, err)
			if scenario == "downgrade" {
				require.ErrorContains(t, err, "downgrade")
			}
			require.True(t, svc.running, "untrusted artifacts must not stop the installed service")
		})
	}
}

func TestUpgradeRejectsLegacyScriptWithMirrorQuery(t *testing.T) {
	artifacttest.Trust(t)
	svc := &commandService{installed: true, running: true, stopErr: errors.New("unexpected service stop")}
	useCommandService(t, svc)
	server := httptest.NewServer(signedUpgradeHandler(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("exit 0\n"))
	})))
	defer server.Close()

	u := &upgraderImpl{upgradeStatus: atomic.NewInt32(0), c: &MainConfig{
		InstallerBaseURL: server.URL + "?token=fixture-mirror-token", InstallDir: t.TempDir(),
	}}
	err := u.upgrade(withVersion("2.19.1"), withForce(true))
	require.ErrorContains(t, err, "use a mirror URL without a query")
	require.NotContains(t, err.Error(), "fixture-mirror-token")
	require.True(t, svc.running)
}
