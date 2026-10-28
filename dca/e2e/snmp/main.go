// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build integration && (linux || darwin)

// This opt-in harness runs production DCA and DataKit code against a local
// Console/Dataway fixture and a UDP SNMP device. No product routes are mocked.
package main

import (
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/gosnmp/gosnmp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/datakit/core"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/server"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp"
)

const workspace = "wksp_snmp_e2e"

var (
	filesMu              sync.Mutex
	runRoot              string
	log                  = logger.DefaultSLogger("snmp-e2e")
	previewBuildVersion  = "1.99.0-e2e"
	previewUpgradeBinary string
)

func main() {
	root := flag.String("root", "", "new isolated directory for this run (must not exist)")
	web := flag.String("web", "", "absolute path to the production DCA web build")
	component := flag.String("component", "control", "control, agent, upgrader, or preview (isolated managed child)")
	previewServer := flag.String("preview-server", "ws://127.0.0.1:4320/ws", "loopback DCA server for preview instances")
	hostName := flag.String("host-name", "snmp-e2e-host", "logical hostname for this local DataKit")
	apiListen := flag.String("api-listen", "127.0.0.1:19529", "loopback DataKit HTTP address")
	displayIP := flag.String("display-ip", "127.0.0.1", "logical loopback address shown in the preview")
	tags := flag.String("tags", "", "comma-separated preview host tags")
	collectors := flag.String("collectors", "", "additional local system collectors")
	duration := flag.Duration("duration", 8*time.Hour, "maximum preview lifetime")
	previewChild := flag.Bool("preview-child", false, "internal isolated preview child")
	hostChannel := flag.Bool("host-channel", false, "use a separate real dk_upgrader for the agent WebSocket")
	resumeControl := flag.Bool("resume-control", false, "restart control using an existing harness database")
	flag.StringVar(&previewUpgradeBinary, "preview-upgrade-binary", "", "isolated preview replacement binary inside the preview root")
	flag.Parse()
	if *root == "" {
		log.Fatalf("-root is required")
	}
	var err error
	runRoot, err = filepath.Abs(*root)
	must(err)
	if *component == "preview" {
		runPreviewSupervisor(*duration)
		return
	}
	if *component == "control" {
		if *web == "" {
			log.Fatalf("-web is required for control")
		}
		if *resumeControl {
			info, err := os.Stat(filepath.Join(runRoot, "dca.sqlite"))
			must(err)
			if !info.Mode().IsRegular() {
				log.Fatalf("resume requires an existing harness database")
			}
		} else {
			must(os.Mkdir(runRoot, 0o755))
		}
		must(copyBuild(*web, filepath.Join(runRoot, "public")))
		must(os.Chdir(runRoot))
		go startFixture()
		go startSNMP()
		log.Infof("E2E root: %s; login: http://127.0.0.1:4320/sso/login?code=manager", runRoot)
		must(server.Start(&server.ServerOptions{HTTPPort: "4320", PromListen: "127.0.0.1:4322",
			ConsoleAPIURL: "http://127.0.0.1:4321", ConsoleWebURL: "http://127.0.0.1:4321",
			StaticBaseURL: "http://127.0.0.1:4321", DBPath: filepath.Join(runRoot, "dca.sqlite")}))
		return
	}
	if *component != "agent" && *component != "upgrader" {
		log.Fatalf("invalid -component")
	}
	must(os.Chdir(runRoot))
	dkRoot := filepath.Join(runRoot, "agent")
	datakit.SetWorkDir(dkRoot)
	if *component == "upgrader" {
		upgrader.MainConfigFile = filepath.Join(runRoot, "upgrader.conf")
		must(os.WriteFile(upgrader.MainConfigFile, []byte(fmt.Sprintf("datakit_api_listen = \"127.0.0.1:19529\"\n[logging]\nlog = %q\nlevel = \"debug\"\n", filepath.Join(runRoot, "upgrader.log"))), 0o600))
		upgrader.DebugRun()
		return
	}
	must(os.Setenv("DK_DEBUG_WORKDIR", dkRoot))
	must(os.Setenv("DK_DEBUG_MAX_RUN_DURATION", "2h"))
	if *previewChild {
		must(os.Setenv("DK_DEBUG_MAX_RUN_DURATION", duration.String()))
	}
	must(os.Setenv("ENV_HOSTNAME", *hostName))

	cfg := config.DefaultConfig()
	cfg.Environments["ENV_HOSTNAME"] = *hostName
	cfg.GlobalHostTags = config.ParseGlobalTags(*tags)
	if *collectors != "" {
		cfg.DefaultEnabledInputs = strings.Split(*collectors, ",")
	}
	cfg.EnablePProf = false
	cfg.HTTPAPI.Listen = *apiListen
	cfg.Logging.Log = filepath.Join(dkRoot, "datakit.log")
	cfg.Logging.ErrorLog = filepath.Join(dkRoot, "error.log")
	cfg.Logging.GinLog = filepath.Join(dkRoot, "gin.log")
	cfg.Logging.Level = "debug"
	cfg.ResourceLimitOptions.Enable = false
	cfg.Dataway.URLs = []string{"http://127.0.0.1:4321?token=e2e-local"}
	cfg.Dataway.ContentEncoding = "v1"
	cfg.Dataway.Compression = ""
	cfg.Dataway.GZip = false
	cfg.Dataway.WAL.Workers = 1
	cfg.Dataway.NTP.Enable = false
	if *hostChannel {
		cfg.DCAConfig.Enable = true
		cfg.DCAConfig.WebsocketServer = "ws://127.0.0.1:4320/ws"
	}
	config.Cfg = cfg
	must(writeAgentFixture(*previewChild, datakit.MainConfPath, []byte(cfg.String())))
	must(os.MkdirAll(filepath.Join(datakit.ConfdDir, "snmp"), 0o755))
	must(writeAgentFixture(*previewChild, filepath.Join(datakit.ConfdDir, "snmp", "snmp.conf"), []byte(`[[inputs.snmp]]
  snmp_version = 2
  port = 11611
  v2_community_string = "e2e-public"
  specific_devices = ["127.0.0.1"]
  metric_interval = "2s"
  object_interval = "10s"
  workers = 1
  election = false
`)))
	if *previewChild {
		must(seedPreviewFiles())
	}

	if !*hostChannel {
		if *previewChild {
			go connectPreviewAgent(*hostName, *apiListen, *displayIP, *previewServer)
		} else {
			go connectAgent()
		}
	}
	log.Infof("E2E DataKit root: %s", dkRoot)
	must(core.Start(previewBuildVersion, "", "false", "false", false))
}

