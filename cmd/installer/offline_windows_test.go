// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	T "testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func TestPrepareOfflineInstallWindowsFileLock(t *T.T) {
	dir := setupOfflineInstall(t)
	binary := filepath.Join(datakit.InstallDir, "datakit.exe")
	require.NoError(t, os.MkdirAll(datakit.InstallDir, 0o755))
	require.NoError(t, os.WriteFile(binary, []byte("old"), 0o644))
	args.FlagSrc = writeOfflineArchive(t, filepath.Join(dir, "datakit.tar.gz"), "datakit.exe", "new")

	path, err := windows.UTF16PtrFromString(binary)
	require.NoError(t, err)
	// Deny write/delete sharing, as with the running executable in the incident.
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	require.NoError(t, err)
	locked := true
	t.Cleanup(func() {
		if locked {
			assert.NoError(t, windows.CloseHandle(handle))
		}
	})
	err = extractOfflineFile(args.FlagSrc)
	require.Error(t, err)
	assert.True(t, errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED),
		"replacing a file without delete sharing must fail: %v", err)
	old, err := os.ReadFile(binary)
	require.NoError(t, err)
	assert.Equal(t, "old", string(old), "failed replacement must preserve the original executable")

	svc := &offlineInstallService{status: service.StatusRunning, onStop: func() error {
		err := windows.CloseHandle(handle)
		if err == nil {
			locked = false
		}
		return err
	}}
	require.NoError(t, prepareInstall(svc))
	assert.Equal(t, 1, svc.stopCalls)
	data, err := os.ReadFile(binary)
	require.NoError(t, err)
	assert.Equal(t, "new", string(data))
}

type forbiddenServiceSystem struct {
	service.System
}

func (*forbiddenServiceSystem) Detect() bool { return true }
func (*forbiddenServiceSystem) New(service.Interface, *service.Config) (service.Service, error) {
	return nil, fmt.Errorf("download-only must not access the service manager")
}

func TestWindowsInstallerMainHelper(t *T.T) {
	if os.Getenv("DK_INSTALLER_MAIN_TEST") != "1" {
		t.Skip("installer subprocess helper")
	}
	if failureStage := os.Getenv("DK_INSTALLER_FAILURE_TEST"); failureStage != "" {
		root := os.Getenv("DK_INSTALLER_ROOT_TEST")
		require.NotEmpty(t, root)
		datakit.SetupWorkDir(filepath.Join(root, "datakit"))
		upgrader.InstallDir = filepath.Join(root, "dk_upgrader")
		upgrader.MainConfigFile = filepath.Join(upgrader.InstallDir, "main.conf")
		oldInstallDir = filepath.Join(root, "legacy-none")
		oldInstallDirWin, oldInstallDirWin32 = oldInstallDir, oldInstallDir
		config.Cfg = config.DefaultConfig()
		failure := errors.New("injected installer service failure")
		dk := &fixtureService{}
		if failureStage == "install" {
			dk.installErr = failure
		} else {
			dk.startErr = failure
		}
		service.ChooseSystem(&fixtureSystem{services: map[string]*fixtureService{"datakit": dk}})
	} else {
		service.ChooseSystem(&forbiddenServiceSystem{})
	}
	artifact.TrustedPublicKeys = os.Getenv("DK_TEST_ARTIFACT_PUBLIC_KEYS")
	main()
}

