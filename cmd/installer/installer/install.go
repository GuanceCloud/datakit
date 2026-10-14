// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package installer implements datakit's install and upgrade
package installer

import (
	"fmt"
	"os"
	"strings"

	"github.com/kardianos/service"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/cmds"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
)

// Install will stop/uninstall/install svc.
func (args *InstallerArgs) Install(mc *config.Config, svc service.Service) (err error) {
	if err := args.injectDefInputs(mc); err != nil {
		return fmt.Errorf("write default inputs: %w", err)
	}

	// build datakit main config
	if err := moveDeprecatedMainConfig(); err != nil {
		return err
	}
	if previous, err := os.ReadFile(datakit.MainConfPath); err == nil {
		backup := config.DKConfBackupName(datakit.MainConfPath)
		if err := os.WriteFile(backup, previous, datakit.ConfPerm); err != nil {
			return fmt.Errorf("backup existing datakit configuration: %w", err)
		}
		l.Infof("backup existing datakit configuration to %s", backup)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("read existing datakit configuration: %w", err)
	}
	if err := mc.InitCfg(datakit.MainConfPath); err != nil {
		return fmt.Errorf("init datakit main config: %w", err)
	}

	l.Infof("Installing service %q...", dkservice.Name())
	if err := dkservice.DefaultLifecycle().Replace(svc); err != nil {
		return fmt.Errorf("install datakit service: %w", err)
	}

	if args.InstallRUMSymbolTools != 0 {
		if err := cmds.InstallSymbolTools(); err != nil {
			l.Errorf("unable to install RUM symbol tools: %s", err)
			return err
		}
	}

	return nil
}

func moveDeprecatedMainConfig() error {
	if err := os.MkdirAll(datakit.ConfdDir, datakit.ConfPerm); err != nil {
		return fmt.Errorf("create configuration directory: %w", err)
	}
	if _, err := os.Stat(datakit.MainConfPathDeprecated); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("check deprecated configuration: %w", err)
	}
	target := datakit.MainConfPath
	if _, err := os.Stat(target); err == nil {
		// Do not leave the deprecated file in place: DataKit's startup migration
		// would otherwise overwrite the current configuration with it.
		target = config.DKConfBackupName(datakit.MainConfPathDeprecated)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("check current configuration: %w", err)
	}
	if err := os.Rename(datakit.MainConfPathDeprecated, target); err != nil {
		return fmt.Errorf("move deprecated configuration: %w", err)
	}
	return nil
}

func (args *InstallerArgs) addConfdConfig(mcPrt *config.Config) {
	if args.ConfdBackend != "" {
		// 个别数据类型需要转换

		// 解析后台源，应该填写成 "[地址A:端口号A,地址B:端口号B]"字样
		if i := strings.Index(args.ConfdBackendNodes, "["); i > -1 {
			args.ConfdBackendNodes = args.ConfdBackendNodes[i+1:]
		}
		if i := strings.Index(args.ConfdBackendNodes, "]"); i > -1 {
			args.ConfdBackendNodes = args.ConfdBackendNodes[:i]
		}
		backendNodes := strings.Split(args.ConfdBackendNodes, ",")
		for i := 0; i < len(backendNodes); i++ {
			backendNodes[i] = strings.TrimSpace(backendNodes[i])
		}

		basicAuth := false
		if args.ConfdBasicAuth == "true" {
			basicAuth = true
		}

		mcPrt.Confds = []*config.ConfdCfg{{
			Enable:            true,
			Backend:           args.ConfdBackend,
			BasicAuth:         basicAuth,
			ClientCaKeys:      args.ConfdClientCaKeys,
			ClientCert:        args.ConfdClientCert,
			ClientKey:         args.ConfdClientKey,
			BackendNodes:      append(backendNodes[0:0], backendNodes...),
			Password:          args.ConfdPassword,
			Scheme:            args.ConfdScheme,
			Separator:         args.ConfdSeparator,
			Username:          args.ConfdUsername,
			AccessKey:         args.ConfdAccessKey,
			SecretKey:         args.ConfdSecretKey,
			ConfdNamespace:    args.ConfdConfdNamespace,
			PipelineNamespace: args.ConfdPipelineNamespace,
			Region:            args.ConfdRegion,
			CircleInterval:    args.ConfdCircleInterval,
		}}
	}
}
