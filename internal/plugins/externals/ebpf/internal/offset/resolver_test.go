//go:build linux
// +build linux

package offset

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"testing"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

func TestCachedKernelOffsetsMustBeConfirmed(t *testing.T) {
	t.Setenv(DisableKernelBTFEnv, "1")
	saved := completeCachedKernelOffsets()
	confirmed := false
	_, err := resolveKernelOffsets(saved, false, false, func(candidate *OffsetGuessC, seq, ipv6Disabled bool) (*KernelOffsetPlan, error) {
		confirmed = true
		if candidate.offset_ns_common_inum != saved.offset_ns_common_inum || seq || ipv6Disabled {
			t.Fatal("cached candidates were not preserved for validation")
		}
		return nil, fmt.Errorf("candidate did not match a real socket")
	})
	if !confirmed || err == nil {
		t.Fatal("complete cache bypassed live confirmation")
	}
}

func completeCachedKernelOffsets() *OffsetGuessC {
	return &OffsetGuessC{
		offset_inet_cork_fl:    64,
		offset_inet_sport:      814,
		offset_tcp_sk_srtt_us:  1680,
		offset_tcp_sk_mdev_us:  1588,
		offset_tcp_segs_in:     1760,
		offset_tcp_segs_out:    1536,
		offset_sk_net:          48,
		offset_ns_common_inum:  24,
		offset_socket_sk:       24,
		offset_sk_num:          14,
		offset_sk_family:       16,
		offset_sk_rcv_saddr:    4,
		offset_sk_dport:        12,
		offset_flowi4_saddr:    20,
		offset_flowi4_daddr:    24,
		offset_flowi4_sport:    30,
		offset_flowi4_dport:    28,
		offset_sk_v6_rcv_saddr: 72,
		offset_sk_v6_daddr:     56,
		offset_flowi6_saddr:    36,
		offset_flowi6_daddr:    20,
		offset_flowi6_sport:    58,
		offset_flowi6_dport:    56,
	}
}

func TestKernelOffsetsRejectIncompleteAccounting(t *testing.T) {
	complete := completeCachedKernelOffsets()
	if !kernelOffsetsReady(complete, false, false) {
		t.Fatal("complete cache should be ready")
	}
	for _, missing := range []string{"port", "rtt", "rttvar", "netns", "inum", "socket", "segs_in", "segs_out"} {
		t.Run(missing, func(t *testing.T) {
			saved := *complete
			switch missing {
			case "port":
				saved.offset_inet_sport = 0
			case "rtt":
				saved.offset_tcp_sk_srtt_us = 0
			case "rttvar":
				saved.offset_tcp_sk_mdev_us = 0
			case "netns":
				saved.offset_sk_net = 0
			case "inum":
				saved.offset_ns_common_inum = 0
			case "socket":
				saved.offset_socket_sk = 0
			case "segs_in":
				saved.offset_tcp_segs_in = 0
			case "segs_out":
				saved.offset_tcp_segs_out = 0
			}
			if kernelOffsetsReady(&saved, false, false) {
				t.Fatal("partial cache must not bypass offset validation")
			}
		})
	}
}

func TestConntrackGuessFromOffset(t *testing.T) {
	offset := &OffsetGuessC{
		offset_ct_net:            64,
		offset_ct_ns_common_inum: 84,
		offset_origin_tuple:      72,
		offset_reply_tuple:       104,
	}

	got := ConntrackGuessFromOffset(offset)
	if got == nil {
		t.Fatal("expected cached conntrack guess")
	}

	if got.offset_ct_net != 64 ||
		got.offset_ct_origin_tuple != 72 ||
		got.offset_ct_reply_tuple != 104 ||
		got.offset_ct_ns_common_inum != 84 {
		t.Fatalf("unexpected conntrack guess: %+v", got)
	}
}

