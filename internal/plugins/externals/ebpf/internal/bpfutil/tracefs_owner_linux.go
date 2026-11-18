// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package bpfutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
)

type traceFSRemoval struct {
	control, prefix string
	event           ebpflifecycle.Event
}

func (r *traceFSRemoval) Close() error {
	if r.event.Control == "" {
		event, err := ebpflifecycle.FindOwnProbe(r.control, r.prefix)
		if err != nil || event.Control == "" {
			return err
		}
		r.event = event
	}
	err := ebpflifecycle.RemoveOwnProbe(r.event)
	var pathErr *os.PathError
	if errors.As(err, &pathErr) && pathErr.Path == r.event.Control && pathErr.Op == "verify" {
		r.event = ebpflifecycle.Event{}
	}
	return err
}

func failedTraceFSRemoval(err error, prefix string) *traceFSRemoval {
	var pathErr *os.PathError
	if prefix == "" || !errors.As(err, &pathErr) || (pathErr.Op != "open" && pathErr.Op != "write") {
		return nil
	}
	// Reaching a tracefs control operation means the SDK already closed its
	// perf FD and discarded the event ID. Resolve only this attachment.
	switch filepath.Base(pathErr.Path) {
	case "kprobe_events", "uprobe_events":
		return &traceFSRemoval{control: pathErr.Path, prefix: prefix}
	}
	return nil
}

var traceFSSequence atomic.Uint64

func (probe *attachedProbe) newTraceFSPrefix() (string, error) {
	prefix, err := probeTraceFSPrefix(probe.TraceFSPrefix)
	if err != nil {
		return "", err
	}
	prefix += "_" + strconv.FormatUint(traceFSSequence.Add(1), 36)
	if len(prefix)+17 > 63 {
		return "", errors.New("tracefs attachment prefix too long")
	}
	probe.traceFSPrefix = prefix
	return prefix, nil
}

// TraceFSOwnerPrefix is also used to scope netflow's probe-loss accounting.
func TraceFSOwnerPrefix(component string) string {
	owner, err := ebpflifecycle.CurrentOwner()
	if err != nil {
		return ""
	}
	prefix, _ := owner.Prefix(component)
	return prefix
}

func probeTraceFSPrefix(requested string) (string, error) {
	owner, err := ebpflifecycle.CurrentOwner()
	if err != nil {
		return "", fmt.Errorf("tracefs owner: %w", err)
	}
	if requested == "" {
		return owner.Prefix("bpf")
	}
	// Existing callers may pass an owner prefix for loss accounting. Accept
	// only our own identity, never another process's or an arbitrary prefix.
	if i := strings.LastIndexByte(requested, '_'); i >= 0 {
		prefix, err := owner.Prefix(requested[i+1:])
		if err == nil && prefix == requested {
			return prefix, nil
		}
	}
	return owner.Prefix(requested)
}
