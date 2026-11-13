// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package installer implements datakit's install and upgrade
package installer

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	apmInstaller "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/apminject/installer"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/cmds"
	cp "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/colorprint"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	dl "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/downloader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpcli"
)

func (args *InstallerArgs) DownloadFiles(to string) error {
	dl.CurDownloading = "datakit"

	cliopt := &httpcli.Options{}

	if args.Proxy != "" {
		u, err := url.Parse(args.Proxy)
		if err != nil {
			return err
		}
		cliopt.ProxyURL = u
		l.Infof("set proxy to %s ok", args.Proxy)
	}

	cli := httpcli.Cli(cliopt)

	dkURL := args.DistDatakitURL
	if args.IsLite {
		dkURL = args.DistDatakitLiteURL
	} else if args.IsELinker {
		dkURL = args.DistDatakitELinkerURL
	}

	type download struct {
		url, fallback, to string
		identity          artifact.Identity
		file              *dl.VerifiedFile
	}
	packages := []download{
		{url: dkURL, to: to, identity: args.ArtifactIdentity("datakit")},
	}
	if !args.FlagDKUpgrade || args.FlagUpgraderEnabled != 0 || args.FlagDownloadOnly {
		toUpgrader := to
		if !args.FlagDownloadOnly {
			toUpgrader = upgrader.InstallDir
		}
		packages = append(packages, download{url: args.DistDkUpgraderURL,
			fallback: args.DistDkUpgraderFallbackURL, to: toUpgrader, identity: args.ArtifactIdentity("upgrader")})
	}
	// Authenticate all required packages before replacing any installed file.
	for i := range packages {
		pkg := &packages[i]
		cp.Infof("Downloading and verifying %s => %s\n", pkg.url, pkg.to)
		var err error
		pkg.file, err = dl.FetchVerified(cli, pkg.url, pkg.identity)
		var statusErr *dl.HTTPStatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode == http.StatusNotFound &&
			pkg.fallback != "" && pkg.fallback != pkg.url {
			// The legacy filename must also have a valid signature for this version.
			pkg.url = pkg.fallback
			pkg.file, err = dl.FetchVerified(cli, pkg.url, pkg.identity)
		}
		if err != nil {
			return fmt.Errorf("verify %s: %w", pkg.identity.Kind, err)
		}
		defer pkg.file.Close() //nolint:errcheck
	}
	cp.Infof("Downloading %s => %s\n", args.DistDataURL, to)
	if err := dl.DownloadResources(cli, args.DistDataURL, to, "data", true, args.FlagDownloadOnly); err != nil {
		return err
	}
	for _, pkg := range packages {
		if args.FlagDownloadOnly {
			if err := pkg.file.Save(pkg.to); err != nil {
				return err
			}
		} else if err := dl.Extract(pkg.file, pkg.to); err != nil {
			return err
		}
	}

	if args.FlagDownloadOnly {
		return nil
	}

	if runtime.GOOS == "linux" &&
		(runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
		opts := []apmInstaller.Opt{
			apmInstaller.WithLauncherURL(cli, args.DistDatakitAPMInjectURL),
			apmInstaller.WithInstallDir(to),
			apmInstaller.WithInstrumentationEnabled(args.InstrumentationEnabled),
		}
		if args.InstrumentationEnabled != "" {
			opts = append(opts,
				apmInstaller.WithJavaLibURL(args.DistDatakitAPMInjJavaLibURL),
				apmInstaller.WithPhpLibURL(args.DistDatakitAPMInjPHPLibURL),
				apmInstaller.WithPythonLib(true))
		}

		if err := apmInstaller.Download(l, opts...); err != nil {
			l.Warnf("download apm inject failed: %s", err.Error())
		} else {
			config.Cfg.APMInject.InstrumentationEnabled = args.InstrumentationEnabled
		}
	}

	if args.IPDBType != "" {
		cp.Printf("\n")
		baseURL := "https://" + args.DataKitBaseURL
		if args.DistBaseURL != "" {
			baseURL = "https://" + args.DistBaseURL
		}

		l.Debugf("get ipdb from %s", baseURL)
		if _, err := cmds.InstallIPDB(baseURL, args.IPDBType); err != nil {
			l.Warnf("install IPDB %s failed error: %s, please try later.", args.IPDBType, err.Error())
			time.Sleep(1 * time.Second)
		} else {
			config.Cfg.Pipeline.IPdbType = args.IPDBType
		}
	}

	cp.Printf("\n")
	return nil
}

// ArtifactIdentity selects the signed release and platform for installation.
func (args *InstallerArgs) ArtifactIdentity(kind string) artifact.Identity {
	if kind == "datakit" {
		if args.IsLite {
			kind = "datakit_lite"
		} else if args.IsELinker {
			kind = "datakit_elinker"
		}
	}
	return artifact.Identity{Kind: kind, Version: args.DataKitVersion, OS: runtime.GOOS, Arch: runtime.GOARCH}
}
