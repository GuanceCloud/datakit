// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build integration && (linux || darwin)

package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

// Simulates the old metadata protocol, not a full SNMP collector process.
func runLegacyAgent(address, name string) {
	if !strings.HasPrefix(address, "ws://127.0.0.1:") || name == "" {
		fail(fmt.Errorf("local legacy simulator endpoint and name required"))
	}
	dk := &ws.DataKit{ConnID: name, RunTimeID: name + "-runtime", HostName: name, WorkspaceUUID: "wksp_openapi_e2e",
		OS: "linux", Arch: "amd64", Version: "legacy-metadata-simulator", Status: ws.StatusRunning, StartTime: time.Now().UnixMilli()}
	client, err := ws.NewClient(ws.WithWebsocketAddress(address), ws.WithDataKit(dk), ws.WithHeartbeatInterval(time.Second),
		ws.WithActionHandlers(map[string]ws.ActionHandler{ws.GetDatakitStatsAction: ws.GetActionHandler(ws.GetDatakitStatsAction,
			func(_ *ws.Client, response *ws.DCAResponse, _ *ws.ActionData, _ *ws.DataKit) {
				response.Success = true
				response.Code = 200
				response.Content = map[string]any{"enabled_input_list": map[string]any{"snmp": map[string]int{"instances": 1}}}
			})}))
	fail(err)
	client.Start()
	defer client.Stop()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	defer signal.Stop(stop)
	<-stop
}
