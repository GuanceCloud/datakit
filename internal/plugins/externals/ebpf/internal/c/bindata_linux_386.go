// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux && 386
// +build linux,386

// Package ebpf wraps eBPF-network's CGO extensions
package ebpf

import (
	"embed"
)

// The i386 objects are produced by the same clang toolchain as the amd64 ones
// (64-bit BPF target), with the 32-bit kernel ABI supplied as macros:
// -DDK_KERNEL_32BIT=1 -DDK_KPTR_SIZE=4. See internal/plugins/externals/ebpf
// /Makefile and internal/c/common/bpf_helpers.h.

//go:embed elf/linux_386
var binData embed.FS

func APIFlowBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/apiflow.o")
}

func APIFlowLegacyBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/apiflow_legacy.o")
}

func NetFlowBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/netflow.o")
}

func NetFlowLegacyBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/netflow_legacy.o")
}

func ConntrackBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/conntrack.o")
}

func ConntrackLegacyBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/conntrack_legacy.o")
}

func ProcessSchedBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/process_sched.o")
}

func OffsetGuessBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/offset_guess.o")
}

func OffsetGuessLegacyBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/offset_guess_legacy.o")
}

func OffsetHttpflowBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/offset_httpflow.o")
}

func OffsetHttpflowLegacyBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/offset_httpflow_legacy.o")
}

func OffsetConntrackBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/offset_conntrack.o")
}

func OffsetTCPSeqBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/offset_tcp_seq.o")
}

func OffsetTCPSeqLegacyBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/offset_tcp_seq_legacy.o")
}

func BashHistoryBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/bash_history.o")
}

func HostPeerFilterBin() ([]byte, error) {
	return binData.ReadFile("elf/linux_386/host_peer_filter.o")
}
