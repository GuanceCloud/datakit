//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package dnsflow

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDNSRulesKeepNormalNameMissesSeparate(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stats DNSStats
		want  string
	}{
		{"success", DNSStats{RCODE: 0}, ""},
		{"NXDOMAIN", DNSStats{RCODE: 3}, ""},
		{"SERVFAIL", DNSStats{RCODE: 2}, "dns_error_response"},
		{"REFUSED", DNSStats{RCODE: 5}, "dns_error_response"},
		{"slow answer", DNSStats{RCODE: 0, RespTime: time.Second}, "dns_slow"},
		{"no observed response", DNSStats{Timeout: true, RCODE: -1}, "dns_no_response"},
	} {
		t.Run(tc.name, func(t *testing.T) { require.Equal(t, tc.want, classifyDNS(tc.stats)) })
	}
}
