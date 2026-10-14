//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import "testing"

func TestCachedNATIsWithdrawnWithoutAuthoritativeGuard(t *testing.T) {
	conn := &ConnectionInfo{NATDaddr: [4]uint32{0, 0, 0, 1}, NATDport: 8080, Netns: 42}
	fillConntrackNATFallback(conn)
	if conn.NATDport != 0 || conn.NATDaddr != [4]uint32{} {
		t.Fatal("cached endpoint remained authoritative without its ambiguity guard")
	}
}
