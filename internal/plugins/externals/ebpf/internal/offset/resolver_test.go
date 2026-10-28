//go:build linux
// +build linux

package offset

import (
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"testing"
	"time"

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
	}, nil)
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

func installKernelLayoutForTest(t *testing.T, layout *kernelLayout) {
	t.Helper()
	key := kernelLayoutKey()
	kernelLayouts.Lock()
	oldKey, oldAt, oldResult := kernelLayouts.key, kernelLayouts.at, kernelLayouts.result
	kernelLayouts.key, kernelLayouts.at, kernelLayouts.result = key, time.Now(), layout
	kernelLayouts.Unlock()
	t.Cleanup(func() {
		kernelLayouts.Lock()
		kernelLayouts.key, kernelLayouts.at, kernelLayouts.result = oldKey, oldAt, oldResult
		kernelLayouts.Unlock()
	})
}

func completeCurrentKernelLayout() *kernelLayout {
	return &kernelLayout{
		source: &BTFSource{Path: "/sys/kernel/btf/vmlinux", Method: "sysfs"},
		guess: map[string]uint64{
			"sk_num": 14, "inet_sport": 782, "sk_family": 16,
			"sk_rcv_saddr": 4, "sk_daddr": 0, "sk_dport": 12,
			"tcp_sk_srtt_us": 1672, "tcp_sk_mdev_us": 1584,
			"tcp_segs_in": 1760, "tcp_segs_out": 1536,
			"sk_net": 48, "ns_common_inum": 16, "socket_sk": 24,
			"flowi4_saddr": 40, "flowi4_daddr": 44, "flowi4_sport": 50, "flowi4_dport": 48,
			"sk_v6_rcv_saddr": 72, "sk_v6_daddr": 56,
			"flowi6_saddr": 56, "flowi6_daddr": 40, "flowi6_sport": 78, "flowi6_dport": 76,
			"inet_cork_fl": 56,
		},
		seq: &OffsetTCPSeqC{offset_copied_seq: 1200, offset_write_seq: 1204},
		http: &OffsetHTTPFlowC{offset_task_struct_files: 3200, offset_files_struct_fdt: 32,
			offset_socket_file: 16, offset_file_private_data: 208},
	}
}

func TestCurrentKernelBTFAvoidsPrivateSocketProbeDependency(t *testing.T) {
	for _, test := range []struct {
		name    string
		change  func(*kernelLayout)
		wantSeq bool
		direct  bool
	}{
		{name: "complete current kernel", wantSeq: true, direct: true},
		{name: "accounting does not require seq", change: func(l *kernelLayout) { l.seqErr = errors.New("missing seq") }, direct: true},
		{name: "env even with sysfs path", change: func(l *kernelLayout) { l.source.Method = "env" }, wantSeq: true},
		{name: "external vmlinux", change: func(l *kernelLayout) { l.source.Method = "file" }, wantSeq: true},
		{name: "wrong sysfs path", change: func(l *kernelLayout) { l.source.Path = "/tmp/vmlinux" }, wantSeq: true},
		{name: "missing zero offset field", change: func(l *kernelLayout) { l.missing = []string{"sk_daddr"} }, wantSeq: true},
		{name: "incomplete accounting", change: func(l *kernelLayout) { delete(l.guess, "tcp_segs_out") }, wantSeq: true},

		{name: "failed field resolution", change: func(l *kernelLayout) { l.guessErr = errors.New("bad member") }, wantSeq: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			layout := completeCurrentKernelLayout()
			if test.change != nil {
				test.change(layout)
			}
			installKernelLayoutForTest(t, layout)
			called := false
			failure := errors.New("private probe unavailable")
			plan, err := resolveKernelOffsets(completeCachedKernelOffsets(), test.wantSeq, false, func(*OffsetGuessC, bool, bool) (*KernelOffsetPlan, error) {
				called = true
				return nil, failure
			}, nil)
			if !test.direct {
				if !called || !errors.Is(err, failure) || plan != nil {
					t.Fatal("untrusted/incomplete layout bypassed confirmation", called, plan, err)
				}
				return
			}
			if called || err != nil || plan == nil {
				t.Fatal("current complete BTF depends on private socket probe", called, err)
			}
			if plan.Guess.offset_tcp_sk_srtt_us != 1672 || plan.Guess.offset_sk_daddr != 0 {
				t.Fatal("stale cache contaminated current BTF offsets")
			}
			if test.wantSeq && plan.Guess.offset_write_seq != 1204 {
				t.Fatal("current kernel TCP seq was not used")
			}
			plan.Guess.offset_tcp_sk_srtt_us = 999
			if layout.guess["tcp_sk_srtt_us"] != 1672 {
				t.Fatal("caller modified cached BTF layout")
			}
		})
	}
}