func TestWindowsInstallerServiceFailureExit(t *T.T) {
	for _, stage := range []string{"install", "start"} {
		t.Run(stage, func(t *T.T) {
			dir := t.TempDir()
			packages := []string{
				writeOfflineArchive(t, filepath.Join(dir, "datakit.tar.gz"), "datakit.exe", "fixture"),
				writeOfflineArchive(t, filepath.Join(dir, "dk_upgrader.tar.gz"), "dk_upgrader.exe", "fixture"),
				writeOfflineArchive(t, filepath.Join(dir, "data.tar.gz"), "data/resource.txt", "fixture"),
			}
			executable, err := os.Executable()
			require.NoError(t, err)
			cmd := exec.Command(executable, "-test.run=TestWindowsInstallerMainHelper", "--offline",
				"--srcs="+strings.Join(packages, ","), "--dataway=http://127.0.0.1:1?token=tkn_00000000000000000000000000000000",
				"--install-log="+filepath.Join(dir, "install.log"))
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "DK_TEST_ARTIFACT_PUBLIC_KEYS="+artifacttest.PublicKey(t), "DK_INSTALLER_MAIN_TEST=1", "DK_INSTALLER_FAILURE_TEST="+stage,
				"DK_INSTALLER_ROOT_TEST="+dir)
			out, err := cmd.CombinedOutput()
			require.Error(t, err)
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			assert.Equal(t, 1, exitErr.ExitCode())
			assert.Contains(t, string(out), "injected installer service failure")
			assert.NotContains(t, string(out), "Install OK")
		})
	}
}

func TestWindowsDownloadOnlyProcess(t *T.T) {
	for _, missingUpgrader := range []bool{false, true} {
		t.Run(fmt.Sprint(missingUpgrader), func(t *T.T) {
			server := httptest.NewServer(artifacttest.SignedHandler(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if missingUpgrader && strings.Contains(r.URL.Path, "dk_upgrader-") {
					http.NotFound(w, r)
					return
				}
				_, err := w.Write([]byte("download fixture"))
				assert.NoError(t, err)
			}), func(name string, _ []byte) artifact.Identity {
				identity := artifact.Identity{Kind: "datakit", Version: DataKitVersion, OS: runtime.GOOS, Arch: runtime.GOARCH}
				if strings.HasPrefix(name, "dk_upgrader") {
					identity.Kind = "upgrader"
				}
				if name == "data.tar.gz" {
					return artifact.Identity{}
				}
				return identity
			}))
			defer server.Close()
			executable, err := os.Executable()
			require.NoError(t, err)
			workdir := t.TempDir()
			cmd := exec.Command(executable, "-test.run=TestWindowsInstallerMainHelper", "--download-only",
				"--installer_base_url="+server.URL, "--install-log="+filepath.Join(workdir, "install.log"))
			cmd.Dir = workdir
			cmd.Env = append(os.Environ(), "DK_TEST_ARTIFACT_PUBLIC_KEYS="+artifacttest.PublicKey(t), "DK_INSTALLER_MAIN_TEST=1")
			out, err := cmd.CombinedOutput()
			if missingUpgrader {
				require.Error(t, err, "missing required package must produce a failing process exit code")
			} else {
				require.NoError(t, err, "%s", out)
			}
			assert.NotContains(t, string(out), "must not access the service manager")
			assert.NotContains(t, string(out), "Install OK")
			if !missingUpgrader {
				files, err := filepath.Glob(filepath.Join(workdir, "*.tar.gz"))
				require.NoError(t, err)
				assert.Len(t, files, 3)
			}
		})
	}
}

func TestWindowsOfflineMissingBinaryCannotUseOldBinary(t *T.T) {
	for _, missing := range []string{"datakit", "dk_upgrader"} {
		t.Run(missing, func(t *T.T) {
			dir, registry := setupLifecycleInstall(t)
			args.FlagDKUpgrade = false
			packages := lifecyclePackages(t, dir, 1)
			args.FlagSrc = strings.Join(packages, ",")
			svc, err := args.SetupService()
			require.NoError(t, err)
			require.NoError(t, prepareInstall(svc))
			require.NoError(t, configureDatakitService(svc))
			require.NoError(t, args.SetupUpgraderService())
			index := 0
			if missing == "dk_upgrader" {
				index = 1
			}
			writeOfflineArchive(t, packages[index], "readme.txt", "no executable")
			require.ErrorContains(t, prepareInstall(svc), missing+".exe")
			for _, s := range registry.services {
				assert.True(t, s.running, "reject incomplete package before stopping either service")
			}
		})
	}
}
