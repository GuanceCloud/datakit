// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build windows

package windowsremote

import (
	"context"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi"
)

func newWMIServer(ip string, cfg *WmiConfig) wmiServer {
	return &winServer{ip: ip, user: cfg.Auth.Username, pw: cfg.Auth.Password, ctx: cfg.ctx, tags: cfg.extraTags, logs: logCursor{since: time.Now().Add(-time.Minute).Truncate(time.Second)}}
}

func initWmiClient(ctx context.Context, ip, user, pw string) (*wmi.SWbemServices, error) {
	// wbemConnectFlagUseMaxWait (128) also bounds connection establishment in WMI itself.
	service, err := wmi.InitializeSWbemServicesContext(ctx, &wmi.Client{AllowMissingFields: true},
		[]interface{}{ip, "root\\cimv2", user, pw, "", "", 128})
	if err != nil {
		wmiConnCount.WithLabelValues("err").Inc()
		return nil, err
	}
	wmiConnCount.WithLabelValues("ok").Inc()
	return service, nil
}
