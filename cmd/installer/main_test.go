// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	T "testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/installer/installer"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	apmInstaller "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/apminject/installer"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

type offlineInstallService struct {
	service.Service
	status             service.Status
	statusErr          error
	statusErrAfterStop error
	stopErr            error
	stopCalls          int
	remainRunning      bool
	onStop             func() error
}

func (s *offlineInstallService) Status() (service.Status, error) {
	if s.stopCalls > 0 && s.statusErrAfterStop != nil {
		return s.status, s.statusErrAfterStop
	}
	return s.status, s.statusErr
}

func (s *offlineInstallService) Stop() error {
	s.stopCalls++
	if s.stopErr != nil {
		return s.stopErr
	}
	if s.onStop != nil {
		if err := s.onStop(); err != nil {
			return err
		}
	}
	if !s.remainRunning {
		s.status = service.StatusStopped
	}
	return nil
}

func setupOfflineInstall(t *T.T) string {
	t.Helper()
	artifacttest.Trust(t)
	dir := t.TempDir()
	oldArgs, oldDatakitDir, oldUpgraderDir := args, datakit.InstallDir, upgrader.InstallDir
	oldDir, oldWinDir, oldWin32Dir := oldInstallDir, oldInstallDirWin, oldInstallDirWin32
	oldSystems := append([]service.System(nil), service.AvailableSystems()...)
	service.ChooseSystem(&fixtureSystem{services: map[string]*fixtureService{}})
	t.Cleanup(func() {
		args, upgrader.InstallDir = oldArgs, oldUpgraderDir
		datakit.SetupWorkDir(oldDatakitDir)
		service.ChooseSystem(oldSystems...)
		oldInstallDir, oldInstallDirWin, oldInstallDirWin32 = oldDir, oldWinDir, oldWin32Dir
	})
	args = installer.DefaultInstallArgs()
	args.DataKitVersion = "2.18.0"
	args.FlagOffline = true
	args.FlagDKUpgrade = true
	datakit.SetupWorkDir(filepath.Join(dir, "安装目录 with spaces", "datakit"))
	upgrader.InstallDir = filepath.Join(dir, "dk_upgrader")
	oldInstallDir = filepath.Join(dir, "legacy")
	oldInstallDirWin, oldInstallDirWin32 = oldInstallDir, oldInstallDir
	return dir
}

func writeOfflineArchive(t *T.T, path, name, content string) string {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(content))}))
	_, err := tw.Write([]byte(content))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, gw.Close())
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
	identity, err := offlineArtifactIdentity(path)
	require.NoError(t, err)
	if identity.Kind == "" {
		return path
	}
	identity.Name = filepath.Base(path)
	// A few archive-parser tests use default args without an install fixture.
	if identity.Version == "" {
		identity.Version = "not-set"
	}
	artifacttest.SignFile(t, path, identity)
	return path
}

func TestPrepareOfflineInstallStopsBeforeExtract(t *T.T) {
	dir := setupOfflineInstall(t)
	args.FlagUpgraderEnabled = 1
	binary := filepath.Join(datakit.InstallDir, "datakit.exe")
	require.NoError(t, os.MkdirAll(datakit.InstallDir, 0o755))
	require.NoError(t, os.WriteFile(binary, []byte("old"), 0o644))
	args.FlagSrc = strings.Join([]string{
		writeOfflineArchive(t, filepath.Join(dir, "datakit-windows-amd64.tar.gz"), "datakit.exe", "new"),
		writeOfflineArchive(t, filepath.Join(dir, "dk_upgrader-windows-amd64.tar.gz"), "dk_upgrader.exe", "upgrader"),
		writeOfflineArchive(t, filepath.Join(dir, "data.tar.gz"), "data/data.txt", "resources"),
	}, ",")
	svc := &offlineInstallService{status: service.StatusRunning, onStop: func() error {
		data, err := os.ReadFile(binary)
		if err != nil {
			return err
		}
		if string(data) != "old" {
			return fmt.Errorf("running executable was replaced before stopping the service")
		}
		return nil
	}}
	require.NoError(t, prepareInstall(svc))
	assert.Equal(t, 1, svc.stopCalls)
	for path, want := range map[string]string{
		binary: "new",
		filepath.Join(upgrader.InstallDir, "dk_upgrader.exe"): "upgrader",
		filepath.Join(datakit.InstallDir, "data/data.txt"):    "resources",
	} {
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, want, string(data))
	}
}

