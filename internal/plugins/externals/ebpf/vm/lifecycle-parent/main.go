// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// lifecycle-parent runs a real collector with the production parent lifeline.
// It is a disposable-VM fixture: killing it must stop the collector via EOF.
package main

import (
	"fmt"
	"os"
	"os/exec"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ebpflifecycle"
)

func main() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	cmd := exec.Command(os.Args[1], os.Args[2:]...) //nolint:gosec
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	parent, child, err := ebpflifecycle.ParentPipe(cmd)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer parent.Close() //nolint:errcheck
	if err := cmd.Start(); err != nil {
		child.Close()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	} //nolint:errcheck
	child.Close() //nolint:errcheck
	fmt.Fprintf(os.Stdout, "COLLECTOR_PID=%d\n", cmd.Process.Pid)
	if err := cmd.Wait(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
