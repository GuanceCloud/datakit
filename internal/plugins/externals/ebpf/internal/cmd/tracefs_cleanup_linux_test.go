// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package cmd

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCleanupCommand(args []string, out io.Writer) error {
	root := NewRootCmd()
	root.SetOut(out)
	root.SetErr(out)
	root.SetArgs(append([]string{"tracefs-cleanup"}, args...))
	return root.Execute()
}

func TestScopeRequiredBeforeApply(t *testing.T) {
	for _, pattern := range []string{"", "*", "**", "?*", "[a-zA-Z_]*", "[!a-z]*"} {
		for _, flag := range []string{"--group", "--event"} {
			var out bytes.Buffer
			err := runCleanupCommand([]string{"--tracefs", t.TempDir(), "--apply", flag, pattern}, &out)
			if err == nil || !strings.Contains(err.Error(), "requires a specific") {
				t.Fatalf("unscoped apply must fail before inventory: %s %q: %v %s", flag, pattern, err, out.String())
			}
		}
	}
	for _, args := range [][]string{{"--group", "[bad"}, {"--apply", "--group", "*", "--event", "*"}} {
		var out bytes.Buffer
		if err := runCleanupCommand(args, &out); err == nil {
			t.Fatalf("invalid selection accepted: %v", args)
		}
	}
}

func TestLiteralIdentifierScope(t *testing.T) {
	for _, pattern := range []string{"foreign_tool", "ebpf_*", "*profiler*", "r_udp_*", "[a-z]dk*", `\d*`} {
		if !hasLiteralIdentifier(pattern) {
			t.Errorf("literal scope rejected: %q", pattern)
		}
	}
	for _, pattern := range []string{"", "*", "**", "?*", "[a-zA-Z_]*", `[\]a]*`, `\[*`} {
		if hasLiteralIdentifier(pattern) {
			t.Errorf("wildcard-only scope accepted: %q", pattern)
		}
	}
}

func TestForeignPreviewBoundedAndRegularFileNeverWritten(t *testing.T) {
	root := t.TempDir()
	var definitions strings.Builder
	for i := range 40 {
		fmt.Fprintf(&definitions, "p:foreign_tool/probe_%d tcp_recvmsg\n", i)
	}
	control := filepath.Join(root, "kprobe_events")
	if err := os.WriteFile(control, []byte(definitions.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runCleanupCommand([]string{"--tracefs", root, "--group", "foreign_*"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "preview capped at 20") || !strings.Contains(out.String(), "Read-only") {
		t.Fatal(out.String())
	}
	// Event directories can be faked, but a regular control is never writable
	// through this tool: the shared deletion path verifies its actual filesystem.
	base := filepath.Join(root, "events/foreign_tool/probe_0")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "enable"), []byte("0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	err := runCleanupCommand([]string{"--tracefs", root, "--group", "foreign_tool", "--event", "probe_0", "--apply"}, &out)
	if err == nil || !strings.Contains(out.String(), "failed=1") {
		t.Fatalf("regular control reported successful deletion: %v %s", err, out.String())
	}
	got, err := os.ReadFile(control)
	if err != nil || string(got) != definitions.String() {
		t.Fatal("control was modified", err)
	}
}

func TestEnabledSelectionPreserved(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "uprobe_events"), []byte("p:foreign_tool/read /bin/bash:0x123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(root, "events/foreign_tool/read")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "enable"), []byte("1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runCleanupCommand([]string{"--tracefs", root, "--group", "foreign_tool", "--apply"}, &out); err == nil || !strings.Contains(out.String(), "enabled=1") {
		t.Fatal(err, out.String())
	}
}
