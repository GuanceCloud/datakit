// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package ebpflifecycle

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

func TestOwnershipClockWithoutThreadSelf(t *testing.T) {
	for _, tc := range []struct {
		name               string
		pid, timeNS, valid bool
	}{
		{"old-procfs-without-time-namespaces", true, false, true},
		{"modern-clock-view-missing-thread", true, true, false},
		{"procfs-unavailable", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			base := filepath.Join(root, "self/ns")
			if err := os.MkdirAll(base, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, present := range map[string]bool{"pid": tc.pid, "time": tc.timeNS} {
				if present {
					if err := os.WriteFile(filepath.Join(base, name), nil, 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := validateBootTimeViewAt(root); (err == nil) != tc.valid {
				t.Fatalf("old kernel vs incomplete clock metadata: %v", err)
			}
		})
	}
}

func TestOwnershipClockRequiresZeroBootTimeOffset(t *testing.T) {
	for _, tc := range []struct {
		name, offsets string
		valid         bool
	}{
		{"initial", "monotonic 0 0\nboottime 0 0\n", true},
		{"monotonic-only-offset", "monotonic 300 0\nboottime 0 0\n", true},
		{"positive-seconds", "boottime 300 0\n", false},
		{"negative-seconds", "boottime -1 0\n", false},
		{"fractional", "boottime 0 1\n", false},
		{"missing", "monotonic 0 0\n", false},
		{"invalid", "boottime x 0\n", false},
		{"invalid-nanoseconds", "boottime 0 1000000000\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateBootTimeOffset([]byte(tc.offsets)); (err == nil) != tc.valid {
				t.Fatalf("valid=%v: %v", tc.valid, err)
			}
		})
	}
}

func TestTimeNamespacePreservesLiveOwner(t *testing.T) {
	if os.Getenv("DK_EBPF_TIME_NS_TEST") != "1" {
		t.Skip("opt-in read-only process lookup in an isolated time namespace")
	}
	owner, err := readScopedOwner("/proc", "self")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, resetChildren := range []string{"0", "1"} {
		cmd := exec.Command("unshare", "--time", "--fork", "--boottime", "300", os.Args[0], "-test.run=^TestTimeNamespaceLookupChild$", "-test.v")
		cmd.Env = append(os.Environ(), "DK_EBPF_TIME_NS_OWNER="+string(data), "DK_EBPF_TIME_NS_RESET_CHILDREN="+resetChildren)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("isolated lookup, resetChildren=%s: %v\n%s", resetChildren, err, output)
		}
		t.Logf("resetChildren=%s: %s", resetChildren, output)
	}
}

func TestTimeNamespaceLookupChild(t *testing.T) {
	data := os.Getenv("DK_EBPF_TIME_NS_OWNER")
	if data == "" {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if os.Getenv("DK_EBPF_TIME_NS_RESET_CHILDREN") == "1" {
		if err := unix.Unshare(unix.CLONE_NEWTIME); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("/proc/"+strconv.Itoa(unix.Gettid())+"/timens_offsets", []byte("boottime 0 0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var owner Owner
	if err := json.Unmarshal([]byte(data), &owner); err != nil {
		t.Fatal(err)
	}
	scope, err := procScope("/proc")
	if err != nil {
		t.Fatal(err)
	}
	if scope != owner.Namespace {
		t.Fatal("test unexpectedly changed the PID-numbering scope")
	}
	view := &processView{local: "/proc", localNamespace: scope}
	if state := view.state(owner); state == ownerDead {
		t.Fatal("a 300-second reader clock offset classified the still-running parent as dead")
	}
	t.Log("live parent preserved without touching tracefs")
}