func TestPrepareOfflineInstallWithoutRunningService(t *T.T) {
	for _, status := range []service.Status{service.StatusUnknown, service.StatusStopped} {
		t.Run(fmt.Sprint(status), func(t *T.T) {
			dir := setupOfflineInstall(t)
			args.FlagSrc = writeOfflineArchive(t, filepath.Join(dir, "datakit.tar.gz"), "datakit.exe", "new")
			svc := &offlineInstallService{status: status}
			if status == service.StatusUnknown {
				svc.statusErr = service.ErrNotInstalled
			}
			require.NoError(t, prepareInstall(svc))
			assert.Equal(t, 0, svc.stopCalls)
			data, err := os.ReadFile(filepath.Join(datakit.InstallDir, "datakit.exe"))
			require.NoError(t, err)
			assert.Equal(t, "new", string(data))
		})
	}
}

func TestPrepareOfflineInstallServiceFailure(t *T.T) {
	failure := errors.New("access denied")
	for _, tc := range []struct {
		name string
		svc  offlineInstallService
	}{
		{name: "status", svc: offlineInstallService{statusErr: failure}},
		{name: "stop", svc: offlineInstallService{status: service.StatusRunning, stopErr: failure}},
		{name: "after-stop", svc: offlineInstallService{status: service.StatusRunning, statusErrAfterStop: failure}},
		{name: "still-running", svc: offlineInstallService{status: service.StatusRunning, remainRunning: true}},
		{name: "unknown", svc: offlineInstallService{status: service.StatusUnknown}},
	} {
		t.Run(tc.name, func(t *T.T) {
			dir := setupOfflineInstall(t)
			args.FlagSrc = writeOfflineArchive(t, filepath.Join(dir, "datakit.tar.gz"), "datakit.exe", "new")
			err := prepareInstall(&tc.svc)
			require.Error(t, err)
			if tc.name != "unknown" && tc.name != "still-running" {
				assert.ErrorIs(t, err, failure)
			}
			_, err = os.Stat(filepath.Join(datakit.InstallDir, "datakit.exe"))
			assert.True(t, os.IsNotExist(err), "service failure must prevent extraction")
		})
	}
}

func TestStopServiceOnlineFailure(t *T.T) {
	setupOfflineInstall(t)
	args.FlagOffline = false
	failure := errors.New("access denied")
	assert.ErrorIs(t, args.StopService(&offlineInstallService{statusErr: failure}), failure)
	assert.ErrorIs(t, args.StopService(&offlineInstallService{status: service.StatusRunning, stopErr: failure}), failure)
}

func TestPrepareOfflineInstallPackageFailure(t *T.T) {
	for _, name := range []string{"missing", "corrupt", "jar", "empty"} {
		t.Run(name, func(t *T.T) {
			dir := setupOfflineInstall(t)
			bad := filepath.Join(dir, "bad.tar.gz")
			switch name {
			case "corrupt":
				require.NoError(t, os.WriteFile(bad, []byte("invalid archive"), 0o644))
			case "jar":
				bad = filepath.Join(dir, "dd-java-agent.jar")
			}
			later := writeOfflineArchive(t, filepath.Join(dir, "data.tar.gz"), "data/data.txt", "resources")
			args.FlagSrc = bad + "," + later
			if name == "empty" {
				args.FlagSrc = ""
			}
			err := prepareInstall(&offlineInstallService{status: service.StatusStopped})
			require.Error(t, err)
			_, err = os.Stat(filepath.Join(datakit.InstallDir, "data/data.txt"))
			assert.True(t, os.IsNotExist(err), "package failure must prevent processing later packages")
		})
	}
}

