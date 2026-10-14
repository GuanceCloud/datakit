//go:build linux

package bpfutil

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKprobeMissesScopeAndConcurrentChange(t *testing.T) {
	events := "r4096:dknf_42_a/tcp_recvmsg tcp_recvmsg\nr4096:other_b/tcp_recvmsg tcp_recvmsg\np:dknf_42_c/tcp_close tcp_close\n"
	profile := " tcp_recvmsg 100 3\n tcp_recvmsg 500 99\n tcp_close 50 0\n"
	misses, ok := parseKprobeMisses(events, profile, "dknf_42")
	require.True(t, ok)
	require.Equal(t, uint64(3), misses["tcp_recvmsg"])
	_, ok = parseKprobeMisses(events, profile+"other 1 0\n", "dknf_42")
	require.False(t, ok)
	_, ok = parseKprobeMisses(events, "tcp_close 100 3\ntcp_recvmsg 500 99\ntcp_close 50 0\n", "dknf_42")
	require.False(t, ok)
	_, ok = parseKprobeMisses(events, profile, "dknf_43")
	require.False(t, ok)
}
