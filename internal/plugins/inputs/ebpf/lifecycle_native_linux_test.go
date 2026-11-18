// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpf

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/external"
)

func TestNativeParentRecoversOnlyExitedChild(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_LIFECYCLE") != "1" {
		t.Skip("disposable native kernel only")
	}
	control := "/sys/kernel/tracing/kprobe_events"
	suffix := fmt.Sprintf("%016x", os.Getpid())
	child := exec.Command("/bin/busybox", "sleep", "30")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if child.ProcessState == nil {
			_ = child.Process.Kill()
			_ = child.Wait()
		}
	})
	owner, err := ebpflifecycle.ChildOwner(child.Process.Pid, "/proc")
	if err != nil {
		t.Fatal(err)
	}
	prefix, err := owner.Prefix("bpf")
	if err != nil {
		t.Fatal(err)
	}
	owner.StartTime++
	otherPrefix, err := owner.Prefix("bpf")
	if err != nil {
		t.Fatal(err)
	}
	target := prefix + "_" + suffix + "/child"
	keep := []string{
		otherPrefix + "_" + suffix + "/different_incarnation",
		"dknf_4194304_" + suffix + "/old_net",
		"datakit_api_order_" + suffix + "/old_api",
		"ebpf_" + suffix + "/keep_unknown",
	}
	write := func(line string) {
		file, err := os.OpenFile(control, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := file.WriteString(line + "\n")
		closeErr := file.Close()
		if writeErr != nil || closeErr != nil {
			t.Fatal(writeErr, closeErr)
		}
	}
	for _, id := range append(keep, target) {
		write("p:" + id + " tcp_recvmsg")
	}
	t.Cleanup(func() {
		for _, id := range keep {
			write("-:" + id)
		}
	})
	input := &external.Input{Envs: []string{"HOST_PROC=/proc"}}
	configureLifecycle(input)
	cleanup := input.FailedExitCleanup(child.Process.Pid)
	if cleanup == nil {
		t.Fatal("failed to capture child identity")
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err == nil {
		t.Fatal("expected killed child")
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(control)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range keep {
		if !strings.Contains(string(data), id) {
			t.Fatal("parent deleted outside child ownership", id)
		}
	}
	if strings.Contains(string(data), target) {
		t.Fatal("parent left exited child's event")
	}
}