func must(err error) {
	if err != nil {
		log.Fatalf("%v", err)
	}
}

func appendEvidence(name string, content []byte) {
	filesMu.Lock()
	defer filesMu.Unlock()
	f, err := os.OpenFile(filepath.Join(runRoot, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		log.Errorf("open evidence: %v", err)
		return
	}
	if _, err := f.Write(append(content, '\n')); err != nil {
		log.Errorf("write evidence: %v", err)
	}
	if err := f.Close(); err != nil {
		log.Errorf("close evidence: %v", err)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Errorf("encode response: %v", err)
	}
}

func startFixture() {
	must((&http.Server{Addr: "127.0.0.1:4321", Handler: newFixtureHandler(), ReadHeaderTimeout: 5 * time.Second}).ListenAndServe())
}

func newFixtureHandler() http.Handler {
	var expiredManager atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path == "/__e2e__/expire-session" {
			if r.Method != http.MethodPost {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			expiredManager.Store(true)
			writeJSON(w, map[string]any{"success": true})
			return
		}
		if path == "/integration/dca" {
			http.Redirect(w, r, "http://127.0.0.1:4320/sso/login?code=manager", http.StatusFound)
			return
		}
		if strings.HasPrefix(path, "/api/v1/") && path != "/api/v1/auth-token/get" &&
			r.Header.Get("X-FT-Auth-Token") == "e2e-manager" && expiredManager.Load() {
			writeJSON(w, map[string]any{"code": 401, "success": false, "errorCode": "ft.AuthTokenFailed"})
			return
		}
		if strings.HasPrefix(path, "/v1/write/") {
			var reader io.Reader = r.Body
			if r.Header.Get("Content-Encoding") == "gzip" {
				z, err := gzip.NewReader(r.Body)
				if err != nil {
					http.Error(w, err.Error(), 400)
					return
				}
				defer z.Close() //nolint:errcheck
				reader = z
			}
			body, err := io.ReadAll(io.LimitReader(reader, 8*1024*1024))
			if err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			appendEvidence("uploads.log", []byte(fmt.Sprintf("%s %s\n%s", time.Now().UTC().Format(time.RFC3339Nano), path, body)))
			writeJSON(w, map[string]any{"code": 200, "success": true})
			return
		}
		if path == "/datakit/version" || path == "/datakit-v2/version" {
			version := "1.99.0-e2e"
			line := "v1"
			if strings.Contains(path, "-v2") {
				version = "2.99.0-e2e"
				line = "v2"
			}
			// Official-release regressions pin the UI metadata to the versions
			// read from the official source, independently of preview builds.
			if data, err := os.ReadFile(filepath.Join(runRoot, "release-versions.json")); err == nil {
				versions := map[string]string{}
				if err := json.Unmarshal(data, &versions); err == nil && versions[line] != "" {
					version = versions[line]
				}
			}
			if _, err := io.WriteString(w, fmt.Sprintf("{\"version\":%q}", version)); err != nil {
				log.Errorf("version: %v", err)
			}
			return
		}
		// Dataway returns the pull document directly. A Console API envelope would
		// otherwise be accepted as empty filters and persisted verbatim to .pull.
		if path == "/v1/datakit/pull" {
			writeJSON(w, map[string]any{"filters": map[string][]string{}, "pull_interval": int64(30 * time.Second), "remote_pipelines": nil})
			return
		}
		var content any = map[string]any{}
		status, success := 200, true
		switch path {
		case "/api/v1/auth-token/get":
			code := r.URL.Query().Get("auth_code")
			if code == "manager" {
				expiredManager.Store(false)
			}
			if code != "manager" && code != "viewer" {
				status, success = 401, false
			}
			content = map[string]any{"token": "e2e-" + code, "workspaceUUID": workspace}
		case "/api/v1/workspace/account/permissions":
			token := r.Header.Get("X-FT-Auth-Token")
			permissions := []string{}
			if token == "e2e-manager" {
				permissions = []string{"dca.*"}
			}
			if token != "e2e-manager" && token != "e2e-viewer" {
				status, success = 401, false
			}
			content = map[string]any{"permissions": permissions, "role": "customRole", "roles": []string{"customRole"}}
		case "/api/v1/workspace/current":
			content = map[string]any{"uuid": workspace, "name": "SNMP E2E 本地空间", "wsName": "SNMP E2E 本地空间"}
		case "/api/v1/workspace/query_list":
			content = map[string]any{"data": []any{map[string]any{"uuid": workspace, "name": "SNMP E2E 本地空间"}}}
		case "/api/v1/account/current":
			content = map[string]any{"name": "E2E Manager", "username": "e2e", "uuid": "acnt_e2e", "extend": map[string]any{"isAdmin": false, "role": "customRole", "permissions": []string{"dca.*"}}}
		case "/v1/workspace", "/v1/workspace/query":
			content = []any{map[string]any{"token": map[string]any{"ws_uuid": workspace}}}
		default:
			http.NotFound(w, r)
			return
		}
		result := map[string]any{"code": status, "success": success, "content": content}
		if !success {
			result["errorCode"] = "auth.failed"
		}
		writeJSON(w, result)
	})
	return mux
}

