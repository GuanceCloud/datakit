//go:build linux
// +build linux

package offset

import (
	"fmt"
	"runtime"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

type KernelOffsetPlan struct {
	Guess       *OffsetGuessC
	Patches     []bpfutil.ConstantPatch
	TCPSeqError error
}

type ConntrackOffsetPlan struct {
	Guess   *OffsetConntrackC
	Patches []bpfutil.ConstantPatch
}

type HTTPFlowOffsetPlan struct {
	Patches []bpfutil.ConstantPatch
}

func ResolveKernelOffsets(saved *OffsetGuessC, wantTCPSeq bool, ipv6Disabled bool) (*KernelOffsetPlan, error) {
	return resolveKernelOffsets(saved, wantTCPSeq, ipv6Disabled, confirmKernelOffsets)
}

func resolveKernelOffsets(saved *OffsetGuessC, wantTCPSeq, ipv6Disabled bool, confirm func(*OffsetGuessC, bool, bool) (*KernelOffsetPlan, error)) (*KernelOffsetPlan, error) {
	merged := newGuessStatus()
	if saved != nil {
		copyOffset(saved, &merged)
		copySupplementalOffsets(saved, &merged)
		SetTCPSeqOffset(&merged, GetTCPSeqOffset(saved))
	}
	if !kernelOffsetsReady(&merged, wantTCPSeq, ipv6Disabled) {
		if guess, source, err := GetKernelOffsetGuessFromBTF(); err == nil {
			mergeKernelOffsets(&merged, guess)
			l.Infof("confirm kernel offset candidates from BTF: %s", source)
		} else {
			l.Debugf("load kernel offsets from BTF failed: %v", err)
		}
	}
	// BTF and caches only seed the search. A complete-looking layout can still
	// address an unrelated field, especially in vendor kernels.
	return confirm(&merged, wantTCPSeq, ipv6Disabled)
}

func confirmKernelOffsets(merged *OffsetGuessC, wantTCPSeq, ipv6Disabled bool) (*KernelOffsetPlan, error) {
	runtime, err := NewGuessRuntime(merged, ipv6Disabled)
	if err != nil {
		return nil, fmt.Errorf("new offset runtime: %w", err)
	}
	if err := runtime.StartRuntime(); err != nil {
		return nil, fmt.Errorf("start offset runtime: %w", err)
	}
	defer runtime.Shutdown() //nolint:errcheck

	guess, err := GuessOffset(runtime, merged, ipv6Disabled)
	if err != nil {
		return nil, err
	}

	if ipv6CorkValidationRequired(ipv6Disabled) {
		if err := guessIPv6Cork(runtime, guess); err != nil {
			return nil, err
		}
	}
	return completeKernelOffsetPlan(guess, wantTCPSeq, GuessOffsetTCPSeq), nil
}

func completeKernelOffsetPlan(guess *OffsetGuessC, wantTCPSeq bool, resolveSeq func([]bpfutil.ConstantPatch) ([]bpfutil.ConstantPatch, *OffsetTCPSeqC, error)) *KernelOffsetPlan {
	patches := NewConstEditor(guess)
	plan := &KernelOffsetPlan{Guess: guess, Patches: patches}
	if wantTCPSeq {
		_, seqOffset, err := resolveSeq(patches)
		if err != nil {
			// Application continuity is optional; independently verified accounting
			// remains usable. Never retain an unconfirmed sequence candidate.
			plan.TCPSeqError = err
			SetTCPSeqOffset(guess, &OffsetTCPSeqC{})
			return plan
		}
		SetTCPSeqOffset(guess, seqOffset)
		plan.Patches = append(patches, NewConstEditorTCPSeq(seqOffset)...)
	}
	return plan
}

func ResolveConntrackOffsets(saved *OffsetConntrackC) (*ConntrackOffsetPlan, error) {
	merged := newGuessConntrack()
	if saved != nil {
		copyOffsetCT(saved, &merged)
	}

	seedConntrackTupleOffsets(&merged)

	if btfOffset, source, err := GetConntrackOffsetFromBTF(); err == nil {
		mergeConntrackOffsets(&merged, btfOffset)
		l.Infof("resolved conntrack offsets from BTF: %s", source)
	} else {
		l.Debugf("load conntrack offsets from BTF failed: %v", err)
	}

	patches, guess, err := GuessOffsetConntrack(&merged)
	if err != nil {
		return nil, err
	}
	return &ConntrackOffsetPlan{
		Guess:   guess,
		Patches: patches,
	}, nil
}

func ResolveHTTPFlowOffsets(status *OffsetGuessC) (*HTTPFlowOffsetPlan, error) {
	if status == nil {
		return nil, fmt.Errorf("HTTP flow requires validated kernel offsets")
	}
	seed := *status
	if !httpFlowOffsetsReady(&seed) {
		if btfOffset, source, err := GetHTTPFlowOffsetFromBTF(); err == nil {
			ApplyConstantPatches(&seed, NewConstHTTPEditor(btfOffset))
			l.Infof("confirm HTTP flow offset candidates from BTF: %s", source)
		} else {
			l.Debugf("load HTTP flow offsets from BTF failed: %v", err)
		}
	}
	patches, err := GuessOffsetHTTPFlow(&seed)
	if err != nil {
		return nil, err
	}
	ApplyConstantPatches(status, patches)
	return &HTTPFlowOffsetPlan{Patches: patches}, nil
}

func httpFlowOffsetsReady(offset *OffsetGuessC) bool {
	if offset == nil {
		return false
	}

	return offset.offset_task_struct_files != 0 &&
		offset.offset_files_struct_fdt != 0 &&
		offset.offset_socket_file != 0 &&
		offset.offset_file_private_data != 0
}

func ConntrackGuessFromOffset(offset *OffsetGuessC) *OffsetConntrackC {
	if offset == nil {
		return nil
	}

	guess := newGuessConntrack()
	guess.offset_ct_net = offset.offset_ct_net
	guess.offset_ct_origin_tuple = offset.offset_origin_tuple
	guess.offset_ct_reply_tuple = offset.offset_reply_tuple
	guess.offset_ct_ns_common_inum = offset.offset_ct_ns_common_inum
	if guess.offset_ct_net == 0 && runtime.GOARCH != "386" {
		guess.offset_ct_net = offset.offset_sk_net
	}
	if guess.offset_ct_ns_common_inum == 0 {
		guess.offset_ct_ns_common_inum = offset.offset_ns_common_inum
	}
	seedConntrackTupleOffsets(&guess)

	if guess.offset_ct_net == 0 &&
		guess.offset_ct_origin_tuple == 0 &&
		guess.offset_ct_reply_tuple == 0 &&
		guess.offset_ct_ns_common_inum == 0 {
		return nil
	}

	return &guess
}

func mergeKernelOffsets(dst, src *OffsetGuessC) {
	if dst == nil || src == nil {
		return
	}
	copyOffset(src, dst)
	SetTCPSeqOffset(dst, GetTCPSeqOffset(src))
}

func mergeConntrackOffsets(dst, src *OffsetConntrackC) {
	if dst == nil || src == nil {
		return
	}
	copyOffsetCT(src, dst)
}

func seedConntrackTupleOffsets(dst *OffsetConntrackC) {
	if dst == nil || runtime.GOARCH == "386" {
		return
	}

	origin, reply := conntrackSeedTupleOffsets()
	if dst.offset_ct_origin_tuple == 0 {
		dst.offset_ct_origin_tuple = origin
	}
	if dst.offset_ct_reply_tuple == 0 {
		dst.offset_ct_reply_tuple = reply
	}
}

func kernelOffsetsReady(offset *OffsetGuessC, wantTCPSeq bool, ipv6Disabled bool) bool {
	if offset == nil {
		return false
	}

	required := []uint64{
		offset.offset_sk_num,
		offset.offset_sk_family,
		offset.offset_sk_rcv_saddr,
		offset.offset_sk_dport,
		offset.offset_flowi4_saddr,
		offset.offset_flowi4_daddr,
		offset.offset_flowi4_sport,
		offset.offset_flowi4_dport,
	}

	// Accounting and namespace fields must be validated on every native ABI.
	required = append(required, offset.offset_inet_sport, offset.offset_tcp_sk_srtt_us,
		offset.offset_tcp_sk_mdev_us, offset.offset_sk_net, offset.offset_ns_common_inum,
		offset.offset_socket_sk, offset.offset_tcp_segs_in, offset.offset_tcp_segs_out)

	if !ipv6Disabled {
		required = append(required,
			offset.offset_sk_v6_rcv_saddr,
			offset.offset_sk_v6_daddr,
			offset.offset_flowi6_saddr,
			offset.offset_flowi6_daddr,
			offset.offset_flowi6_sport,
			offset.offset_flowi6_dport,
		)
	}

	if kernelGuessNeedsIPv6Cork(offset, ipv6Disabled) {
		return false
	}
	if wantTCPSeq {
		required = append(required,
			offset.offset_copied_seq,
			offset.offset_write_seq,
		)
	}

	for _, value := range required {
		if value == 0 {
			return false
		}
	}

	return true
}

func conntrackOffsetsReady(offset *OffsetConntrackC) bool {
	if offset == nil {
		return false
	}

	return offset.offset_ct_origin_tuple != 0 &&
		offset.offset_ct_reply_tuple != 0 &&
		offset.offset_ct_net != 0 &&
		offset.offset_ct_ns_common_inum != 0
}

func conntrackTupleOffsetsReady(offset *OffsetConntrackC) bool {
	if offset == nil {
		return false
	}

	return offset.offset_ct_origin_tuple != 0 &&
		offset.offset_ct_reply_tuple != 0
}
