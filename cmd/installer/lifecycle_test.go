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
	"path/filepath"
	"runtime"
	"strings"
	T "testing"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
)

// The same registry and install directory survive every reinstall in a test.
// Deletion takes longer on later rounds, as when SCM still holds service handles.
type fixtureSystem struct {
	services map[string]*fixtureService
}

func TestInstallerRepeatedUpgrade(t *T.T) {
	for _, offline := range []bool{false, true} {
		for _, upgradeManager := range []bool{false, true} {
			t.Run(fmt.Sprintf("offline=%t/upgradeManager=%t", offline, upgradeManager), func(t *T.T) {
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
				config.Cfg.GlobalHostTags = map[string]string{"custom": "preserved"}
				require.NoError(t, config.Cfg.InitCfg(datakit.MainConfPath))
				args.FlagDKUpgrade = true
				if upgradeManager {
					args.FlagUpgraderEnabled = 1
				}
				for round := 2; round <= 4; round++ {
					lifecyclePackages(t, dir, round)
					require.NoError(t, prepareInstall(svc), "upgrade round %d", round)
					require.NoError(t, configureDatakitService(svc))
					require.NoError(t, args.SetupUpgraderService())
					assert.Equal(t, "preserved", config.Cfg.GlobalHostTags["custom"])
					for name, s := range registry.services {
						want := round
						if name == upgrader.ServiceName && !upgradeManager {
							want = 1
							assert.Equal(t, 1, s.installs)
						}
						data, err := os.ReadFile(s.config.Executable)
						require.NoError(t, err)
						assert.Equal(t, fmt.Sprint(want), string(data))
						assert.True(t, s.running)
					}
				}
			})
		}
	}
}

func TestInstallerFailureAndRetry(t *T.T) {
	for _, stage := range []string{"stop-upgrader", "stop-datakit", "install-datakit", "start-datakit", "start-upgrader"} {
		t.Run(stage, func(t *T.T) {
			dir, registry := setupLifecycleInstall(t)
			args.FlagDKUpgrade = false
			args.FlagSrc = strings.Join(lifecyclePackages(t, dir, 1), ",")
			svc, err := args.SetupService()
			require.NoError(t, err)
			require.NoError(t, prepareInstall(svc))
			require.NoError(t, configureDatakitService(svc))
			require.NoError(t, args.SetupUpgraderService())
			dk, up := registry.services["datakit"], registry.services[upgrader.ServiceName]
			failure := errors.New("injected access denied")
			lifecyclePackages(t, dir, 2)
			switch stage {
			case "stop-upgrader":
				up.stopErr = failure
			case "stop-datakit":
				dk.stopErr = failure
			case "install-datakit":
				dk.installErr = failure
			case "start-datakit":
				dk.startErr = failure
			case "start-upgrader":
				up.startErr = failure
			}
			err = prepareInstall(svc)
			if err == nil {
				err = configureDatakitService(svc)
			}
			if err == nil {
				err = args.SetupUpgraderService()
			}
			require.ErrorIs(t, err, failure)
			dk.stopErr, up.stopErr, dk.installErr, dk.startErr, up.startErr = nil, nil, nil, nil, nil
			require.NoError(t, prepareInstall(svc), "retry preparation")
			require.NoError(t, configureDatakitService(svc), "retry registration/start")
			require.NoError(t, args.SetupUpgraderService(), "retry upgrader")
			assert.True(t, dk.running)
			assert.True(t, up.running)
		})
	}
}

func TestOfflineCorruptLaterPackageKeepsOldFilesAndServices(t *T.T) {
	dir, registry := setupLifecycleInstall(t)
	args.FlagDKUpgrade = false
	args.FlagSrc = strings.Join(lifecyclePackages(t, dir, 1), ",")
	svc, err := args.SetupService()
	require.NoError(t, err)
	require.NoError(t, prepareInstall(svc))
	require.NoError(t, configureDatakitService(svc))
	require.NoError(t, args.SetupUpgraderService())
	packages := lifecyclePackages(t, dir, 2)
	require.NoError(t, os.WriteFile(packages[2], []byte("corrupt final package"), 0o644))
	require.Error(t, prepareInstall(svc))
	for _, s := range registry.services {
		assert.True(t, s.running, "preflight failure must not stop services")
		data, err := os.ReadFile(s.config.Executable)
		require.NoError(t, err)
		assert.Equal(t, "1", string(data))
	}
}

