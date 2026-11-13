// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build !windows

package windowsremote

import (
	"context"
	"fmt"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/windowsremote/wmi"
)

func newWMIServer(string, *WmiConfig) wmiServer { return nil }

func initWmiClient(context.Context, string, string, string) (*wmi.SWbemServices, error) {
	return nil, fmt.Errorf("WMI requires Windows")
}