func Test_trimFileName(t *T.T) {
	t.Run(`basic`, func(t *T.T) {
		src := " ./abc.1,  ./def.1   "
		arr := strings.Split(src, ",")

		assert.Equal(t, `abc.1`, trimFileName(arr[0], "./"))
		assert.Equal(t, `def.1`, trimFileName(arr[1], "./"))

		src = ` .\abc.1,  .\def.1   `
		arr = strings.Split(src, ",")

		assert.Equal(t, `abc.1`, trimFileName(arr[0], `.\`))
		assert.Equal(t, `def.1`, trimFileName(arr[1], `.\`))

		// absolute paths must be left untouched: the old implementation trimmed
		// a *cutset*, so it also ate the leading "/" and the offline install
		// could not open its packages any more
		assert.Equal(t, `/tmp/x/.dk_upgrader-linux-amd64.tar.gz`,
			trimFileName(`/tmp/x/.dk_upgrader-linux-amd64.tar.gz`, "./"))
		assert.Equal(t, `C:\Users\Li\AppData\Local\Temp\Temp_dk_installer_files_x\.dk_upgrader-windows-amd64-1.93.0.tar.gz`,
			trimFileName(`C:\Users\Li\AppData\Local\Temp\Temp_dk_installer_files_x\.dk_upgrader-windows-amd64-1.93.0.tar.gz`, `.\`))
	})
}

func TestCheckIsVersion(t *T.T) {
	r := gin.New()
	r.GET("/v1/ping", func(c *gin.Context) {
		c.Data(200, "", []byte(`{ "content":{ "version": "1.2.3", "uptime": "30m", "host": "wtf" }}`))
	})

	_ = r

	ts := httptest.NewServer(r)
	time.Sleep(time.Second)
	defer ts.Close()

	cases := []struct {
		ver  string
		fail bool
	}{
		{
			ver: "1.2.3",
		},
		{
			ver:  "1.2.4",
			fail: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.ver, func(t *T.T) {
			err := checkIsNewVersion(ts.URL, tc.ver)
			if tc.fail {
				assert.Error(t, err)
				t.Logf("expect err: %s", err)

				return
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestExtractUnsignedJavaLibrary(t *T.T) {
	dir := setupOfflineInstall(t)
	src := filepath.Join(dir, "dd-java-agent.jar")
	dst := filepath.Join(datakit.InstallDir, "apm_inject", "lib", "java", "dd-java-agent.jar")
	require.NoError(t, os.MkdirAll(filepath.Dir(dst), 0o755))
	require.NoError(t, os.WriteFile(dst, []byte("old"), 0o644))
	require.NoError(t, os.WriteFile(src, []byte("new"), 0o644))
	require.NoError(t, extractOfflineFile(src))
	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	require.Equal(t, "new", string(data))
	info, err := os.Stat(dst)
	require.NoError(t, err)
	if runtime.GOOS != datakit.OSWindows {
		require.Equal(t, os.FileMode(0o644), info.Mode().Perm())
	}
}

func TestInstallTemplateDoesNotInstallCompletion(t *T.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "templates", "install.template.sh"))
	assert.NoError(t, err)

	script := string(data)
	assert.NotContains(t, script, "datakit tool --setup-completer-script")
	assert.NotContains(t, script, "datakit tool --completer-script")
	assert.NotContains(t, script, "datakit completion")
}

func TestEnsureDatakitCLIExecutable(t *T.T) {
	if runtime.GOOS == datakit.OSWindows {
		t.Skip("Windows does not use unix executable bits")
	}

	origInstallDir := datakit.InstallDir
	t.Cleanup(func() {
		datakit.SetupWorkDir(origInstallDir)
	})

	dir := t.TempDir()
	datakit.SetupWorkDir(dir)

	binaryPath := datakit.DatakitBinaryPath()
	require.NoError(t, os.WriteFile(binaryPath, []byte("datakit"), 0o750))
	require.NoError(t, os.Chmod(dir, 0o750))

	require.NoError(t, ensureDatakitCLIExecutable())

	dirInfo, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), dirInfo.Mode().Perm())

	binInfo, err := os.Stat(binaryPath)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), binInfo.Mode().Perm())
}

// TestOfflineExtractDestDir: the offline one-liner hands the packages over as
// absolute paths from a temp dir, with a leading dot in the file name
// (C:\Users\Li\AppData\Local\Temp\Temp_dk_installer_files_xxx\.dk_upgrader-windows-amd64-1.93.0.tar.gz).
// The upgrader package must still land in the upgrader install dir, otherwise
// its service cannot be installed ("The system cannot find the file specified").
func TestOfflineExtractDestDir(t *T.T) {
	upgraderDir := upgrader.InstallDir
	datakitDir := datakit.InstallDir
	injectDir := filepath.Join(datakit.InstallDir,
		apmInstaller.DirInject, apmInstaller.DirInjectSubInject)

	cases := map[string]string{
		// the customer's offline install command
		`C:\Users\Li\AppData\Local\Temp\Temp_dk_installer_files_20260918013158_8742\.dk_upgrader-windows-amd64-1.93.0.tar.gz`: upgraderDir,
		`C:\Users\Li\AppData\Local\Temp\Temp_dk_installer_files_20260918013158_8742\.datakit-windows-amd64-1.93.0.tar.gz`:     datakitDir,
		`C:\Users\Li\AppData\Local\Temp\Temp_dk_installer_files_20260918013158_8742\.data.tar.gz`:                             datakitDir,

		// relative forms used by the docs
		`./dk_upgrader-linux-amd64.tar.gz`:              upgraderDir,
		`.\dk_upgrader-windows-amd64.tar.gz`:            upgraderDir,
		`./.dk_upgrader-linux-amd64.tar.gz`:             upgraderDir,
		`dk_upgrader-linux-amd64.tar.gz`:                upgraderDir,
		`./datakit-linux-amd64.tar.gz`:                  datakitDir,
		`./.data.tar.gz`:                                datakitDir,
		`./datakit-apm-inject-linux-amd64.tar.gz`:       injectDir,
		`/tmp/x/.datakit-apm-inject-linux-amd64.tar.gz`: injectDir,
	}

	for in, want := range cases {
		assert.Equalf(t, want, offlineExtractDestDir(in), "offlineExtractDestDir(%q)", in)
	}
}