func TestDatakitOnlyUpgradeIgnoresUnusedUpgraderConfig(t *T.T) {
	dir, _ := setupLifecycleInstall(t)
	args.FlagDKUpgrade = true
	args.FlagUpgraderEnabled = 0
	args.FlagSrc = lifecyclePackages(t, dir, 1)[0]
	require.NoError(t, os.MkdirAll(upgrader.InstallDir, 0o755))
	require.NoError(t, os.WriteFile(upgrader.MainConfigFile, []byte("[invalid toml"), 0o644))
	require.NoError(t, config.Cfg.InitCfg(datakit.MainConfPath))
	svc, err := args.SetupService()
	require.NoError(t, err)
	require.NoError(t, prepareInstall(svc))
	require.NoError(t, configureDatakitService(svc))
	require.NoError(t, args.SetupUpgraderService())
	data, err := os.ReadFile(upgrader.MainConfigFile)
	require.NoError(t, err)
	assert.Equal(t, "[invalid toml", string(data))
}

func (s *fixtureSystem) String() string    { return "installer fixture" }
func (s *fixtureSystem) Detect() bool      { return true }
func (s *fixtureSystem) Interactive() bool { return true }
func (s *fixtureSystem) New(_ service.Interface, c *service.Config) (service.Service, error) {
	svc, ok := s.services[c.Name]
	if !ok {
		svc = &fixtureService{}
		s.services[c.Name] = svc
	}
	svc.config = c
	return svc, nil
}

type fixtureService struct {
	service.Service
	config      *service.Config
	installed   bool
	running     bool
	deleting    bool
	deletePolls int
	installs    int
	starts      int
	stopErr     error
	installErr  error
	startErr    error
	onStart     func(string) (func() error, error)
	release     func() error
}

func (s *fixtureService) Platform() string { return "installer fixture" }
func (s *fixtureService) String() string   { return s.config.Name }
func (s *fixtureService) Status() (service.Status, error) {
	if s.deleting {
		if s.deletePolls > 0 {
			s.deletePolls--
			return service.StatusStopped, nil
		}
		s.installed, s.deleting = false, false
	}
	if !s.installed {
		return service.StatusUnknown, service.ErrNotInstalled
	}
	if s.running {
		return service.StatusRunning, nil
	}
	return service.StatusStopped, nil
}

func (s *fixtureService) Stop() error {
	if s.stopErr != nil {
		return s.stopErr
	}
	if s.release != nil {
		if err := s.release(); err != nil {
			return err
		}
		s.release = nil
	}
	s.running = false
	return nil
}

func (s *fixtureService) Uninstall() error {
	if s.running {
		return fmt.Errorf("cannot delete a running fixture service")
	}
	if !s.installed {
		return service.ErrNotInstalled
	}
	s.deleting, s.deletePolls = true, s.installs
	return nil
}

func (s *fixtureService) Install() error {
	if s.installed || s.deleting {
		return fmt.Errorf("service %s already exists", s.config.Name)
	}
	if s.installErr != nil {
		return s.installErr
	}
	if _, err := os.Stat(s.config.Executable); err != nil {
		return err
	}
	s.installed = true
	s.installs++
	return nil
}

func (s *fixtureService) Start() error {
	if s.startErr != nil {
		return s.startErr
	}
	if !s.installed {
		return service.ErrNotInstalled
	}
	if s.onStart != nil {
		release, err := s.onStart(s.config.Executable)
		if err != nil {
			return err
		}
		s.release = release
	}
	s.running = true
	s.starts++
	return nil
}

