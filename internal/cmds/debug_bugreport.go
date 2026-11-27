// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package cmds

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/GuanceCloud/cliutils"
	"github.com/dustin/go-humanize"
	"github.com/pyroscope-io/pyroscope/pkg/util/file"
	hostutil "github.com/shirou/gopsutil/host"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	cp "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/colorprint"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/dcaconfig"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io/dataway"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/sensitive"
)

type datakitInfo struct {
	tmpDir  string
	errList []string
}

type bugReportUploadRes struct {
	Content string `json:"content"`
}

const defaultBugReportDatawayToken = "bugreport-default"

func (info *datakitInfo) init() error {
	tmpDir, err := os.MkdirTemp("", "datakit-info")
	if err != nil {
		return fmt.Errorf("create temporary dir error: %w", err)
	}

	info.tmpDir = tmpDir
	return nil
}

func (info *datakitInfo) clean() error {
	if len(info.tmpDir) > 0 {
		return os.RemoveAll(info.tmpDir)
	}

	return nil
}

func (info *datakitInfo) collect(opts DebugOptions) error {
	cp.Infof("collect log files...\n")
	if err := info.collectLog(); err != nil {
		cp.Warnf("collect log files error: %s\n", err.Error())
	}

	cp.Infof("collect config files...\n")
	if err := info.collectConfig(); err != nil {
		cp.Warnf("collect config files error: %s\n", err.Error())
	}

	cp.Infof("collect git repos files...\n")
	if config.Cfg.GitRepos != nil {
		if err := info.collectGitRepos(); err != nil {
			cp.Warnf("collect git repos files error: %s\n", err.Error())
		}
	}

	cp.Infof("collect data files...\n")
	if err := info.collectData(); err != nil {
		cp.Warnf("collect data files error: %s\n", err.Error())
	}

	cp.Infof("collect pipeline files...\n")
	if err := info.collectPipeline(); err != nil {
		cp.Warnf("collect pipeline files error: %s\n", err.Error())
	}

	cp.Infof("collect basic information...\n")
	if err := info.collectInfo(); err != nil {
		cp.Warnf("collect basic information error: %s\n", err.Error())
	}

	cp.Infof("collect externals information...\n")
	if err := info.collectExternals(!opts.BugreportDisableProfile); err != nil {
		cp.Warnf("collect externals error: %s\n", err.Error())
	}

	if !opts.BugreportDisableProfile {
		cp.Infof("collect profile...\n")
		if err := info.collectProfile(); err != nil {
			cp.Warnf("collect profile data error: %s, ignored\n", err.Error())
		}
	}

	cp.Infof("collect metrics...\n")
	if err := info.collectMetrics(opts.BugreportNMetrics); err != nil {
		cp.Warnf("collect metrics error: %s\n", err.Error())
	}

	if runtime.GOOS == "linux" {
		cp.Infof("collect systemd log...\n")
		if err := info.collectSystemdLog(); err != nil {
			cp.Warnf("collect systemd log error: %s\n", err.Error())
		}
	}

	return nil
}

func (info *datakitInfo) collectSystemdLog() error {
	sysLogDir, err := info.makeDir("syslog")
	if err != nil {
		return err
	}
	errMsg := ""
	defer func() {
		if len(errMsg) > 0 {
			info.errList = append(info.errList, fmt.Sprintf("Collect systemd log error: %s\n", errMsg))
		}
	}()
	cmd := exec.Command("journalctl", "-u", "datakit.service", "-n", "10000", "--no-pager") // last 10000 lines
	res, err := cmd.CombinedOutput()
	if err != nil {
		errMsg += err.Error()
		return err
	}

	err = os.WriteFile(filepath.Join(sysLogDir, fmt.Sprintf("syslog-%d", time.Now().UnixMilli())), res, os.ModePerm)
	if err != nil {
		errMsg += err.Error()
	}

	return err
}

