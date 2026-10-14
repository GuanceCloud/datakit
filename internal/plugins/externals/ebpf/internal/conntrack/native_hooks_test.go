// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package conntrack

import "testing"

func TestNativeConntrackHooks(t *testing.T) {
	source := HookSelection{InsertSymbol: conntrackConfirmSymbol, InsertSymbols: []string{conntrackConfirmSymbol, conntrackHashInsertSymbol}, DeleteSymbol: "nf_ct_delete"}
	got := nativeConntrackHooks(source, "386")
	if got.InsertSymbol != conntrackHashInsertSymbol || len(got.InsertSymbols) != 1 || got.DeleteSymbol != "nf_ct_delete" {
		t.Fatalf("unsafe native hooks: %+v", got)
	}
	if len(source.InsertSymbols) != 2 {
		t.Fatal("filter mutated shared symbol list")
	}
	none := nativeConntrackHooks(HookSelection{InsertSymbols: []string{conntrackConfirmSymbol}}, "386")
	if none.InsertSymbol != "" || len(none.InsertSymbols) != 0 {
		t.Fatalf("skb hook enabled without native offset: %+v", none)
	}
	if nativeConntrackHooks(source, "amd64").InsertSymbol != conntrackConfirmSymbol {
		t.Fatal("64-bit hook changed")
	}
}
