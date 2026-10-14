// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package offset

import "testing"

func TestDiscardUnconfirmedKernelOffsets(t *testing.T) {
	status := &OffsetGuessC{offset_tcp_segs_in: 976, offset_tcp_segs_out: 2000, offset_tcp_sk_srtt_us: 1140, offset_socket_sk: 20}
	check := &OffsetCheck{tcpSegsInOK: MINSUCCESS + 1, tcpSkSrttUsOk: MINSUCCESS + 1}
	clearUnconfirmedKernelOffsets(status, check, true)
	if status.offset_tcp_segs_in != 976 || status.offset_tcp_sk_srtt_us != 1140 {
		t.Fatal("confirmed native offsets discarded")
	}
	if status.offset_tcp_segs_out != 0 || status.offset_socket_sk != 0 {
		t.Fatal("unconfirmed candidates exported")
	}
	status.offset_socket_sk = 20
	clearUnconfirmedKernelOffsets(status, check, false)
	if status.offset_socket_sk != 20 {
		t.Fatal("unscanned BTF/cache offset discarded")
	}
}
