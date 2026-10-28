/* SPDX-License-Identifier: (LGPL-2.1 OR BSD-2-Clause) */
#ifndef __DK_KERNEL_ABI_H__
#define __DK_KERNEL_ABI_H__

/* The BPF target is always LP64; kernel pointers need their own width. */
#ifdef DK_KERNEL_32BIT
#define DK_KPTR_SIZE 4
typedef __u32 dk_kernel_ulong;
typedef __s32 dk_kernel_long;
#else
#define DK_KPTR_SIZE 8
typedef __u64 dk_kernel_ulong;
typedef __s64 dk_kernel_long;
#endif

/* Tracepoint common header is eight bytes on every native kernel ABI. */
struct dk_trace_sock_state
{
    __u64 common;
    dk_kernel_ulong skaddr;
    __s32 oldstate;
    __s32 newstate;
};

/* tcp_event_sk_skb stores the skb pointer before the socket pointer. */
struct dk_trace_tcp_retransmit
{
    __u64 common;
    dk_kernel_ulong skbaddr;
    dk_kernel_ulong skaddr;
};

/* Register values are unsigned addresses; signed syscall results need widening.
 */
#define DK_REGS_RC_SIGNED(x) ((__s64)(dk_kernel_long)PT_REGS_RC(x))
/* Protocol sendmsg/recvmsg/sendpage return int, even on LP64 kernels.
 * The upper register bits do not sign-extend an int result on x86-64. */
#define DK_REGS_RC_INT32(x) ((__s64)(__s32)PT_REGS_RC(x))

/* Zero extend 32-bit kernel addresses before using BPF's 64-bit pointers. */
#define DK_READ_KERNEL_PTR(dst, src)                                                               \
    ({                                                                                             \
        __u64 dk_ptr_value = 0;                                                                    \
        int dk_ptr_err = bpf_probe_read(&dk_ptr_value, DK_KPTR_SIZE, (src));                       \
        *(dst) = (typeof(*(dst)))dk_ptr_value;                                                     \
        dk_ptr_err;                                                                                \
    })

#ifdef DK_KERNEL_32BIT
struct dk_pt_regs_32
{
    __u32 bx, cx, dx, si, di, bp, ax, ds, es, fs, gs;
    __u32 orig_ax, ip, cs, flags, sp, ss;
};

#define DK_PT_32(x) ((struct dk_pt_regs_32 *)(x))

static __always_inline unsigned long dk_kernel_stack_pointer(void *ctx)
{
    /* Linux before 5.3 does not save sp on a kernel-mode i386 trap.
     * The loader rewrites this opaque immediate for the running kernel,
     * including objects which cannot use global data on older kernels. */
    volatile __u64 legacy_frame = 0x54A17EAD00000024ULL;
    __u32 cs = 0;
    __u32 sp = 0;
    /* Older verifiers reject a load through a ctx pointer after arithmetic.
     * Read these slots through the helper before selecting a stack address. */
    bpf_probe_read(&cs, sizeof(cs), &DK_PT_32(ctx)->cs);
    if (legacy_frame && (cs & 3) == 0)
    {
        return (unsigned long)&DK_PT_32(ctx)->sp;
    }
    bpf_probe_read(&sp, sizeof(sp), &DK_PT_32(ctx)->sp);
    return sp;
}

#define DK_PT_STACK_PARM(x, n)                                                                     \
    ({                                                                                             \
        unsigned long dk_arg = 0;                                                                  \
        bpf_probe_read(&dk_arg, DK_KPTR_SIZE,                                                      \
                       (void *)(dk_kernel_stack_pointer(x) + DK_KPTR_SIZE * (n)));                 \
        dk_arg;                                                                                    \
    })

/* CONFIG_X86_32 uses -mregparm=3, then 4-byte stack arguments. */
#define PT_REGS_PARM1(x) ((unsigned long)DK_PT_32(x)->ax)
#define PT_REGS_PARM2(x) ((unsigned long)DK_PT_32(x)->dx)
#define PT_REGS_PARM3(x) ((unsigned long)DK_PT_32(x)->cx)
#define PT_REGS_PARM4(x) DK_PT_STACK_PARM(x, 1)
#define PT_REGS_PARM5(x) DK_PT_STACK_PARM(x, 2)
#define PT_REGS_PARM6(x) DK_PT_STACK_PARM(x, 3)
#define PT_REGS_PARM7(x) DK_PT_STACK_PARM(x, 4)
#define PT_REGS_PARM8(x) DK_PT_STACK_PARM(x, 5)
#define PT_REGS_PARM9(x) DK_PT_STACK_PARM(x, 6)
#define PT_REGS_RC(x) ((unsigned long)DK_PT_32(x)->ax)
#define PT_REGS_RET(x) dk_kernel_stack_pointer(x)
#define PT_REGS_FP(x) ((unsigned long)DK_PT_32(x)->bp)
#define PT_REGS_SP(x) dk_kernel_stack_pointer(x)
#define PT_REGS_IP(x) ((unsigned long)DK_PT_32(x)->ip)

/* Go's 386 ABI passes arguments on the stack. */
#define PT_GO_REGS_PARAM1(x) DK_PT_STACK_PARM(x, 1)
#define PT_GO_REGS_PARAM2(x) DK_PT_STACK_PARM(x, 2)
#define PT_GO_REGS_PARAM3(x) DK_PT_STACK_PARM(x, 3)
#define PT_GO_REGS_PARAM4(x) DK_PT_STACK_PARM(x, 4)
#define PT_GO_REGS_PARAM5(x) DK_PT_STACK_PARM(x, 5)
#define PT_GO_REGS_PARAM6(x) DK_PT_STACK_PARM(x, 6)
#define PT_GO_REGS_PARAM7(x) DK_PT_STACK_PARM(x, 7)
#define PT_GO_REGS_PARAM8(x) DK_PT_STACK_PARM(x, 8)
#define PT_GO_REGS_PARAM9(x) DK_PT_STACK_PARM(x, 9)
#define PT_GO_REGS_GOROUTINE(x) 0
#endif

/* Native i386 userspace uses cdecl, unlike the kernel's regparm convention. */
#ifdef DK_KERNEL_32BIT
#define DK_USER_PARM(x, n)                                                                         \
    ({                                                                                             \
        __u32 dk_user_sp = 0, dk_user_arg = 0;                                                     \
        bpf_probe_read(&dk_user_sp, 4, &DK_PT_32(x)->sp);                                          \
        bpf_probe_read(&dk_user_arg, 4, (void *)(unsigned long)(dk_user_sp + 4 * (n)));            \
        (unsigned long)dk_user_arg;                                                                \
    })
#define DK_USER_PARM1(x) DK_USER_PARM(x, 1)
#define DK_USER_PARM2(x) DK_USER_PARM(x, 2)
#define DK_USER_PARM3(x) DK_USER_PARM(x, 3)
#define DK_USER_PARM4(x) DK_USER_PARM(x, 4)
#else
#define DK_USER_PARM1(x) PT_REGS_PARM1(x)
#define DK_USER_PARM2(x) PT_REGS_PARM2(x)
#define DK_USER_PARM3(x) PT_REGS_PARM3(x)
#define DK_USER_PARM4(x) PT_REGS_PARM4(x)
#endif

#endif