func setupLifecycleInstall(t *T.T) (string, *fixtureSystem) {
	t.Helper()
	dir := setupOfflineInstall(t)
	oldCfg, oldUpCfg := config.Cfg, upgrader.Cfg
	oldMain, oldLog := upgrader.MainConfigFile, upgrader.DefaultLogDir
	upCfg := *upgrader.Cfg
	config.Cfg, upgrader.Cfg = config.DefaultConfig(), &upCfg
	upgrader.MainConfigFile = filepath.Join(upgrader.InstallDir, "main.conf")
	upgrader.DefaultLogDir = filepath.Join(dir, "logs")
	datakit.InitDirs()
	t.Cleanup(func() {
		config.Cfg, upgrader.Cfg = oldCfg, oldUpCfg
		upgrader.MainConfigFile, upgrader.DefaultLogDir = oldMain, oldLog
	})
	return dir, service.ChosenSystem().(*fixtureSystem)
}

func lifecyclePackages(t *T.T, dir string, generation int) []string {
	t.Helper()
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	return []string{
		writeOfflineArchive(t, filepath.Join(dir, ".datakit.tar.gz"), "datakit"+suffix, fmt.Sprint(generation)),
		writeOfflineArchive(t, filepath.Join(dir, ".dk_upgrader.tar.gz"), "dk_upgrader"+suffix, fmt.Sprint(generation)),
		writeOfflineArchive(t, filepath.Join(dir, ".data.tar.gz"), "data/resource.txt", fmt.Sprint(generation)),
	}
}

func TestInstallerRepeatedLifecycle(t *T.T) {
	for _, offline := range []bool{false, true} {
		for _, installOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("offline=%t/installOnly=%t", offline, installOnly), func(t *T.T) {
				dir, registry := setupLifecycleInstall(t)
				args.FlagOffline, args.FlagDKUpgrade = offline, false
				if installOnly {
					args.FlagInstallOnly = 1
				}
				packages := lifecyclePackages(t, dir, 1)
				if !offline {
					srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
					defer srv.Close()
					args.DistDatakitURL = srv.URL + "/.datakit.tar.gz"
					args.DistDkUpgraderURL = srv.URL + "/.dk_upgrader.tar.gz"
					args.DistDataURL = srv.URL + "/.data.tar.gz"
				}
				args.FlagSrc = strings.Join(packages, ",")
				svc, err := args.SetupService()
				require.NoError(t, err)
				dk := registry.services["datakit"]
				// Windows fixtures hold a real file handle on both executable paths.
				dk.onStart = lockFixtureExecutable
				registry.services[upgrader.ServiceName] = &fixtureService{onStart: lockFixtureExecutable}
				custom := filepath.Join(datakit.ConfdDir, "custom-input.conf")
				require.NoError(t, os.WriteFile(custom, []byte("preserve custom input"), 0o644))
				t.Cleanup(func() {
					for _, s := range registry.services {
						assert.NoError(t, s.Stop())
					}
				})
				// First install followed by three reinstalls, without resetting state.
				for round := 1; round <= 4; round++ {
					lifecyclePackages(t, dir, round)
					if round%2 == 0 {
						args.FlagSrc = strings.Join([]string{packages[1], packages[2], packages[0]}, ",")
					}
					require.NoError(t, prepareInstall(svc), "round %d", round)
					require.NoError(t, configureDatakitService(svc), "round %d", round)
					require.NoError(t, args.SetupUpgraderService(), "round %d", round)
					for _, s := range registry.services {
						assert.Equal(t, round, s.installs)
						assert.Equal(t, !installOnly, s.running)
						data, err := os.ReadFile(s.config.Executable)
						require.NoError(t, err)
						assert.Equal(t, fmt.Sprint(round), string(data))
					}
					data, err := os.ReadFile(custom)
					require.NoError(t, err)
					assert.Equal(t, "preserve custom input", string(data))
					t.Logf("round %d passed: first install/reinstall, binaries updated, custom config preserved", round)
				}
				for _, s := range registry.services {
					require.NoError(t, dkservice.DefaultLifecycle().Uninstall(s))
					require.NoError(t, dkservice.DefaultLifecycle().Uninstall(s), "repeated uninstall")
				}
				backups, err := filepath.Glob(datakit.MainConfPath + ".old.*")
				require.NoError(t, err)
				assert.Len(t, backups, 3, "three reinstalls must keep three distinct main-config backups")
				require.NoError(t, prepareInstall(svc))
				require.NoError(t, configureDatakitService(svc))
				require.NoError(t, args.SetupUpgraderService())
				assert.Equal(t, 5, dk.installs, "install after uninstall")
			})
		}
	}
}

