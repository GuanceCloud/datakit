// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package run

import (
	"testing"

	"github.com/BurntSushi/toml"
)

func TestNativeI386Kernel(t *testing.T) {
	for _, arch := range []string{"i386", "i486", "i586", "i686"} {
		if !nativeI386Kernel(arch) {
			t.Fatalf("reject native kernel: %s", arch)
		}
	}
	for _, arch := range []string{"x86_64", "amd64", "armv7l", "", "i686-suffix"} {
		if nativeI386Kernel(arch) {
			t.Fatalf("accepted incompatible kernel: %s", arch)
		}
	}
}
func TestUDPConfiguration(t *testing.T) {
	var flag Flag
	if _, err := toml.Decode("[ebpf_net]\nenable_udp = true\n", &flag); err != nil {
		t.Fatal(err)
	}
	if !flag.EBPFNet.EnableUDP {
		t.Fatal("UDP TOML setting ignored")
	}
	// Environment and CLI options use the same option consumed by parseFlags.
	t.Setenv(EnvPrefix+"NETFLOW_UDP", "true")
	readEnv(&flag)
	if !flag.EBPFNet.EnableUDP {
		t.Fatal("UDP environment setting ignored")
	}
	t.Setenv(EnvPrefix+"NETFLOW_UDP", "false")
	readEnv(&flag)
	if flag.EBPFNet.EnableUDP {
		t.Fatal("UDP environment cannot disable collection")
	}
}