func (info *datakitInfo) collectMetrics(round int) error {
	metricsDir, err := info.makeDir("metrics")
	if err != nil {
		return err
	}

	errMsg := ""

	defer func() {
		if len(errMsg) > 0 {
			info.errList = append(info.errList, fmt.Sprintf("Collect metrics error: %s\n", errMsg))
		}
	}()

	dkHost := config.Cfg.HTTPAPI.Listen

	for i := 0; i < round; i++ {
		cp.Infof("    round %d/%d...\n", i+1, round)

		if i != 0 {
			time.Sleep(5 * time.Second)
		}
		resp, err := http.Get(fmt.Sprintf("http://%s/metrics", dkHost))
		if err != nil {
			errMsg += err.Error()
			return err
		}
		defer resp.Body.Close() //nolint:errcheck
		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			cp.Warnf("read metrics body error: %s\n", err.Error())
			errMsg += fmt.Sprintf("read metrics body error: %s\n", err.Error())
			continue
		}

		err = os.WriteFile(filepath.Join(metricsDir, fmt.Sprintf("metric-%d", time.Now().UnixMilli())), bodyBytes, os.ModePerm)
		if err != nil {
			cp.Warnf("write metric file error: %s\n", err.Error())
			errMsg += fmt.Sprintf("write metric file error: %s\n", err.Error())
			continue
		}
	}

	return nil
}

func (info *datakitInfo) collectProfile() error {
	if !config.Cfg.EnablePProf {
		return nil
	}

	profileDir, err := info.makeDir("profile")
	if err != nil {
		return err
	}

	errList := getProfile(profileDir, config.Cfg.PProfListen)
	if errList != "" {
		info.errList = append(info.errList, errList)
	}

	return nil
}

func getProfile(profileDir, addr string) string {
	profileTypes := []string{
		"profile",
		"heap",
		"allocs",
		"goroutine",
		"block",
		"mutex",
	}

	errMsg := ""

	for _, name := range profileTypes {
		params := ""
		if name == "profile" {
			params = "duration=30"
		}
		resp, err := http.Get(fmt.Sprintf("http://%s/debug/pprof/%s?%s", addr, name, params))
		if err != nil {
			cp.Warnf("request profile for %s error: %s\n", name, err.Error())
			errMsg += fmt.Sprintf("request profile for %s error: %s\n", name, err.Error())
			continue
		}

		defer resp.Body.Close() //nolint:errcheck

		bodyBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			cp.Warnf("read profile data for %s error: %s\n", name, err.Error())
			errMsg += fmt.Sprintf("read profile data for %s error: %s\n", name, err.Error())
			continue
		}

		err = os.WriteFile(filepath.Join(profileDir, name), bodyBytes, os.ModePerm)
		if err != nil {
			cp.Warnf("write profile file %s error: %s\n", name, err.Error())
			errMsg += fmt.Sprintf("write profile file %s error: %s\n", name, err.Error())
		}
	}

	if len(errMsg) > 0 {
		return fmt.Sprintf("Collect profile error: %s\n", errMsg)
	}

	return ""
}

