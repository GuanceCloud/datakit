// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"path/filepath"
	"testing"
)

func TestOldProcfsPIDFallbackRequiresMatchingNamespace(t *testing.T) {
	root, ns := fixtureProc(t)
	nsFile := filepath.Join(root, "1/ns/pid")
	want := fixtureProcess(t, root, 42, 42, 123, nsFile, "datakit-ebpf")
	status := filepath.Join(root, "42/status")
	writeFixture(t, status, "Name:\tdatakit-ebpf\nPid:\t42\n")
	if got, err := readOwner(root, "42"); err != nil || got != want {
		t.Fatalf("same namespace without NSpid: %+v %v", got, err)
	}
	other := filepath.Join(t.TempDir(), "other-namespace")
	writeFixture(t, other, "namespace")
	nested := fixtureProcess(t, root, 43, 1, 123, other, "datakit-ebpf")
	writeFixture(t, filepath.Join(root, "43/status"), "Name:\tdatakit-ebpf\nPid:\t43\n")
	if _, err := readOwner(root, "43"); err == nil {
		t.Fatal("host-visible PID mistaken for nested namespace PID")
	}
	view := &processView{host: root, local: root, localNamespace: ns, self: Owner{ns, 10, 1}}
	view.loadHost()
	if !view.hostComplete || view.hostOwnerErr == nil || !view.collectors {
		t.Fatal("nested collector must be detected without guessing its namespace PID")
	}
	if state := legacyState(view, Event{Class: LegacyDK, Owner: nested}); state != ownerUnknown {
		t.Fatal("unresolved nested PID mapping must preserve namespace-tagged history")
	}
	writeFixture(t, status, "NSpid:\tbad\n")
	if _, err := readOwner(root, "42"); err == nil {
		t.Fatal("malformed NSpid bypassed via old-kernel fallback")
	}
}

func TestHostProcMountRejectsPartialProcessVisibility(t *testing.T) {
	const container = "21 1 0:7 / /proc rw - proc proc rw\n"
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"22 1 0:8 / /rootfs/proc ro - proc proc rw", true},
		{"22 1 0:8 / /rootfs/proc ro - proc proc rw,hidepid=off", true},
		{"22 1 0:8 / /rootfs/proc ro - proc proc rw,hidepid=2", false},
		{"22 1 0:8 / /rootfs/proc ro - proc proc rw,hidepid=invisible", false},
		{"22 1 0:8 /1 /rootfs/proc ro - proc proc rw", false},
		{"22 1 0:8 / /rootfs/proc ro - tmpfs tmpfs rw", false},
		{"", false},
	} {
		if err := verifyProcMount([]byte(container+tc.line), "0:8"); (err == nil) != tc.want {
			t.Errorf("mount %q: %v", tc.line, err)
		}
	}
}
