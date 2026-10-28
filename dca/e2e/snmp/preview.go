// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build integration && (linux || darwin)

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/httpapi"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/cpu"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/disk"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/diskio"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/logging"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/mem"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/net"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/prom"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/swap"
	_ "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/system"
)

// Each supervisor owns only its child process. No OS service is installed,
// stopped or restarted, and the ordinary production action handlers handle all
// configuration, Pipeline, SNMP Profile, stats and log requests.
func runPreviewSupervisor(lifetime time.Duration) {
	must(os.MkdirAll(runRoot, 0o755))
	executable, err := os.Executable()
	must(err)
	args := append([]string{}, os.Args[1:]...)
	for i := range args {
		if i > 0 && args[i-1] == "-component" {
			args[i] = "agent"
		}
	}
	args = append(args, "-preview-child")
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, lifetime)
	defer cancel()
	for ctx.Err() == nil {
		childExecutable := executable
		if previewUpgradeBinary != "" {
			if selected, err := os.ReadFile(filepath.Join(runRoot, "preview-upgraded-binary")); err == nil && string(selected) == previewUpgradeBinary {
				childExecutable = previewUpgradeBinary
			}
		}
		command := exec.CommandContext(ctx, childExecutable, args...)
		command.Stdout = os.Stdout
		command.Stderr = os.Stderr
		err := command.Run()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Errorf("preview child exited: %s", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func writeAgentFixture(preserve bool, path string, content []byte) error {
	if !preserve {
		return os.WriteFile(path, content, 0o600)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := file.Write(content); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func seedPreviewFiles() error {
	logFile := filepath.Join(runRoot, "sample.log")
	files := map[string]string{
		logFile: "level=info service=preview message=local-fixture-ready\n",
		filepath.Join(datakit.ConfdDir, "logging", "preview.conf"): fmt.Sprintf("[[inputs.logging]]\n  logfiles = [%q]\n  source = \"dca-preview\"\n  pipeline = \"preview.p\"\n", logFile),
		filepath.Join(datakit.ConfdDir, "prom", "preview.conf"):    "[[inputs.prom]]\n  urls = [\"http://127.0.0.1:4322/metrics\"]\n  interval = \"30s\"\n",
		filepath.Join(datakit.PipelineDir, "preview.p"):            "add_key(environment, \"local-preview\")\n",
		filepath.Join(datakit.PipelineDir, "logging", "gateway.p"): "add_key(service, \"gateway\")\n",
	}
	for path, content := range files {
		if err := writeAgentFixture(true, path, []byte(content)); err != nil {
			return err
		}
	}
	return nil
}

func connectPreviewAgent(name, listen, displayIP, server string) {
	parsed, err := url.Parse(server)
	if err != nil || parsed.Scheme != "ws" || (parsed.Hostname() != "127.0.0.1" && parsed.Hostname() != "localhost") {
		log.Error("preview DCA server must be a loopback ws URL")
		return
	}
	if !strings.HasPrefix(listen, "127.0.0.1:") || !strings.HasPrefix(displayIP, "127.") {
		log.Fatal("preview endpoints must remain on loopback")
	}
	httpClient := &http.Client{Timeout: 3 * time.Second}
	readMetadata := func() (*ws.DataKit, error) {
		response, err := httpClient.Get("http://" + listen + "/v1/dca/info")
		if err != nil {
			return nil, err
		}
		defer response.Body.Close() //nolint:errcheck
		var body struct {
			Success bool            `json:"success"`
			Content httpapi.DCAInfo `json:"content"`
		}
		if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&body); err != nil {
			return nil, err
		}
		if !body.Success || body.Content.DataKit == nil {
			return nil, fmt.Errorf("agent metadata unavailable")
		}
		dk := body.Content.DataKit
		dk.HostName = name
		dk.IP = displayIP
		dk.WorkspaceUUID = workspace
		dk.URL = "http://" + listen
		dk.Status = ws.StatusRunning
		dk.ConnID = dk.GetConnID(server)
		return dk, nil
	}
	var dk *ws.DataKit
	for attempt := 0; attempt < 120; attempt++ {
		current, err := readMetadata()
		if err == nil {
			dk = current
			break
		}
		select {
		case <-datakit.Exit.Wait():
			return
		case <-time.After(time.Second):
		}
	}
	if dk == nil {
		log.Error("preview metadata timed out")
		return
	}
	handlers := map[string]ws.ActionHandler{}
	for action, handler := range httpapi.HostActionHandlerMap {
		handlers[action] = handler
	}
	handlers[ws.RestartDatakitAction] = ws.GetActionHandler(ws.RestartDatakitAction, func(_ *ws.Client, response *ws.DCAResponse, _ *ws.ActionData, _ *ws.DataKit) {
		appendEvidence("management-actions.jsonl", []byte(fmt.Sprintf("{\"action\":\"restart\",\"host\":%q,\"time\":%q}", name, time.Now().UTC().Format(time.RFC3339Nano))))
		response.SetSuccess()
		go func() {
			time.Sleep(time.Second)
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				log.Errorf("restart preview child: %s", err)
			}
		}()
	})
	if previewUpgradeBinary != "" {
		handlers[ws.UpgradeDatakitAction] = ws.GetActionHandler(ws.UpgradeDatakitAction, func(_ *ws.Client, response *ws.DCAResponse, _ *ws.ActionData, _ *ws.DataKit) {
			// This opt-in fixture swaps real preview processes. It deliberately
			// does not invoke the production installer or alter any OS service.
			if err := selectPreviewUpgradeBinary(); err != nil {
				response.SetError(&ws.ResponseError{Code: 500, ErrorCode: "preview.upgrade.failed", ErrorMsg: err.Error()})
				return
			}
			appendEvidence("management-actions.jsonl", []byte(fmt.Sprintf("{\"action\":\"upgrade\",\"mode\":\"isolated-binary-swap\",\"from\":%q,\"host\":%q,\"time\":%q}", previewBuildVersion, name, time.Now().UTC().Format(time.RFC3339Nano))))
			response.SetSuccess()
			go func() {
				time.Sleep(time.Second)
				if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
					log.Errorf("upgrade preview child: %s", err)
				}
			}()
		})
	}
	client, err := ws.NewClient(ws.WithWebsocketAddress(server), ws.WithDataKit(dk), ws.WithActionHandlers(handlers), ws.WithHeartbeatInterval(5*time.Second))
	must(err)
	client.Start()
	defer client.Stop()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-datakit.Exit.Wait():
			return
		case <-ticker.C:
			current, err := readMetadata()
			if err != nil {
				log.Warnf("refresh preview metadata: %s", err)
				continue
			}
			client.SetDatakit(current)
			if err := client.SendMessage(&ws.WebsocketMessage{Action: ws.UpdateDatakit, Data: ws.ActionData{Body: string(current.Bytes())}}); err != nil {
				log.Warnf("push preview metadata: %s", err)
			}
		}
	}
}

func selectPreviewUpgradeBinary() error {
	target, err := filepath.Abs(previewUpgradeBinary)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(runRoot, target)
	if err != nil || rel == ".." || filepath.IsAbs(rel) || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("preview upgrade binary must be inside the isolated root")
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil || resolved != target {
		return fmt.Errorf("preview upgrade binary must be a local regular file")
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("preview upgrade binary is not executable")
	}
	return os.WriteFile(filepath.Join(runRoot, "preview-upgraded-binary"), []byte(previewUpgradeBinary), 0o600)
}
