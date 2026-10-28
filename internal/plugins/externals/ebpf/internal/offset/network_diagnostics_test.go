//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package offset

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf/btf"
	"github.com/stretchr/testify/require"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestDiagnosticOffsetsRequireExactBTFFieldLayout(t *testing.T) {
	for _, tc := range []struct {
		name     string
		size     uint32
		offset   btf.Bits
		bitfield btf.Bits
		want     uint64
	}{
		{"validated", 4, 128, 0, 16}, {"wrong width", 8, 128, 0, 0},
		{"bitfield", 4, 128, 8, 0}, {"unaligned", 4, 136, 0, 0},
		{"outside struct", 4, 512, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &btf.Struct{Name: "sock", Size: 64, Members: []btf.Member{{Name: "sk_err", Type: &btf.Int{Name: "int", Size: tc.size}, Offset: tc.offset, BitfieldSize: tc.bitfield}}}
			builder, err := btf.NewBuilder([]btf.Type{st})
			require.NoError(t, err)
			raw, err := builder.Marshal(nil, nil)
			require.NoError(t, err)
			spec, err := btf.LoadSpecFromReader(bytes.NewReader(raw))
			require.NoError(t, err)
			require.Equal(t, tc.want, diagnosticFieldOffset(spec, "sock", "sk_err"))
			require.Zero(t, diagnosticFieldOffset(spec, "sock", "missing"))
		})
	}
	require.Zero(t, diagnosticFieldOffset(nil, "sock", "sk_err"))
}

func TestDiagnosticCandidatesRejectAmbiguityAndUnchangedValues(t *testing.T) {
	for _, tc := range []struct {
		name                string
		duplicate, constant bool
		want                uint64
	}{
		{name: "varied independent sockets", want: 128},
		{name: "duplicate fields", duplicate: true},
		{name: "idle zeros", constant: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c diagnosticCandidate
			for i := uint32(0); i < 9; i++ {
				var memory [diagnosticScanBytes]byte
				value := uint32(111) + i%3
				if tc.constant {
					value = 0
				}
				binary.LittleEndian.PutUint32(memory[128:], value)
				if tc.duplicate {
					binary.LittleEndian.PutUint32(memory[256:], value)
				}
				c.observe(memory[:], value)
			}
			require.Equal(t, tc.want, c.offset())
		})
	}
}
func TestDiagnosticFailedChallengeCannotPublishPartialOffsets(t *testing.T) {
	g := &diagnosticGuesser{candidates: map[string]*diagnosticCandidate{}, scanBytes: diagnosticScanBytes}
	g.challenge("test", func() error {
		for i := uint32(0); i < 9; i++ {
			var s diagnosticSnapshot
			binary.LittleEndian.PutUint32(s.Bytes[128:], i%3+1)
			g.observe(s, map[string]uint32{"field": i%3 + 1})
		}
		require.Equal(t, uint64(128), g.candidates["field"].offset())
		return errors.New("later socket failed")
	}, "field")
	require.Empty(t, g.candidates)
}
func TestDiagnosticSnapshotMatchesNativeBPFLayout(t *testing.T) {
	require.Equal(t, uintptr(4112), unsafe.Sizeof(diagnosticSnapshot{}))
	require.Equal(t, uintptr(16), unsafe.Offsetof(diagnosticSnapshot{}.Bytes))
	require.Equal(t, uintptr(24), unsafe.Sizeof(diagnosticControl{}))
	require.Equal(t, uintptr(20), unsafe.Sizeof(diagnosticPacket{}))
}
func TestDisabledDiagnosticInferencePreservesVerifiedSequencePatches(t *testing.T) {
	t.Setenv(DisableKernelBTFEnv, "1")
	patches := NetworkDiagnosticPatches(nil, false)
	require.Len(t, patches, 8)
	for _, patch := range patches {
		require.NotEqual(t, "offset_copied_seq", patch.Name)
		require.NotEqual(t, "offset_write_seq", patch.Name)
		require.Equal(t, uint64(0), patch.Value)
	}
}

func TestDiagnosticExpiredDeadlineDoesNotWaitOnSocket(t *testing.T) {
	deadline := time.Now().Add(-time.Second)
	require.ErrorContains(t, diagnosticPoll(-1, 0, deadline), "deadline exceeded")
	g := &diagnosticGuesser{deadline: deadline}
	_, err := g.snapshot(-1)
	require.ErrorContains(t, err, "deadline exceeded")
}

func TestDiagnosticScanUsesTCPAllocationBoundary(t *testing.T) {
	for _, size := range []string{"1536", "2448", "4096\n", "8192"} {
		_, err := parseDiagnosticObjectSize(size)
		require.NoError(t, err)
	}
	for _, size := range []string{"0", "511", "1537", "4097", "not-a-size"} {
		_, err := parseDiagnosticObjectSize(size)
		require.Error(t, err)
	}
	g := &diagnosticGuesser{candidates: map[string]*diagnosticCandidate{}, scanBytes: 512}
	for i := uint32(0); i < 9; i++ {
		var s diagnosticSnapshot
		binary.LittleEndian.PutUint32(s.Bytes[128:], i%3+1)
		binary.LittleEndian.PutUint32(s.Bytes[1024:], i%3+1)
		g.observe(s, map[string]uint32{"field": i%3 + 1})
	}
	require.Equal(t, uint64(128), g.candidates["field"].offset(), "matching neighbor memory cannot enter the candidate set")
}

func TestRetransmitCandidateRejectsCorrelatedLossCounters(t *testing.T) {
	var c diagnosticCandidate
	for _, total := range []uint32{0, 1, 1, 2, 2, 2} {
		var memory [512]byte
		binary.LittleEndian.PutUint32(memory[128:], total)
		binary.LittleEndian.PutUint32(memory[256:], total)
		c.observe(memory[:], total)
	}
	require.Zero(t, c.offset(), "single-segment observations must reject correlated loss counters")
	var memory [512]byte
	binary.LittleEndian.PutUint32(memory[128:], 3)
	binary.LittleEndian.PutUint32(memory[256:], 4)
	c.observe(memory[:], 3)
	require.Equal(t, uint64(128), c.offset(), "an entry snapshot separates pre-accounting total_retrans from the updated lost counter")
}

func TestConfirmedSequenceDiagnosticsAreReused(t *testing.T) {
	t.Setenv(DisableKernelBTFEnv, "1")
	values := map[string]uint64{}
	for i, field := range diagnosticOffsetFields {
		values[field.name] = uint64(100 + 4*i)
	}
	guess := completeCachedKernelOffsets()
	plan := completeKernelOffsetPlan(guess, true, func([]bpfutil.ConstantPatch) ([]bpfutil.ConstantPatch, *OffsetTCPSeqC, error) {
		return networkDiagnosticPatches(values), &OffsetTCPSeqC{offset_copied_seq: int32(values["offset_copied_seq"]), offset_write_seq: int32(values["offset_write_seq"])}, nil
	})
	// All required fields are already independently confirmed. A second probe
	// would require privileges this test deliberately does not provide.
	for _, patch := range NetworkDiagnosticPatches(plan.Patches, true) {
		if patch.Value != values[patch.Name] {
			t.Fatalf("lost independently confirmed %s: got=%v want=%d", patch.Name, patch.Value, values[patch.Name])
		}
	}
}
