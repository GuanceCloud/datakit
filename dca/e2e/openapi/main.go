// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build integration && (linux || darwin)

// This harness runs production DCA, DK and upgrader code in separate processes.
// Only platform services and the OS service manager are local fixtures.
package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/kardianos/service"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/datakit/core"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/server"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/cpu"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/disk"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/hostobject"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/mem"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmprefiles"
	dkservice "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/service"
)

func main() {
	component := flag.String("component", "", "dca, agent, legacy-agent or upgrader")
	root := flag.String("root", "", "isolated component directory")
	listen := flag.String("listen", "", "loopback HTTP listen address")
	fixture := flag.String("fixture", "", "loopback HTTP fixture origin")
	consoleWeb := flag.String("console-web", "", "real console web origin for platform integration")
	staticBase := flag.String("static-base", "", "release metadata origin for the preview")
	dca := flag.String("dca", "", "loopback DCA websocket URL")
	node := flag.String("node", "", "local node identifier")
	flag.Parse()
	if *root == "" || !filepath.IsAbs(*root) {
		fail(fmt.Errorf("absolute -root required"))
	}
	fail(os.MkdirAll(*root, 0o700))
	fail(os.Chdir(*root))
	fail(logger.InitRoot(&logger.Option{Path: filepath.Join(*root, *component+".log"), Level: "debug"}))
	switch *component {
	case "dca":
		if !strings.HasPrefix(*listen, "127.0.0.1:") {
			fail(fmt.Errorf("loopback listener required"))
		}
		fail(os.MkdirAll("public", 0o700))
		if _, err := os.Stat("public/index.html"); os.IsNotExist(err) {
			fail(os.WriteFile("public/index.html", []byte("Local OpenAPI test"), 0o600))
		} else {
			fail(err)
		}
		_, port, ok := strings.Cut(*listen, ":")
		if !ok {
			fail(fmt.Errorf("invalid listen address"))
		}
		web := *fixture
		if *consoleWeb != "" {
			web = *consoleWeb
		}
		metadata := *fixture
		if *staticBase != "" {
			metadata = *staticBase
		}
		fail(server.Start(&server.ServerOptions{HTTPPort: port, HTTPListen: *listen, PromListen: "127.0.0.1:0", OpenAPIToken: os.Getenv("DCA_OPENAPI_TOKEN"),
			ConsoleAPIURL: *fixture, ConsoleWebURL: web, StaticBaseURL: metadata, LoginURL: os.Getenv("DCA_LOGIN_URL"), DocURL: os.Getenv("DCA_DOC_URL"), DBPath: filepath.Join(*root, "dca.sqlite")}))
	case "legacy-agent":
		runLegacyAgent(*dca, *node)
	case "agent":
		if !strings.HasPrefix(*listen, "127.0.0.1:") || !strings.HasPrefix(*dca, "ws://127.0.0.1:") || !strings.HasPrefix(*fixture, "http://127.0.0.1:") {
			fail(fmt.Errorf("all endpoints must be loopback"))
		}
		work := filepath.Join(*root, "agent")
		datakit.SetWorkDir(work)
		fail(os.MkdirAll(work, 0o700))
		fail(os.Setenv("DK_DEBUG_WORKDIR", work))
		fail(os.Setenv("DK_DEBUG_MAX_RUN_DURATION", "2h"))
		fail(os.Setenv("ENV_HOSTNAME", *node))
		fail(snmprefiles.ReleaseFiles())
		cfg := config.DefaultConfig()
		cfg.Environments["ENV_HOSTNAME"] = *node
		cfg.GlobalHostTags = map[string]string{"e2e_node": *node}
		cfg.DefaultEnabledInputs = []string{}
		cfg.EnablePProf = false
		cfg.HTTPAPI.Listen = *listen
		cfg.Logging.Log = filepath.Join(work, "datakit.log")
		cfg.Logging.ErrorLog = filepath.Join(work, "error.log")
		cfg.Logging.GinLog = filepath.Join(work, "gin.log")
		cfg.Logging.Level = "debug"
		cfg.ResourceLimitOptions.Enable = false
		cfg.Dataway.URLs = []string{*fixture + "?token=openapi-e2e-local"}
		if privateFile := os.Getenv("DCA_E2E_DATAWAY_FILE"); privateFile != "" {
			value, err := os.ReadFile(privateFile)
			fail(err)
			address := strings.TrimSpace(string(value))
			parsed, err := url.Parse(address)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || parsed.Query().Get("token") == "" {
				fail(fmt.Errorf("invalid Dataway URL in private test configuration"))
			}
			cfg.Dataway.URLs = []string{address}
		} else {
			cfg.Dataway.ContentEncoding = "v1"
			cfg.Dataway.Compression = ""
			cfg.Dataway.GZip = false
		}
		cfg.Dataway.WAL.Workers = 1
		cfg.Dataway.NTP.Enable = false
		cfg.DCAConfig.Enable = true
		cfg.DCAConfig.WebsocketServer = *dca
		config.Cfg = cfg
		fail(os.WriteFile(datakit.MainConfPath, []byte(cfg.String()), 0o600))
		fail(core.Start("2.99.0-openapi-e2e", "", "false", "false", false))
	case "upgrader":
		u, err := url.Parse(*fixture)
		if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || *node == "" {
			fail(fmt.Errorf("invalid local supervisor URL"))
		}
		datakit.SetWorkDir(filepath.Join(*root, "agent"))
		// This override exists only in the integration harness. Production
		// upgrader restart logic calls an isolated subprocess supervisor,
		// never systemd/launchd or an installed host service.
		service.ChooseSystem(&fixtureSystem{base: *fixture, node: *node})
		upgrader.MainConfigFile = filepath.Join(*root, "upgrader.conf")
		fail(os.WriteFile(upgrader.MainConfigFile, []byte(fmt.Sprintf("datakit_api_listen = %q\n[logging]\nlog = %q\nlevel = \"debug\"\n", *listen, filepath.Join(*root, "upgrader.log"))), 0o600))
		upgrader.DebugRun()
	default:
		fail(fmt.Errorf("unknown component"))
	}
}