func TestCurrentKernelBTFHTTPFieldsAvoidPrivateSocketProbeDependency(t *testing.T) {
	layout := completeCurrentKernelLayout()
	installKernelLayoutForTest(t, layout)
	status := completeCachedKernelOffsets()
	status.offset_task_struct_files = 999
	plan, err := ResolveHTTPFlowOffsets(status)
	if err != nil || plan == nil {
		t.Fatal("complete current BTF HTTP fields required socket probing", err)
	}
	if status.offset_task_struct_files != 3200 || !httpFlowOffsetsReady(status) {
		t.Fatal("HTTP fields were not resolved from current BTF")
	}
	if !reflect.DeepEqual(plan.Patches, NewConstHTTPEditor(layout.http)) {
		t.Fatal("incorrect HTTP constant patches")
	}
}

func TestCurrentKernelConntrackBTFAvoidsTrafficProbe(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*kernelLayout)
		direct bool
	}{
		{name: "complete current kernel", direct: true},
		{name: "external BTF", change: func(l *kernelLayout) { l.source.Method = "file" }},
		{name: "env override", change: func(l *kernelLayout) { l.source.Method = "env" }},
		{name: "missing field", change: func(l *kernelLayout) { l.conntrack.offset_ct_net = 0 }},
		{name: "field lookup failed", change: func(l *kernelLayout) { l.conntrackErr = errors.New("missing nf_conn") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			layout := completeCurrentKernelLayout()
			layout.conntrack = &OffsetConntrackC{offset_ct_origin_tuple: 32, offset_ct_reply_tuple: 88, offset_ct_net: 136, offset_ct_ns_common_inum: 144}
			if tc.change != nil {
				tc.change(layout)
			}
			installKernelLayoutForTest(t, layout)
			saved := &OffsetConntrackC{offset_ct_origin_tuple: 999, offset_ct_reply_tuple: 998, offset_ct_net: 997, offset_ct_ns_common_inum: 996}
			called := false
			failure := errors.New("conntrack traffic unavailable")
			plan, err := resolveConntrackOffsets(saved, func(*OffsetConntrackC) ([]bpfutil.ConstantPatch, *OffsetConntrackC, error) {
				called = true
				return nil, nil, failure
			})
			if !tc.direct {
				if !called || !errors.Is(err, failure) || plan != nil {
					t.Fatal("untrusted or incomplete conntrack offsets bypassed confirmation", called, plan, err)
				}
				return
			}
			if called || err != nil || plan == nil || !reflect.DeepEqual(plan.Patches, newConntrackConstEditor(layout.conntrack)) {
				t.Fatal("current complete conntrack BTF still requires probe traffic", called, plan, err)
			}
			plan.Guess.offset_ct_net = 1
			if layout.conntrack.offset_ct_net != 136 || saved.offset_ct_net != 997 {
				t.Fatal("conntrack result aliases BTF or saved cache")
			}
		})
	}
}

func TestCurrentKernelBTFMissingSequenceKeepsBaseAccounting(t *testing.T) {
	for _, success := range []bool{false, true} {
		t.Run(fmt.Sprint(success), func(t *testing.T) {
			layout := completeCurrentKernelLayout()
			layout.seq, layout.seqErr = nil, errors.New("missing optional TCP seq")
			installKernelLayoutForTest(t, layout)
			baseConfirmed, sequenceConfirmed := false, false
			failure := errors.New("private sequence probe unavailable")
			plan, err := resolveKernelOffsets(completeCachedKernelOffsets(), true, false,
				func(*OffsetGuessC, bool, bool) (*KernelOffsetPlan, error) {
					baseConfirmed = true
					return nil, errors.New("base probe must not run")
				},
				func([]bpfutil.ConstantPatch) ([]bpfutil.ConstantPatch, *OffsetTCPSeqC, error) {
					sequenceConfirmed = true
					if success {
						seq := &OffsetTCPSeqC{offset_copied_seq: 1200, offset_write_seq: 1204}
						return NewConstEditorTCPSeq(seq), seq, nil
					}
					return nil, nil, failure
				})
			if baseConfirmed || !sequenceConfirmed || err != nil || plan == nil || !kernelOffsetsReady(plan.Guess, false, false) {
				t.Fatal("optional sequence discovery restarted or blocked BTF-verified accounting", baseConfirmed, sequenceConfirmed, plan, err)
			}
			if success {
				if plan.TCPSeqError != nil || !kernelOffsetsReady(plan.Guess, true, false) {
					t.Fatal("independently confirmed L7 continuity was not retained")
				}
			} else if !errors.Is(plan.TCPSeqError, failure) || plan.Guess.offset_write_seq != 0 || plan.Guess.offset_copied_seq != 0 {
				t.Fatal("unavailable L7 continuity was silently enabled", plan)
			}
		})
	}
}
