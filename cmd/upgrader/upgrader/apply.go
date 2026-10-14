// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package upgrader

import (
	"fmt"
	"os"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/kardianos/service"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
)

func newUpgradeService(username string) (service.Service, error) {
	envArgs := []string{"env"}

	if envPath := os.Getenv("PATH"); envPath != "" {
		// Set service bootstrap PATH env variable
		envArgs = append(envArgs, "--PATH="+envPath)
	}

	if dkHome := os.Getenv(ENVDatakitHome); dkHome != "" {
		envArgs = append(envArgs, fmt.Sprintf("--%s=%s", ENVDatakitHome, dkHome))
	}

	if dkUpgradeHome := os.Getenv(ENVDKUpgraderHome); dkUpgradeHome != "" {
		envArgs = append(envArgs, fmt.Sprintf("--%s=%s", ENVDKUpgraderHome, dkUpgradeHome))
	}

	var args []string
	if len(envArgs) > 1 {
		args = append(args, envArgs...)
	}

	return NewDefaultService(username, args)
}

// StopUpgradeService stop upgrader service.
func StopUpgradeService(username string) error {
	l = logger.SLogger(ServiceName)

	serv, err := newUpgradeService(username)
	if err != nil {
		return fmt.Errorf("create upgrade service: %w", err)
	}

	return dkservice.DefaultLifecycle().Stop(serv)
}

// InstallUpgradeService install upgrader service used to upgrade datakit version remotely.
func InstallUpgradeService(opts ...UpgraderOpt) error {
	l = logger.SLogger(ServiceName)

	c := Cfg

	// load exist(old) main.conf
	if datakit.FileExist(MainConfigFile) {
		if err := c.LoadMainTOML(MainConfigFile); err != nil {
			return fmt.Errorf("load current upgrader config: %w", err)
		}
	}

	// apply new options based on exist main.conf.
	for _, opt := range opts {
		opt(c)
	}

	// Under DK upgrade, upgrader-service itself should not upgrade by default
	// except that user need to upgrade the ugrader-service.
	// Under DK install, the upgrader service installed and started by default.
	if !c.dkUpgrade || c.upgradeUpgraderService {
		serv, err := newUpgradeService(c.Username)
		if err != nil {
			l.Warnf("unable to create upgrade service: %s", err)
			return err
		}

		if err := createDirs(); err != nil {
			l.Warnf("unable to create directory: %s", err)
			return err
		}

		if err := dkservice.DefaultLifecycle().Replace(serv); err != nil {
			l.Warnf("unable to install %s service: %s", ServiceName, err)
			return err
		}

		// create/re-write main.conf
		if err := c.createCfgFile(); err != nil {
			l.Warnf("unable to create main config file: %s", err)
			return err
		}

		if c.installOnly {
			l.Warnf("Only install service %s, NOT started", ServiceName)
		} else {
			l.Infof("Starting service %s...", ServiceName)
			if err = serv.Start(); err != nil {
				l.Warnf("Start service %s failed: %s", ServiceName, err.Error())
				return err
			}
		}
	}

	return nil
}