func fail(err error) {
	if err != nil {
		panic(err)
	}
}

type fixtureSystem struct{ base, node string }

func (*fixtureSystem) String() string    { return "isolated-openapi-e2e" }
func (*fixtureSystem) Detect() bool      { return true }
func (*fixtureSystem) Interactive() bool { return true }
func (s *fixtureSystem) New(_ service.Interface, cfg *service.Config) (service.Service, error) {
	if cfg.Name != dkservice.Name() {
		return nil, fmt.Errorf("only the isolated DataKit child may be managed")
	}
	return &fixtureService{base: s.base, node: s.node}, nil
}

type fixtureService struct{ base, node string }

func (*fixtureService) Platform() string { return "isolated-openapi-e2e" }
func (s *fixtureService) String() string { return s.node }
func (*fixtureService) Run() error       { return fmt.Errorf("OS services are disabled in this harness") }
func (*fixtureService) Install() error   { return fmt.Errorf("OS services are disabled in this harness") }
func (*fixtureService) Uninstall() error {
	return fmt.Errorf("OS services are disabled in this harness")
}
func (*fixtureService) Logger(chan<- error) (service.Logger, error) {
	return nil, fmt.Errorf("OS logging is disabled")
}
func (*fixtureService) SystemLogger(chan<- error) (service.Logger, error) {
	return nil, fmt.Errorf("OS logging is disabled")
}
func (s *fixtureService) Start() error { _, err := s.call("start"); return err }
func (s *fixtureService) Stop() error  { _, err := s.call("stop"); return err }
func (s *fixtureService) Restart() error {
	if err := s.Stop(); err != nil {
		return err
	}
	return s.Start()
}
func (s *fixtureService) Status() (service.Status, error) {
	state, err := s.call("status")
	if err != nil {
		return service.StatusUnknown, err
	}
	if state == "running" {
		return service.StatusRunning, nil
	}
	return service.StatusStopped, nil
}

func (s *fixtureService) call(action string) (string, error) {
	client := http.Client{Timeout: 25 * time.Second}
	req, err := http.NewRequest(http.MethodPost, s.base+"/__supervisor/"+url.PathEscape(s.node)+"/"+action, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("local supervisor returned %d", resp.StatusCode)
	}
	return string(body), err
}
