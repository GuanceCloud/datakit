// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package netflow

import (
	"errors"
	"testing"

	"github.com/cilium/ebpf"
	"golang.org/x/sys/unix"
)

func TestDiagnosticFailureDetailActualArray(t *testing.T) {
	mp, err := ebpf.NewMap(&ebpf.MapSpec{Type: ebpf.Array, KeySize: 4, ValueSize: 8, MaxEntries: 20})
	if errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES) {
		t.Skip("requires BPF map privilege")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer mp.Close() //nolint:errcheck
	for _, entry := range []struct {
		key   uint32
		count uint64
	}{{6, 17}, {12, 23}, {19, 3}} {
		if err := mp.Update(&entry.key, &entry.count, ebpf.UpdateAny); err != nil {
			t.Fatal(err)
		}
	}
	var previous [20]uint64
	observeDiagnosticMapFailures(mp, &previous)
	diagnosticCache.RLock()
	got := diagnosticCache.State.Health.DiagnosticMapFailures
	diagnosticCache.RUnlock()
	for name, want := range map[string]uint64{"connect_failures/memory": 17, "udp_errors/exists": 23, "listener_stats/other": 3} {
		if got[name] != want {
			t.Fatalf("%s=%d, want %d", name, got[name], want)
		}
	}
	if len(got) != 3 || previous[6] != 17 || previous[12] != 23 || previous[19] != 3 {
		t.Fatal("incorrect slots or fabricated failure classes", got)
	}
	observeDiagnosticMapFailures(mp, &previous)
	if previous[6] != 17 {
		t.Fatal("repeated observation changed cumulative counters")
	}
}