func (info *datakitInfo) collectInfo() error {
	basicDir, err := info.makeDir("basic")
	if err != nil {
		return err
	}

	infoString := ""

	// collect host info
	if hostInfo, err := hostutil.Info(); err != nil {
		cp.Warnf("fail to get host info: %s\n", err.Error())
	} else {
		hostInfoString := fmt.Sprintf(
			"OS: %s\nPlatform: %s\nPlatformFamily: %s\nPlatformVersion: %s\nKernel: %s\nArch: %s\n",
			hostInfo.OS,
			hostInfo.Platform,
			hostInfo.PlatformFamily,
			hostInfo.PlatformVersion,
			hostInfo.KernelVersion,
			hostInfo.KernelArch)
		infoString += fmt.Sprintf("[host info]\n%s\n", hostInfoString)
	}

	// collect env
	envs := []string{}
	for _, env := range os.Environ() {
		if strings.HasPrefix(env, "ENV_") {
			parts := strings.Split(env, "=")
			if len(parts) >= 2 {
				key := parts[0]
				value := strings.Join(parts[1:], "=")
				if sensitive.IsSensitiveKey(key) {
					value = "******"
				}
				if key == "ENV_DATAWAY" || key == "ENV_AGGREGATOR_ENDPOINTS" {
					endpoints := strings.Split(value, ",")
					for i, endpoint := range endpoints {
						endpoints[i] = dcaconfig.MaskDatawayURL(endpoint)
					}
					value = strings.Join(endpoints, ",")
				}
				envs = append(envs, fmt.Sprintf("%s=%s", key, value))
			}
		}
	}
	infoString += fmt.Sprintf("[environment variables]\n%s\n", strings.Join(envs, "\n"))
	return os.WriteFile(filepath.Join(basicDir, "info"), []byte(infoString), os.ModePerm)
}

func (info *datakitInfo) collectGitRepos() error {
	configDir, err := info.makeDir("gitrepos")
	if err != nil {
		return err
	}

	err = copyDir(datakit.GitReposDir, configDir, ".conf", copyConfig)
	if err != nil {
		info.errList = append(info.errList, fmt.Sprintf("collect git repos error: %s\n", err.Error()))
		return err
	}

	return nil
}

func (info *datakitInfo) collectConfig() error {
	configDir, err := info.makeDir("config")
	if err != nil {
		return err
	}

	err = copyDir(datakit.ConfdDir, configDir, ".conf", copyConfig)
	if err != nil {
		info.errList = append(info.errList, fmt.Sprintf("collect config error: %s\n", err.Error()))
		return err
	}

	return nil
}

func (info *datakitInfo) collectData() error {
	pullFilePath := filepath.Join(datakit.DataDir, ".pull")

	if !file.Exists(pullFilePath) {
		cp.Warnf(".pull file not found in data dir, ignore\n")
		return nil
	}

	dataDir, err := info.makeDir("data")
	if err != nil {
		return err
	}

	return copyFile(pullFilePath, filepath.Join(dataDir, "pull"))
}

func (info *datakitInfo) makeDir(name string) (string, error) {
	logDir := filepath.Join(info.tmpDir, name)
	err := os.Mkdir(logDir, os.ModePerm)
	if err != nil {
		return "", fmt.Errorf("create log dir error: %w", err)
	}
	return logDir, nil
}

func (info *datakitInfo) collectLog() error {
	logConf := config.Cfg.Logging

	logDir, err := info.makeDir("log")
	if err != nil {
		return err
	}

	errMsg := ""

	// copy main log
	if len(logConf.Log) > 0 && logConf.Log != "stdout" {
		if err := copyFile(logConf.Log, filepath.Join(logDir, "log")); err != nil {
			cp.Warnf("Collect log error: %s\n", err.Error())
			errMsg += fmt.Sprintf("Collect log error: %s\n", err.Error())
		}
	}

	// copy error log
	if len(logConf.ErrorLog) > 0 && logConf.ErrorLog != "stdout" {
		if err := copyFile(logConf.ErrorLog,
			filepath.Join(logDir, "error.log")); err != nil {
			cp.Warnf("Collect error.log error: %s\n", err.Error())
			errMsg += fmt.Sprintf("Collect error.log error: %s\n", err.Error())
		}
	}

	// copy gin log
	if len(logConf.GinLog) > 0 && logConf.GinLog != "stdout" {
		if err := copyFile(logConf.GinLog, filepath.Join(logDir, "gin.log")); err != nil {
			cp.Warnf("Collect gin.log error: %s\n", err.Error())
			errMsg += fmt.Sprintf("Collect gin.log error: %s\n", err.Error())
		}
	}

	// copy externals logs
	externalsLogDir, err := info.makeDir(filepath.Join("log", "externals"))
	if err != nil {
		cp.Warnf("Create externals log dir error: %s\n", err.Error())
		errMsg += fmt.Sprintf("Create externals log dir error: %s\n", err.Error())
	} else {
		externalsDir := filepath.Join(datakit.InstallDir, "externals")
		files, err := os.ReadDir(externalsDir)
		if err != nil {
			cp.Warnf("Read externals dir error: %s\n", err.Error())
			errMsg += fmt.Sprintf("Read externals dir error: %s\n", err.Error())
		} else {
			for _, file := range files {
				if !file.IsDir() && strings.HasSuffix(file.Name(), ".log") {
					srcPath := filepath.Join(externalsDir, file.Name())
					dstPath := filepath.Join(externalsLogDir, file.Name())
					if err := copyFile(srcPath, dstPath); err != nil {
						cp.Warnf("Collect externals log %s error: %s\n", file.Name(), err.Error())
						errMsg += fmt.Sprintf("Collect externals log %s error: %s\n", file.Name(), err.Error())
					}
				}
			}
		}
	}

	if len(errMsg) > 0 {
		info.errList = append(info.errList, fmt.Sprintf("Collect log error: %s\n", errMsg))
	}

	return nil
}