func connectAgent() {
	client := &http.Client{Timeout: time.Second}
	for i := 0; i < 120; i++ {
		resp, err := client.Get("http://127.0.0.1:19529/v1/ping")
		if err == nil {
			must(resp.Body.Close())
			break
		}
		time.Sleep(time.Second)
	}
	dk := &ws.DataKit{HostName: "snmp-e2e-host", OS: runtime.GOOS, Arch: runtime.GOARCH,
		IP: "127.0.0.1", Version: "1.99.0-e2e", WorkspaceUUID: workspace, RunTimeID: datakit.RuntimeID,
		Status: ws.StatusRunning, RunMode: "normal", UsageCores: 1, StartTime: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(),
		URL: "http://127.0.0.1:19529", DataKitRuntimeInfo: ws.DataKitRuntimeInfo{InstallDir: datakit.InstallDir,
			ConfdDir: datakit.ConfdDir, DataDir: datakit.DataDir, PipelineDir: datakit.PipelineDir,
			Log: filepath.Join(datakit.InstallDir, "datakit.log"), GlobalHostTags: map[string]string{"host": "snmp-e2e-host"}}}
	dk.ConnID = dk.GetConnID("ws://127.0.0.1:4320/ws")
	c, err := ws.NewClient(ws.WithWebsocketAddress("ws://127.0.0.1:4320/ws"), ws.WithDataKit(dk),
		ws.WithActionHandlers(httpapi.HostActionHandlerMap), ws.WithHeartbeatInterval(5*time.Second))
	must(err)
	c.Start()
	<-datakit.Exit.Wait()
	c.Stop()
}

