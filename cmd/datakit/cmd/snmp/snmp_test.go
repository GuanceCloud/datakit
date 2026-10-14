// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package snmp

import (
	"bytes"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"
)

func TestDeviceAddress(t *testing.T) {
	tests := []struct {
		address  string
		port     int
		changed  bool
		wantIP   string
		wantPort uint16
		wantErr  bool
	}{
		{"192.0.2.1", 161, false, "192.0.2.1", 161, false},
		{"192.0.2.1:1161", 161, false, "192.0.2.1", 1161, false},
		{"[2001:db8::1]:1161", 161, false, "2001:db8::1", 1161, false},
		{"192.0.2.1:1161", 161, true, "", 0, true},
		{"192.0.2.1", 0, true, "", 0, true},
		{"hostname", 161, false, "", 0, true},
	}
	for _, test := range tests {
		ip, port, err := deviceAddress(test.address, test.port, test.changed)
		if (err != nil) != test.wantErr || ip != test.wantIP || port != test.wantPort {
			t.Errorf("deviceAddress(%q) = %q, %d, %v", test.address, ip, port, err)
		}
	}
}

func TestSessionOptions(t *testing.T) {
	tests := []struct {
		name    string
		options walkOptions
		version gosnmp.SnmpVersion
		wantErr string
	}{
		{name: "default v2c", options: walkOptions{timeout: 10}, version: gosnmp.Version2c},
		{name: "v1", options: walkOptions{version: "1", timeout: 10}, version: gosnmp.Version1},
		{name: "v3 inferred", options: walkOptions{user: "admin", timeout: 10}, version: gosnmp.Version3},
		{name: "v3 auth", options: walkOptions{user: "admin", authProtocol: "SHA", authKey: "secret123", timeout: 10}, version: gosnmp.Version3},
		{name: "v3 privacy without auth", options: walkOptions{user: "admin", privProtocol: "AES", privKey: "secret123", timeout: 10}, wantErr: "requires authentication"},
		{name: "v3 mismatched level", options: walkOptions{user: "admin", level: "authPriv", timeout: 10}, wantErr: "does not match"},
		{name: "unsupported version", options: walkOptions{version: "4", timeout: 10}, wantErr: "unsupported"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			session, err := newSession(&test.options, "192.0.2.1", 161)
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("expected error containing %q, got %v", test.wantErr, err)
				}
				return
			}
			if err != nil || session.Version != test.version {
				t.Fatalf("session = %#v, err = %v", session, err)
			}
		})
	}
}

func TestFormatPDU(t *testing.T) {
	tests := []struct {
		pdu  gosnmp.SnmpPDU
		want string
	}{
		{gosnmp.SnmpPDU{Name: ".1.2.3", Type: gosnmp.OctetString, Value: []byte("router")}, ".1.2.3 = STRING: router"},
		{gosnmp.SnmpPDU{Name: ".1.2.3", Type: gosnmp.OctetString, Value: []byte{0, 255}}, ".1.2.3 = Hex-STRING: 00 FF"},
		{gosnmp.SnmpPDU{Name: ".1.2.3", Type: gosnmp.Counter64, Value: uint64(42)}, ".1.2.3 = Counter64: 42"},
	}
	for _, test := range tests {
		if got := formatPDU(test.pdu); got != test.want {
			t.Errorf("formatPDU(%v) = %q, want %q", test.pdu, got, test.want)
		}
	}
}

func TestWalkCommandValidation(t *testing.T) {
	cmd := NewSNMPCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"walk", "192.0.2.1", "1.3.6.1", "--oid", "1.3.6.1.2.1"})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "either as an argument or with --oid") {
		t.Fatalf("expected conflicting OID error, got %v", err)
	}
}