func (info *datakitInfo) collectPipeline() error {
	_, err := info.makeDir("pipeline")
	if err != nil {
		return err
	}
	localDst, err := info.makeDir(filepath.Join("pipeline", "local_scripts"))
	if err != nil {
		return err
	}
	remoteDst, err := info.makeDir(filepath.Join("pipeline", "remote_scripts"))
	if err != nil {
		return err
	}

	localSrc := filepath.Join(datakit.InstallDir, "pipeline")
	remoteSrc := filepath.Join(datakit.InstallDir, "pipeline_remote")

	if err := copyDir(localSrc, localDst, ".p", copyFile); err != nil {
		return fmt.Errorf("copy local pipeline error: %w", err)
	}

	const configName = "pull_config.json"
	if err := copyPipelinePullConfig(filepath.Join(remoteSrc, configName), filepath.Join(remoteDst, configName)); err != nil {
		cp.Warnf("copy local pipeline %s error: %s\n", configName, err)
	}
	for _, fname := range []string{"scripts.tar.gz", "relation.json"} {
		if err := copyFile(filepath.Join(remoteSrc, fname), filepath.Join(remoteDst, fname)); err != nil {
			cp.Warnf("copy local pipeline %s error: %s\n", fname, err.Error())
		}
	}

	return nil
}

// SiteURL is the configured DataWay URL. Decode it before masking its query
// because the pipeline JSON encoder escapes '&'.
func copyPipelinePullConfig(src, dst string) error {
	data, err := os.ReadFile(filepath.Clean(src))
	if err != nil {
		return err
	}
	var cfg struct {
		SiteURL    string
		UpdateTime int64
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return err
	}
	cfg.SiteURL = dcaconfig.MaskDatawayURL(cfg.SiteURL)
	data, err = json.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}

