//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Execute the actual ARM64 accessors on a mocked register/stack frame, so an
// amd64 CI host also checks the boundary between x7 and the first stack slot.
func TestARM64KernelStackArgument(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("requires a 64-bit C host")
	}
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	cc, err := findCC()
	if err != nil {
		t.Skip(err)
	}
	header, err := os.ReadFile(filepath.Join(root, "internal/plugins/externals/ebpf/internal/c/common/bpf_helpers.h"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(header)
	_, stack, ok := strings.Cut(text, "#define PT_REGS_STACK_PARM")
	if !ok {
		t.Fatal("stack accessor not found")
	}
	stack, _, ok = strings.Cut(stack, "\n#if defined(DK_KERNEL_32BIT)")
	if !ok {
		t.Fatal("stack accessor boundary not found")
	}
	_, arm, ok := strings.Cut(text, "#elif defined(__aarch64__)")
	if !ok {
		t.Fatal("ARM64 accessors not found")
	}
	arm, _, ok = strings.Cut(arm, "\n#endif")
	if !ok {
		t.Fatal("ARM64 accessor boundary not found")
	}
	program := `
#include <assert.h>
#include <stdint.h>
#include <string.h>
struct regs { unsigned long regs[31]; unsigned long sp; };
static int mock_read(void *dst, int n, const void *src) { memcpy(dst,src,n); return 0; }
#define bpf_probe_read mock_read
#define PT_REGS_STACK_PARM` + stack + arm + `
int main(void) {
    unsigned long stack[] = {9, 0xdeadbeef};
    struct regs frame = { .regs={1,2,3,4,5,6,7,8}, .sp=(uintptr_t)stack };
    struct regs *ctx=&frame;
    assert(PT_REGS_PARM1(ctx)==1);
    assert(PT_REGS_PARM7(ctx)==7);
    assert(PT_REGS_PARM8(ctx)==8);
    assert(PT_REGS_PARM9(ctx)==9);
    return 0;
}
`
	dir := t.TempDir()
	source, binary := filepath.Join(dir, "arm64-args.c"), filepath.Join(dir, "arm64-args")
	if err := os.WriteFile(source, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(cc, "-Wall", "-Wextra", "-Werror", source, "-o", binary).CombinedOutput(); err != nil {
		t.Fatalf("compile ARM64 argument check: %v\n%s", err, out)
	}
	if out, err := exec.Command(binary).CombinedOutput(); err != nil {
		t.Fatalf("ARM64 argument check: %v\n%s", err, out)
	}
}