func TestConntrackGuessFromOffsetIncomplete(t *testing.T) {
	offset := &OffsetGuessC{
		offset_ct_ns_common_inum: 84,
	}

	got := ConntrackGuessFromOffset(offset)
	if got == nil {
		t.Fatal("expected partial conntrack guess when ns_common.inum is known")
	}
	if got.offset_ct_ns_common_inum != 84 {
		t.Fatalf("unexpected partial conntrack guess: %+v", got)
	}
	if got.offset_ct_net != 0 || got.offset_ct_origin_tuple != expectedConntrackSeeds()[0] || got.offset_ct_reply_tuple != expectedConntrackSeeds()[1] {
		t.Fatalf("unexpected non-zero partial conntrack fields: %+v", got)
	}
}

func TestConntrackGuessFromOffsetFallsBackToKernelNetOffsets(t *testing.T) {
	offset := &OffsetGuessC{
		offset_sk_net:            17,
		offset_ns_common_inum:    69,
		offset_ct_ns_common_inum: 0,
		offset_ct_net:            0,
	}

	got := ConntrackGuessFromOffset(offset)
	if got == nil {
		t.Fatal("expected conntrack guess from kernel offsets")
	}

	wantNet := uint64(17)
	if runtime.GOARCH == "386" {
		wantNet = 0
	}
	if got.offset_ct_net != wantNet {
		t.Fatalf("unexpected conntrack net seed: %d", got.offset_ct_net)
	}
	if got.offset_ct_ns_common_inum != 69 {
		t.Fatalf("unexpected conntrack netns seed: %d", got.offset_ct_ns_common_inum)
	}
	if got.offset_ct_origin_tuple != expectedConntrackSeeds()[0] || got.offset_ct_reply_tuple != expectedConntrackSeeds()[1] {
		t.Fatalf("unexpected tuple seeds: %+v", got)
	}
}

func TestSeedConntrackTupleOffsets(t *testing.T) {
	got := newGuessConntrack()
	seedConntrackTupleOffsets(&got)

	if got.offset_ct_origin_tuple != expectedConntrackSeeds()[0] || got.offset_ct_reply_tuple != expectedConntrackSeeds()[1] {
		t.Fatalf("unexpected conntrack tuple seeds: %+v", got)
	}
}

func TestConntrackTupleOffsetsReady(t *testing.T) {
	if conntrackTupleOffsetsReady(nil) {
		t.Fatal("nil offset should not be ready")
	}

	got := &OffsetConntrackC{}
	if conntrackTupleOffsetsReady(got) {
		t.Fatal("zero offset should not be ready")
	}

	got.offset_ct_origin_tuple = 32
	got.offset_ct_reply_tuple = 88
	if !conntrackTupleOffsetsReady(got) {
		t.Fatal("tuple offsets should be ready")
	}
}

func expectedConntrackSeeds() [2]uint64 {
	if runtime.GOARCH == "386" {
		return [2]uint64{}
	}
	return [2]uint64{32, 88}
}

func TestSequenceDiscoveryFailureKeepsVerifiedAccounting(t *testing.T) {
	guess := completeCachedKernelOffsets()
	SetTCPSeqOffset(guess, &OffsetTCPSeqC{offset_write_seq: 111, offset_copied_seq: 222})
	expected := NewConstEditor(guess)
	failure := errors.New("sequence candidates did not match private sockets")
	plan := completeKernelOffsetPlan(guess, true, func([]bpfutil.ConstantPatch) ([]bpfutil.ConstantPatch, *OffsetTCPSeqC, error) {
		return nil, nil, failure
	})
	if !errors.Is(plan.TCPSeqError, failure) || !reflect.DeepEqual(plan.Patches, expected) || !kernelOffsetsReady(plan.Guess, false, false) {
		t.Fatal("optional continuity failure stopped verified connection accounting")
	}
	if plan.Guess.offset_write_seq != 0 || plan.Guess.offset_copied_seq != 0 {
		t.Fatal("unconfirmed cached sequence offsets survived")
	}
}