func (info *datakitInfo) collectExternals(enableProfile bool) error {
	if _, err := info.makeDir("externals"); err != nil {
		return err
	}

	confMulti, err := getConfig("ebpf")
	if err != nil {
		return err
	}

	if len(confMulti) == 0 {
		return nil
	}

	dstBase, err := info.makeDir(filepath.Join("externals", "ebpf"))
	if err != nil {
		return err
	}

	localBase := filepath.Join(datakit.InstallDir, "externals")

	for _, name := range []string{
		"datakit-ebpf.log",
		"datakit-ebpf.stderr",
		"datakit-ebpf.offset",
	} {
		if err := copyFile(filepath.Join(localBase, name),
			filepath.Join(dstBase, name)); err != nil {
			cp.Warnf("copy file %s error: %s\n", name, err.Error())
		}
	}

	if enableProfile {
		var pprofHost, pprofPort string
		envs := getEnvs()
		if v, ok := envs["ENV_INPUT_EBPF_PPROF_HOST"]; ok {
			pprofHost = v
		}
		if v, ok := envs["ENV_INPUT_EBPF_PPROF_PORT"]; ok {
			pprofPort = v
		}

		if len(confMulti) > 0 {
			conf := confMulti[0]
			if v, ok := conf["pprof_host"]; ok && pprofHost == "" {
				if v, ok := v.(string); ok {
					pprofHost = v
				} else {
					return errors.New("invalid pprof_host in ebpf.conf")
				}
			}
			if v, ok := conf["pprof_port"]; ok && pprofPort == "" {
				if v, ok := v.(string); ok {
					pprofPort = v
				} else {
					return errors.New("invalid pprof_port in ebpf.conf")
				}
			}
		}

		switch {
		case pprofHost == "" && pprofPort == "":
		case pprofHost == "":
			pprofHost = "127.0.0.1"
		case pprofPort == "":
			pprofPort = "6061"
		}

		if pprofHost != "" && pprofPort != "" {
			port, err := strconv.Atoi(pprofPort)
			if err != nil {
				return fmt.Errorf("invalid pprof_port: %s", pprofPort)
			}
			addr := net.TCPAddr{
				IP:   net.ParseIP(pprofHost),
				Port: port,
			}
			profileDir, err := info.makeDir(filepath.Join("externals", "ebpf", "profile"))
			if err != nil {
				return err
			}
			cp.Infof("collect externals/ebpf profile...\n")
			errMsg := getProfile(profileDir, addr.String())
			if errMsg != "" {
				info.errList = append(info.errList, fmt.Sprintf(
					"collect externals/ebpf profile error: %s\n", errMsg))
			}
		}
	}
	return nil
}

func getConfig(inputName string) ([]map[string]any, error) {
	confs := config.SearchDir(datakit.ConfdDir, ".conf", ".git")
	var r []map[string]any
	for _, fp := range confs {
		if filepath.Base(fp) == "datakit.conf" {
			continue
		}
		data, err := os.ReadFile(filepath.Clean(fp))
		if err != nil {
			return nil, fmt.Errorf("read file %s: %w", fp, err)
		}

		// We need to avoid introducing the collector structure.
		val := map[string]any{}
		if err := toml.Unmarshal(data, &val); err != nil {
			return nil, err
		}

		if v, ok := val["inputs"]; ok {
			if v, ok := v.(map[string]any); ok {
				for k, v := range v {
					if k == inputName {
						if v, ok := v.([]map[string]any); ok && len(v) > 0 {
							r = append(r, v...)
						}
					}
				}
			}
		}
	}

	return r, nil
}

func getEnvs() map[string]string {
	envs := map[string]string{}
	for _, v := range os.Environ() {
		arr := strings.SplitN(v, "=", 2)
		if len(arr) != 2 {
			continue
		}
		if strings.HasPrefix(arr[0], "ENV_") || strings.HasPrefix(arr[0], "DK_") {
			envs[arr[0]] = arr[1]
		}
	}

	return envs
}

func copyConfig(src, dst string) error {
	f, err := os.Open(filepath.Clean(src))
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck
	data, err := io.ReadAll(io.LimitReader(f, ws.MaxCollectorConfigSize+1))
	if err != nil {
		return err
	}
	if len(data) > ws.MaxCollectorConfigSize {
		return errors.New("configuration exceeds 1 MiB")
	}
	if src == datakit.MainConfPath || (runtime.GOOS == "windows" && strings.EqualFold(src, datakit.MainConfPath)) {
		if err := toml.Unmarshal(data, new(config.Config)); err != nil {
			return errors.New("invalid main configuration")
		}
	}
	masked, err := dcaconfig.MaskConfigTokens(string(data))
	if err != nil {
		return errors.New("cannot safely redact TOML configuration")
	}
	// Also redact passwords, URI userinfo and commented-out settings.
	var out strings.Builder
	for line := range strings.Lines(masked) {
		out.WriteString(sensitive.RedactBugReportString(line, []string{"dataway", "password", "uri"}))
	}
	return os.WriteFile(dst, []byte(out.String()), 0o600)
}