func startSNMP() {
	addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:11611")
	must(err)
	conn, err := net.ListenUDP("udp", addr)
	must(err)
	parser := &gosnmp.GoSNMP{Version: gosnmp.Version2c, Community: "e2e-public"}
	buffer := make([]byte, 65535)
	for {
		n, peer, err := conn.ReadFromUDP(buffer)
		if err != nil {
			log.Errorf("SNMP read: %v", err)
			return
		}
		packet, err := parser.SnmpDecodePacket(buffer[:n])
		if err != nil {
			log.Errorf("SNMP decode: %v", err)
			continue
		}
		oids := []string{}
		for i := range packet.Variables {
			oid := packet.Variables[i].Name
			oids = append(oids, oid)
			pdu := gosnmp.SnmpPDU{Name: oid, Type: gosnmp.NoSuchObject}
			if packet.PDUType != gosnmp.GetRequest {
				pdu.Type = gosnmp.EndOfMibView
			} else {
				switch oid {
				case ".1.3.6.1.2.1.1.1.0":
					pdu.Type, pdu.Value = gosnmp.OctetString, "Local SNMP E2E device"
				case ".1.3.6.1.2.1.1.2.0":
					pdu.Type, pdu.Value = gosnmp.ObjectIdentifier, ".1.3.6.1.4.1.987654321.1"
				case ".1.3.6.1.2.1.1.3.0":
					pdu.Type, pdu.Value = gosnmp.TimeTicks, uint32(123400)
				case ".1.3.6.1.2.1.1.5.0":
					pdu.Type, pdu.Value = gosnmp.OctetString, "snmp-e2e-device"
				case ".1.3.6.1.4.1.987654321.1.0":
					pdu.Type, pdu.Value = gosnmp.Integer, 42
				case ".1.3.6.1.4.1.987654321.2.0":
					pdu.Type, pdu.Value = gosnmp.Integer, 84
				}
			}
			packet.Variables[i] = pdu
		}
		packet.PDUType, packet.Error, packet.ErrorIndex = gosnmp.GetResponse, gosnmp.NoError, 0
		reply, err := packet.MarshalMsg()
		if err != nil {
			log.Errorf("SNMP encode: %v", err)
			continue
		}
		if _, err := conn.WriteToUDP(reply, peer); err != nil {
			log.Errorf("SNMP reply: %v", err)
		}
		evidence, err := json.Marshal(map[string]any{"at": time.Now().UTC().Format(time.RFC3339Nano), "oids": oids})
		if err == nil {
			appendEvidence("snmp-requests.jsonl", evidence)
		}
	}
}

func copyBuild(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(destination, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("unexpected non-regular web asset: %s", path)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, content, 0o644)
	})
}