func TestInstallDoesNotRestoreDeprecatedConfigurationOnStartup(t *T.T) {
	dir, _ := setupLifecycleInstall(t)
	args.FlagDKUpgrade = false
	args.FlagSrc = strings.Join(lifecyclePackages(t, dir, 1), ",")
	config.Cfg.GlobalHostTags = map[string]string{"current": "keep"}
	require.NoError(t, config.Cfg.InitCfg(datakit.MainConfPath))
	old := config.DefaultConfig()
	old.GlobalHostTags = map[string]string{"deprecated": "old"}
	require.NoError(t, old.InitCfg(datakit.MainConfPathDeprecated))
	svc, err := args.SetupService()
	require.NoError(t, err)
	require.NoError(t, prepareInstall(svc))
	require.NoError(t, configureDatakitService(svc))
	_, err = os.Stat(datakit.MainConfPathDeprecated)
	assert.True(t, os.IsNotExist(err), "startup must not overwrite the current configuration")
	backups, err := filepath.Glob(datakit.MainConfPathDeprecated + ".old.*")
	require.NoError(t, err)
	require.Len(t, backups, 1)
	data, err := os.ReadFile(backups[0])
	require.NoError(t, err)
	assert.Contains(t, string(data), "deprecated")
}

func TestInstallerLegacyDirectoryUpgrade(t *T.T) {
	for _, deprecatedConfig := range []bool{false, true} {
		t.Run(fmt.Sprint(deprecatedConfig), func(t *T.T) {
			dir, registry := setupLifecycleInstall(t)
			legacyConfig := filepath.Join(oldInstallDir, "conf.d", "datakit.conf")
			if deprecatedConfig {
				legacyConfig = filepath.Join(oldInstallDir, "datakit.conf")
			}
			require.NoError(t, os.MkdirAll(filepath.Dir(legacyConfig), 0o755))
			config.Cfg.GlobalHostTags = map[string]string{"legacy": "preserved"}
			config.Cfg.Dataway.WAL.Path = filepath.Join(oldInstallDir, "cache", "dw-wal")
			config.Cfg.Logging.Log = filepath.Join(oldInstallDir, "log")
			require.NoError(t, config.Cfg.InitCfg(legacyConfig))
			svc, err := args.SetupService()
			require.NoError(t, err)
			registry.services["datakit"].installed = true
			args.FlagSrc = lifecyclePackages(t, dir, 2)[0]
			require.NoError(t, prepareInstall(svc))
			require.NoError(t, configureDatakitService(svc))
			assert.True(t, registry.services["datakit"].running)
			assert.Equal(t, "preserved", config.Cfg.GlobalHostTags["legacy"])
			assert.Equal(t, filepath.Join(datakit.InstallDir, "cache", "dw-wal"), config.Cfg.Dataway.WAL.Path)
			assert.Equal(t, filepath.Join(datakit.InstallDir, "log"), config.Cfg.Logging.Log)
			_, err = os.Stat(oldInstallDir)
			assert.True(t, os.IsNotExist(err))
		})
	}
}

func TestLegacyMigrationDoesNotOverwriteNewInstall(t *T.T) {
	setupLifecycleInstall(t)
	require.NoError(t, os.MkdirAll(oldInstallDir, 0o755))
	file := filepath.Join(datakit.ConfdDir, "custom.conf")
	require.NoError(t, os.WriteFile(file, []byte("keep me"), 0o644))
	err := moveOldDatakit(&offlineInstallService{status: service.StatusStopped})
	require.ErrorContains(t, err, "already contains")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "keep me", string(data))
	_, err = os.Stat(oldInstallDir)
	require.NoError(t, err)
}