func copyFile(src, dst string) error {
	srcFile, err := os.Open(filepath.Clean(src))
	if err != nil {
		return err
	}
	defer func() {
		if err := srcFile.Close(); err != nil {
			cp.Warnf("close src file error: %s\n", err.Error())
		}
	}()

	dstFile, err := os.Create(filepath.Clean(dst))
	if err != nil {
		return err
	}
	defer func() {
		if err := dstFile.Close(); err != nil {
			cp.Warnf("close dst file error: %s\n", err.Error())
		}
	}()

	if _, err := io.Copy(dstFile, srcFile); err != nil {
		return err
	}

	return nil
}

func (info *datakitInfo) compressDir(tag string) (string, int64, error) {
	srcDir := info.tmpDir
	date := time.Now().UnixMilli()
	fileName := fmt.Sprintf("info-%d", date)
	zipPath := fmt.Sprintf("%s.zip", fileName)

	if tag != "" {
		fileName = fmt.Sprintf("%s-info-%d", tag, date)
		zipPath = fmt.Sprintf("%s.zip", fileName)
	}

	// Open a file to write the compressed data to
	zipFile, err := os.Create(filepath.Clean(zipPath))
	if err != nil {
		return "", 0, fmt.Errorf("error creating file %s: %w", zipPath, err)
	}

	// Create a new zip archive
	zipWriter := zip.NewWriter(zipFile)

	err = filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return fmt.Errorf("error walking path: %w", err)
		}

		if !info.Mode().IsRegular() {
			return nil
		}

		relPath, err := filepath.Rel(srcDir, path)
		if err != nil {
			return fmt.Errorf("error getting relative path: %w", err)
		}

		filePath := filepath.Clean(filepath.Join(fileName, relPath))
		// Add the file to the zip archive
		zipEntry, err := zipWriter.Create(filePath)
		if err != nil {
			return fmt.Errorf("error creating entry for file %s in zip archive: %w", relPath, err)
		}

		// Open the file and copy its contents to the zip entry
		file, err := os.Open(filepath.Clean(path))
		if err != nil {
			return fmt.Errorf("error opening file %s: %w", path, err)
		}
		defer func() {
			if err := file.Close(); err != nil {
				cp.Warnf("close file error: %s", err.Error())
			}
		}()

		_, err = io.Copy(zipEntry, file)
		if err != nil {
			return fmt.Errorf("error copying file %s to zip entry: %w", path, err)
		}

		return nil
	})
	if err != nil {
		if ierr := zipWriter.Close(); ierr != nil {
			cp.Warnf("close zip writer error: %s", ierr.Error())
		}
		if ierr := zipFile.Close(); ierr != nil {
			cp.Warnf("close zip file error: %s", ierr.Error())
		}
		return "", 0, err
	}

	if err := zipWriter.Close(); err != nil {
		if ierr := zipFile.Close(); ierr != nil {
			cp.Warnf("close zip file error: %s", ierr.Error())
		}
		return "", 0, fmt.Errorf("close zip writer error: %w", err)
	}

	if err := zipFile.Close(); err != nil {
		return "", 0, fmt.Errorf("close zip file error: %w", err)
	}

	// Get the size of the zip file
	fileInfo, err := os.Stat(zipPath)
	if err != nil {
		return zipPath, 0, fmt.Errorf("error getting file info: %w", err)
	}

	return zipPath, fileInfo.Size(), nil
}

