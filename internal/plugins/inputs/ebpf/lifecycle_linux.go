// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpf

import (
	"context"
	"strings"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/external"
)

func configureLifecycle(input *external.Input) {
	input.ParentLifeline = true
	input.FailedExitCleanup = func(pid int) func() error {
		var hostProc string
		for _, env := range input.Envs {
			if value, ok := strings.CutPrefix(env, "HOST_PROC="); ok {
				hostProc = value
			}
		}
		owner, err := ebpflifecycle.ChildOwner(pid, hostProc)
		if err != nil {
			l.Debugf("eBPF child PID %d owner unavailable; defer recovery to startup: %v", pid, err)
			return nil
		}
		return func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := ebpflifecycle.Recover(ctx, ebpflifecycle.Options{Apply: true, Owner: &owner,
				Progress: func(report ebpflifecycle.Report) { l.Infof("eBPF child PID %d recovery: %s", pid, report) },
			})
			return err
		}
	}
}
