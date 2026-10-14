/* SPDX-License-Identifier: (LGPL-2.1 OR BSD-2-Clause) */
#ifndef __TP_ARG_H_
#define __TP_ARG_H_

#include "kernel_abi.h"
#include <linux/types.h>

/* Syscall tracepoint slots use the kernel's native long, not BPF's long. */
typedef struct tp_syscall_exit_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_long ret;
} tp_syscall_exit_args_t;

typedef struct tp_syscall_close_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_ulong fd;
} tp_syscall_close_args_t;

typedef struct tp_syscall_send_recv_msg_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_ulong fd;
    dk_kernel_ulong user_msghdr;
    dk_kernel_ulong flags;
} tp_syscall_send_recv_msg_args_t;

typedef struct tp_syscall_rw_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_ulong fd;
    dk_kernel_ulong buf;
    dk_kernel_ulong count;
    dk_kernel_ulong flags;
} tp_syscall_rw_args_t;

typedef struct tp_syscall_rw_v_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_ulong fd;
    dk_kernel_ulong vec;
    dk_kernel_ulong vlen;
} tp_syscall_rw_v_args_t;

typedef struct tp_syscall_sendfile_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_long out_fd;
    dk_kernel_long in_fd;
    dk_kernel_ulong offset;
    dk_kernel_ulong count;
} tp_syscall_sendfile_args_t;

struct dk_user_iovec
{
    dk_kernel_ulong iov_base;
    dk_kernel_ulong iov_len;
};

struct dk_user_msghdr_prefix
{
    dk_kernel_ulong name;
    dk_kernel_ulong name_length_slot;
    dk_kernel_ulong iov;
    dk_kernel_ulong iovlen;
};

typedef struct tp_syscall_socketcall_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_ulong call;
    dk_kernel_ulong args;
} tp_syscall_socketcall_args_t;

typedef struct tp_syscall_splice_args
{
    __u64 _common;
    dk_kernel_long _syscall_nr;
    dk_kernel_long in_fd;
    dk_kernel_ulong in_offset;
    dk_kernel_long out_fd;
    dk_kernel_ulong out_offset;
    dk_kernel_ulong count;
    dk_kernel_ulong flags;
} tp_syscall_splice_args_t;

#endif