func copyDir(srcDir, dstDir, suffix string, copyOne func(string, string) error) error {
	files, err := os.ReadDir(srcDir)
	if err != nil {
		return fmt.Errorf("error reading directory: %w", err)
	}

	for _, file := range files {
		fileName := file.Name()

		srcFilePath := filepath.Join(srcDir, fileName)

		if file.IsDir() {
			dstFilePath := filepath.Join(dstDir, fileName)
			err = os.MkdirAll(dstFilePath, os.ModePerm)
			if err != nil {
				return fmt.Errorf("error creating directory %s: %w", dstFilePath, err)
			}

			err = copyDir(srcFilePath, dstFilePath, suffix, copyOne)
			if err != nil {
				return err
			}
		} else {
			if !strings.HasSuffix(fileName, suffix) {
				continue
			}

			dstName := fmt.Sprintf("%s.copy", fileName)
			dstFilePath := filepath.Join(dstDir, dstName)
			err = copyOne(srcFilePath, dstFilePath)
			if err != nil {
				cp.Errorf("error writing file %s: %s\n", dstFilePath, err)
				continue
			}
		}
	}

	return nil
}

func uploadBugReportViaDataway(zipPath string, opts DebugOptions) (string, error) {
	urls := bugReportDatawayURLs(opts)
	if len(urls) == 0 {
		return "", fmt.Errorf("dataway URLs not configured")
	}

	dw := dataway.NewDefaultDataway()
	dw.URLs = append(dw.URLs, urls...)

	if config.Cfg.Dataway != nil && len(config.Cfg.Dataway.HTTPProxy) > 0 {
		dw.HTTPProxy = config.Cfg.Dataway.HTTPProxy
	}

	if err := dw.Init(); err != nil {
		return "", fmt.Errorf("init dataway failed: %w", err)
	}

	fileReader, err := os.Open(filepath.Clean(zipPath))
	if err != nil {
		return "", err
	}
	defer func() {
		if readErr := fileReader.Close(); readErr != nil && !errors.Is(readErr, os.ErrClosed) {
			cp.Warnf("close bugreport file error: %s\n", readErr.Error())
		}
	}()

	hostName := config.Cfg.GetHostname()
	if hostName == "" {
		if errSetHost := config.Cfg.SetHostname(); errSetHost != nil {
			cp.Warnf("set hostname for bugreport upload failed: %s\n", errSetHost.Error())
		} else {
			hostName = config.Cfg.GetHostname()
		}
	}

	resp, err := dw.UploadBugReport(fileReader, hostName)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusNotFound {
			return "", fmt.Errorf("dataway does not support uploading bugreport")
		}

		return "", fmt.Errorf("upload failed: %s", respBody)
	}

	var res bugReportUploadRes
	if err := json.Unmarshal(respBody, &res); err != nil {
		return "", fmt.Errorf("upload failed: %w", err)
	}

	return res.Content, nil
}

func bugReportDatawayURLs(opts DebugOptions) []string {
	if opts.BugreportDataway != "" {
		urls := []string{}
		for _, url := range strings.Split(opts.BugreportDataway, ",") {
			if url = strings.TrimSpace(url); url != "" {
				urls = append(urls, withBugReportDatawayToken(url))
			}
		}
		return urls
	}

	if config.Cfg.Dataway == nil {
		return nil
	}

	urls := make([]string, 0, len(config.Cfg.Dataway.URLs))
	for _, url := range config.Cfg.Dataway.URLs {
		if url = strings.TrimSpace(url); url != "" {
			urls = append(urls, withBugReportDatawayToken(url))
		}
	}

	return urls
}

func withBugReportDatawayToken(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}

	query := u.Query()
	if strings.TrimSpace(query.Get("token")) != "" {
		return rawURL
	}

	query.Set("token", defaultBugReportDatawayToken)
	u.RawQuery = query.Encode()
	return u.String()
}

