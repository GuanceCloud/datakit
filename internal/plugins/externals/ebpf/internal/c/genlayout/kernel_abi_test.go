// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestKernelABI(t *testing.T) {
	root, err := findRepoRoot()
	if err != nil {
		t.Fatal(err)
	}
	cc, err := findCC()
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "kernel_abi.c")
	const program = `
#include <assert.h>
#include <stddef.h>
#include <stdint.h>
#include <string.h>
#include <linux/types.h>
static __u32 stack_words[] = {0xdeadbeef, 4, 5, 6, 7, 8, 9};
static int mock_read(void *dst, unsigned int size, const void *src) {
    uintptr_t addr = (uintptr_t)src;
    if (addr >= 0x1000 && addr < 0x1000 + sizeof(stack_words)) {
        src = (const char *)stack_words + addr - 0x1000;
    }
    memcpy(dst, src, size);
    return 0;
}
#define bpf_probe_read mock_read
#ifndef DK_KERNEL_32BIT
struct test_regs { __u64 ax; };
#define PT_REGS_RC(x) ((x)->ax)
#endif
#include "kernel_abi.h"
#include "tp_arg.h"
int main(void) {
    assert(offsetof(struct dk_trace_sock_state, skaddr) == 8);
    assert(offsetof(struct dk_trace_sock_state, oldstate) == 8 + DK_KPTR_SIZE);
    assert(offsetof(struct dk_trace_sock_state, newstate) == 12 + DK_KPTR_SIZE);
    __u64 poisoned_pointer = 0xa5a5a5a5c1234567ULL;
    void *ptr = NULL;
    assert(DK_READ_KERNEL_PTR(&ptr, &poisoned_pointer) == 0);
#ifdef DK_KERNEL_32BIT
    assert((uintptr_t)ptr == 0xc1234567);
    assert(sizeof(struct dk_pt_regs_32) == 68);
    assert(offsetof(tp_syscall_rw_args_t, fd) == 12);
    assert(offsetof(tp_syscall_rw_args_t, buf) == 16);
    assert(offsetof(tp_syscall_exit_args_t, ret) == 12);
    assert(sizeof(struct dk_user_iovec) == 8);
    struct {
        struct dk_pt_regs_32 regs;
        __u32 fifth;
    } frame = {0};
    frame.regs.ax = 1;
    frame.regs.dx = 2;
    frame.regs.cx = 3;
    frame.regs.sp = 0xdeadbeef;
    frame.regs.ss = 4;
    frame.fifth = 5;
    assert(PT_REGS_PARM1(&frame.regs) == 1);
    assert(PT_REGS_PARM2(&frame.regs) == 2);
    assert(PT_REGS_PARM3(&frame.regs) == 3);
    assert(PT_REGS_PARM4(&frame.regs) == 4);
    assert(PT_REGS_PARM5(&frame.regs) == 5);
    frame.regs.cs = 3;
    frame.regs.sp = 0x1000;
    assert(PT_REGS_PARM4(&frame.regs) == 4);
    assert(PT_GO_REGS_PARAM1(&frame.regs) == 4);
    frame.regs.ax = (__u32)-32;
    assert(DK_REGS_RC_SIGNED(&frame.regs) == -32);
    assert(DK_REGS_RC_INT32(&frame.regs) == -32);
#else
    assert((uintptr_t)ptr == poisoned_pointer);
    struct test_regs regs = { .ax = (__u32)-11 };
    assert(DK_REGS_RC_INT32(&regs) == -11);
    regs.ax = (__u64)-32;
    assert(DK_REGS_RC_SIGNED(&regs) == -32);
    regs.ax = 0x100000000ULL;
    assert(DK_REGS_RC_SIGNED(&regs) == 0x100000000ULL);
    assert(offsetof(tp_syscall_rw_args_t, fd) == 16);
    assert(offsetof(tp_syscall_rw_args_t, buf) == 24);
    assert(offsetof(tp_syscall_exit_args_t, ret) == 16);
    assert(sizeof(struct dk_user_iovec) == 16);
#endif
    return 0;
}
`
	if err := os.WriteFile(source, []byte(program), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "386"} {
		t.Run(arch, func(t *testing.T) {
			binary := filepath.Join(dir, arch)
			args := []string{"-Wall", "-Wextra", "-Werror", "-I" + filepath.Join(root, "internal/plugins/externals/ebpf/internal/c/common"),
				"-I" + filepath.Join(root, "internal/plugins/externals/ebpf/internal/c/apiflow"), source, "-o", binary}
			if arch == "386" {
				args = append(args, "-DDK_KERNEL_32BIT=1")
			}
			if out, err := exec.Command(cc, args...).CombinedOutput(); err != nil {
				t.Fatalf("compile kernel ABI check: %v\n%s", err, out)
			}
			if out, err := exec.Command(binary).CombinedOutput(); err != nil {
				t.Fatalf("kernel ABI check: %v\n%s", err, out)
			}
		})
	}
}
