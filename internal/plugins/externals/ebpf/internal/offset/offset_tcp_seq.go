//go:build linux
// +build linux

package offset

import (
	"bytes"
	"fmt"
	"math"

	"golang.org/x/sys/unix"

	bpfutil "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	dkebpf "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/c"
)

func newTCPGuessRuntime(cnt []bpfutil.ConstantPatch, probes []*bpfutil.HookSpec) (*bpfutil.Runtime, error) {
	useLegacyConsts, _, err := bpfutil.UseLegacyConstObjects()
	if err != nil {
		return nil, err
	}
	m := &bpfutil.Runtime{Probes: probes}

	loadSpec := bpfutil.LoadSpec{
		RLimit: &unix.Rlimit{
			Cur: math.MaxUint64,
			Max: math.MaxUint64,
		},
		Constants:       cnt,
		LegacyConstants: useLegacyConsts,
	}

	bufLoader := dkebpf.OffsetTCPSeqBin
	binName := "offset_tcp_seq.o"
	if useLegacyConsts {
		bufLoader = dkebpf.OffsetTCPSeqLegacyBin
		binName = "offset_tcp_seq_legacy.o"
	}

	loadRuntime := func(name string, loader func() ([]byte, error), legacyConstants bool) error {
		loadSpec.LegacyConstants = legacyConstants
		buf, err := loader()
		if err != nil {
			return fmt.Errorf("load %s: %w", name, err)
		}
		if err := m.LoadFromReader(bytes.NewReader(buf), loadSpec); err != nil {
			return fmt.Errorf("init offset tcp seq guess: %w", err)
		}
		return nil
	}
	if err := loadRuntime(binName, bufLoader, useLegacyConsts); err != nil {
		if useLegacyConsts {
			return nil, err
		}
		l.Warnf("load modern offset tcp seq object failed, fallback to legacy object without LRU hash maps: %v", err)
		if err := loadRuntime("offset_tcp_seq_legacy.o", dkebpf.OffsetTCPSeqLegacyBin, true); err != nil {
			return nil, err
		}
	}

	return m, nil
}

func GuessOffsetTCPSeq(netflowOffset []bpfutil.ConstantPatch) ([]bpfutil.ConstantPatch, *OffsetTCPSeqC, error) {
	seqEditor, seqOffset, err := TryGetTCPSeqOffsetFromBTF()
	if err == nil && seqEditor != nil {
		l.Info("TCP seq offset obtained from BTF successfully")
		return seqEditor, seqOffset, nil
	}
	l.Debugf("get TCP seq offset from BTF failed: %v, confirm on private sockets", err)
	// Reuse the bounded, changed-value socket challenges. TCP sequence fields
	// have no stable position relative to srtt_us across kernel layouts.
	values, err := guessNetworkDiagnostics(netflowOffset, true, false)
	if err != nil {
		return nil, nil, err
	}
	offset := &OffsetTCPSeqC{offset_copied_seq: int32(values["offset_copied_seq"]), offset_write_seq: int32(values["offset_write_seq"])}
	if offset.offset_copied_seq == 0 || offset.offset_write_seq == 0 {
		return nil, nil, fmt.Errorf("TCP sequence offsets were not uniquely confirmed on private sockets")
	}
	// Pass all independently confirmed fields onward so diagnostics does not
	// repeat the same listener/queue/error challenges during this startup.
	return networkDiagnosticPatches(values), offset, nil
}