func shouldUploadBugReportViaDataway(opts DebugOptions) bool {
	return opts.BugreportDatawayEnabled && opts.BugreportOSS == ""
}

func shouldUploadBugReportViaOSS(opts DebugOptions) bool {
	return opts.BugreportOSS != ""
}

func removeUploadedBugReport(zipPath string) {
	if err := os.Remove(zipPath); err != nil {
		cp.Warnf("delete uploaded bug report failed: %s\n", err.Error())
	}
}

func bugReport(opts DebugOptions) error {
	infoInstance := &datakitInfo{}

	if err := infoInstance.init(); err != nil {
		return err
	}

	defer func() {
		err := infoInstance.clean()
		if err != nil {
			cp.Warnf("delete tmp file error: %s\n", err.Error())
		}
	}()

	if err := infoInstance.collect(opts); err != nil {
		return err
	}

	if len(infoInstance.errList) > 0 {
		if err := os.WriteFile(filepath.Join(infoInstance.tmpDir, "error.log"),
			[]byte(strings.Join(infoInstance.errList, "\n")), os.ModePerm); err != nil {
			cp.Warnf("write error.log error: %s\n", err.Error())
		}
	}

	var (
		zipPath string
		zipSize int64
		err     error
	)

	zipPath, zipSize, err = infoInstance.compressDir(opts.BugreportTag)
	if err != nil {
		cp.Errorf("compress zip file failed: %s\n", err.Error())
		return err
	}

	bugReportObjectKey := ""
	yy, mm, dd := time.Now().Date()

	if shouldUploadBugReportViaDataway(opts) {
		cp.Infof("uploading %s (size: %d bytes) via dataway...\n", zipPath, zipSize)
		if objectKey, err := uploadBugReportViaDataway(zipPath, opts); err != nil {
			cp.Warnf("upload bug report via dataway failed: %s\n", err.Error())
		} else {
			bugReportObjectKey = objectKey
		}
	} else if shouldUploadBugReportViaOSS(opts) {
		arr := strings.SplitN(opts.BugreportOSS, ":", 4)
		if len(arr) != 4 {
			return fmt.Errorf("object storage info missing, we need format host:bucket:ak:sk")
		}

		// OSS path must use `/' as dir separator. filepath.Join use `\` under windows.
		to := fmt.Sprintf("datakit-bugreport/%s/%s",
			fmt.Sprintf("%d-%02d-%02d", yy, mm, dd),
			cliutils.XID("dkbr_")+".zip")

		oc := &cliutils.OssCli{
			Host:       arr[0],
			PartSize:   512 * 1024 * 1024,
			BucketName: arr[1],
			AccessKey:  arr[2],
			SecretKey:  arr[3],
		}

		if err := oc.Init(); err != nil {
			return fmt.Errorf("init OSS client: %w", err)
		}

		cp.Infof("uploading %s...\n", zipPath)
		if err := oc.Upload(zipPath, to); err != nil {
			return fmt.Errorf("oss upload: %w", err)
		} else {
			bugReportObjectKey = fmt.Sprintf("https://%s.%s/%s", oc.BucketName, oc.Host, to)
		}
	}

	if bugReportObjectKey == "" {
		cp.Infof("bug report saved to local file %s\n", zipPath)
	} else {
		removeUploadedBugReport(zipPath)
		if shouldUploadBugReportViaDataway(opts) {
			cp.Infof(
				"\nbug report upload summary(size: %s):\nlocal file: deleted after successful upload\nobject key:\n%s\n",
				humanize.SI(float64(zipSize), ""),
				bugReportObjectKey,
			)
		} else {
			cp.Infof(
				"\nbug report upload summary(size: %s):\nlocal file: deleted after successful upload\ndownload URL:\n%s\n",
				humanize.SI(float64(zipSize), ""),
				bugReportObjectKey,
			)
		}
	}

	return nil
}
