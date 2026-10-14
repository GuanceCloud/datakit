// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	T "testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
)

func TestInstallerInstallAfterRepeatedUninstall(t *T.T) {
	for _, offline := range []bool{false, true} {
		for _, removeFiles := range []bool{false, true} {
			t.Run(fmt.Sprintf("offline=%t/removeFiles=%t", offline, removeFiles), func(t *T.T) {
				dir, registry := setupLifecycleInstall(t)
				args.FlagOffline, args.FlagDKUpgrade = offline, false
				args.FlagSrc = strings.Join(lifecyclePackages(t, dir, 1), ",")
				if !offline {
					srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
					defer srv.Close()
					args.DistDatakitURL = srv.URL + "/.datakit.tar.gz"
					args.DistDkUpgraderURL = srv.URL + "/.dk_upgrader.tar.gz"
					args.DistDataURL = srv.URL + "/.data.tar.gz"
				}
				svc, err := args.SetupService()
				require.NoError(t, err)
				registry.services["datakit"].onStart = lockFixtureExecutable
				registry.services[upgrader.ServiceName] = &fixtureService{onStart: lockFixtureExecutable}
				t.Cleanup(func() {
					for _, s := range registry.services {
						assert.NoError(t, s.Stop())
					}
				})
				require.NoError(t, prepareInstall(svc))
				require.NoError(t, configureDatakitService(svc))
				require.NoError(t, args.SetupUpgraderService())
				custom := filepath.Join(datakit.ConfdDir, "audit-custom.conf")
				require.NoError(t, os.WriteFile(custom, []byte("# retain custom configuration\n"), 0o644))
				for round := 2; round <= 4; round++ {
					for _, s := range registry.services {
						require.NoError(t, dkservice.DefaultLifecycle().Uninstall(s))
						require.NoError(t, dkservice.DefaultLifecycle().Uninstall(s), "repeated uninstall")
						_, err := s.Status()
						require.ErrorIs(t, err, service.ErrNotInstalled)
						assert.FileExists(t, s.config.Executable, "service uninstall retains installed files")
					}
					if removeFiles {
						// Both paths belong to setupLifecycleInstall's temporary directory.
						require.NoError(t, os.RemoveAll(datakit.InstallDir))
						require.NoError(t, os.RemoveAll(upgrader.InstallDir))
						datakit.InitDirs()
					}
					lifecyclePackages(t, dir, round)
					require.NoError(t, prepareInstall(svc), "install after uninstall, round %d", round)
					require.NoError(t, configureDatakitService(svc))
					require.NoError(t, args.SetupUpgraderService())
					for _, s := range registry.services {
						status, err := s.Status()
						require.NoError(t, err)
						assert.Equal(t, service.StatusRunning, status)
						assert.Equal(t, round, s.installs)
						data, err := os.ReadFile(s.config.Executable)
						require.NoError(t, err)
						assert.Equal(t, fmt.Sprint(round), string(data))
					}
					if removeFiles {
						assert.NoFileExists(t, custom)
					} else {
						data, err := os.ReadFile(custom)
						require.NoError(t, err)
						assert.Equal(t, "# retain custom configuration\n", string(data))
					}
					t.Logf("uninstall/install cycle %d passed (removeFiles=%t)", round-1, removeFiles)
				}
			})
		}
	}
}
