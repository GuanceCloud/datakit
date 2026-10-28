// #include <linux/kconfig.h>
#include <uapi/linux/ptrace.h>
#include <uapi/linux/tcp.h>
#include <net/sock.h>
#include <linux/fdtable.h>

#include "bpfmap.h"
#include "../apiflow/tp_arg.h"
#include "bpf_helpers.h"
#include "offset.h"
#include "filter.h"
#include "../netflow/conn_stats.h"

static __always_inline void swap_u16(__u16 *v)
{
    *v = ((*v & 0x00FF) << 8) | ((*v & 0xFF00) >> 8);
}

static __always_inline int read_offset(struct offset_guess *dst)
{
    __u64 key = 0;

    struct offset_guess *ptr = (struct offset_guess *)bpf_map_lookup_elem(&bpfmap_offset_guess, &key);
    if (ptr == NULL)
    {
        return -1;
    }
    bpf_probe_read(dst, sizeof(struct offset_guess), ptr);
    return 0;
}

static __always_inline int update_offset(struct offset_guess *src)
{
    __u64 key = 0;
    bpf_map_update_elem(&bpfmap_offset_guess, &key, src, BPF_ANY);
    return 0;
}

static __always_inline __u32 read_netns(void *sknet)
{
    __u32 inum = 0;
#ifdef CONFIG_NET_NS
    struct net *netptr = NULL;
    // read the memory address of a net instance from *sknet,
    // possible_net_t has only one field: struct net *
    DK_READ_KERNEL_PTR(&netptr, sknet);

    bpf_probe_read(&inum, sizeof(inum), &netptr->ns.inum);
#endif
    return inum;
}

static __always_inline void read_netns_inum(struct sock *sk, struct offset_guess *status)
{

    struct net *sknet = NULL;

    int err = DK_READ_KERNEL_PTR(&sknet, (__u8 *)sk + status->offset_sk_net);
    if (err != 0 || sknet == NULL ||
        ((unsigned long)sknet & (DK_KPTR_SIZE - 1)) != 0)
    {
        status->err = ERR_G_NS_INUM;
        return;
    }
    // Candidate position is not a pointer-validity test. Userspace owns the
    // bounded search; net.ns.inum legitimately moved beyond 256 on new kernels.
    err = bpf_probe_read(&status->netns, sizeof(__u32), (__u8 *)sknet + status->offset_ns_common_inum);
    status->err = err != 0 ? ERR_G_NS_INUM : 0;
}

SEC("kprobe/sock_common_getsockopt")
int kprobe__sock_common_getsockopt(struct pt_regs *ctx)
{
    struct offset_guess status = {};
    if (read_offset(&status) != 0)
    {
        return 0;
    }

    if (skipConn(status.process_name, status.pid_tgid) != 0)
    {
        return 0;
    }
    if (status.conn_type != (CONN_L3_IPv4 | CONN_L4_TCP))
    {
        return 0;
    }

    struct socket *skt = (struct socket *)PT_REGS_PARM1(ctx);
    __u8 *skt_sk = NULL;
    DK_READ_KERNEL_PTR(&skt_sk, (__u8 *)skt + status.offset_socket_sk);
    if (skt_sk == NULL)
    {
        return 0;
    }
    bpf_probe_read(&status.sport_skt, sizeof(status.sport_skt), (__u8 *)skt_sk + status.offset_sk_num);
    if (status.sport_skt == 0 && status.offset_inet_sport != 0)
    {
        bpf_probe_read(&status.sport_skt, sizeof(status.sport_skt), (__u8 *)skt_sk + status.offset_inet_sport);
        swap_u16(&status.sport_skt);
    }
    bpf_probe_read(&status.dport_skt, sizeof(status.dport_skt), (__u8 *)skt_sk + status.offset_sk_dport);
    swap_u16(&status.dport_skt);
    bpf_probe_read(&status.family_skt, sizeof(status.family_skt), (__u8 *)skt_sk + status.offset_sk_family);
    bpf_probe_read(status.daddr_skt + 3, sizeof(__be32), (__u8 *)skt_sk + status.offset_sk_daddr);
    if (status.offset_sk_net != 0)
    {
        struct net *sknet = NULL;
        DK_READ_KERNEL_PTR(&sknet, (__u8 *)skt_sk + status.offset_sk_net);
        if (sknet != NULL)
        {
            bpf_probe_read(&status.netns_skt, sizeof(__u32), (__u8 *)sknet + status.offset_ns_common_inum);
        }
    }


    update_offset(&status);

    return 0;
}

SEC("kprobe/tcp_getsockopt")
int kprobe__tcp_getsockopt(struct pt_regs *ctx)
{
    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    int level = (int)PT_REGS_PARM2(ctx);
    int optname = (int)PT_REGS_PARM3(ctx);
    if (level != SOL_TCP || optname != TCP_INFO)
    {
        return 0;
    }

    struct offset_guess status = {};
    if (read_offset(&status) != 0)
    {
        return 0;
    }

    if (skipConn(status.process_name, status.pid_tgid) != 0)
    {
        return 0;
    }
    if (status.conn_type != (CONN_L3_IPv4 | CONN_L4_TCP))
    {
        return 0;
    }

    // src ip
    bpf_probe_read(status.daddr + 3, sizeof(__be32), (__u8 *)sk + status.offset_sk_daddr);

    bpf_probe_read(&status.dport, sizeof(__u16), (__u8 *)sk + status.offset_sk_dport);
    swap_u16(&status.dport);
    bpf_probe_read(&status.sport, sizeof(__u16), (__u8 *)sk + status.offset_inet_sport);
    swap_u16(&status.sport);

    read_netns_inum(sk, &status);
    status.state++;

    unsigned short family = AF_UNSPEC;
    // read_netns_inum(sk, status);

    bpf_probe_read(&family, sizeof(family), (__u8 *)sk + status.offset_sk_family);
    if (family == AF_INET)
    {
        status.meta = CONN_L3_IPv4;
    }
    else if (family == AF_INET6)
    {
        status.meta = CONN_L3_IPv6;
    }
    else
    {
        status.meta = CONN_L3_MASK; // unknown
    }

    // rtt
    bpf_probe_read(&status.rtt, sizeof(__u32), (__u8 *)sk + status.offset_tcp_sk_srtt_us);
    status.rtt >>= 3;
    bpf_probe_read(&status.rtt_var, sizeof(__u32), (__u8 *)sk + status.offset_tcp_sk_mdev_us);
    status.rtt_var >>= 2;
    bpf_probe_read(&status.segs_in, sizeof(status.segs_in),
                   (__u8 *)sk + status.offset_tcp_segs_in);
    bpf_probe_read(&status.segs_out, sizeof(status.segs_out),
                   (__u8 *)sk + status.offset_tcp_segs_out);

    update_offset(&status);
    return 0;
}

SEC("kprobe/tcp_v6_connect")
int kprobe__tcp_v6_connect(struct pt_regs *ctx)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();

    struct sock *sk = (struct sock *)PT_REGS_PARM1(ctx);
    bpf_map_update_elem(&bpfmap_tcpv6conn, &pid_tgid, &sk, BPF_ANY);
    return 0;
}

SEC("kretprobe/tcp_v6_connect")
int kretprobe__tcp_v6_connect(struct pt_regs *ctx)
{
    __u64 pid_tgid = bpf_get_current_pid_tgid();
    struct sock **skpp = bpf_map_lookup_elem(&bpfmap_tcpv6conn, &pid_tgid);
    if (skpp == NULL)
    {
        return 0;
    }
    struct sock *sk = *skpp;
    bpf_map_delete_elem(&bpfmap_tcpv6conn, &pid_tgid);

    struct offset_guess status = {};
    if (read_offset(&status) != 0)
    {
        return 0;
    }
    if (skipConn(status.process_name, status.pid_tgid) != 0)
    {
        return 0;
    }

    unsigned short family = AF_UNSPEC;
    // read_netns_inum(sk, status);

    bpf_probe_read(&family, sizeof(family), (__u8 *)sk + status.offset_sk_family);
    if (family == AF_INET)
    {
        status.meta = CONN_L3_IPv4;
    }
    else if (family == AF_INET6)
    {
        status.meta = CONN_L3_IPv6;
    }
    else
    {
        status.meta = CONN_L3_MASK; // unknown
    }

    bpf_probe_read(status.daddr, sizeof(__be32) * 4, (__u8 *)sk + status.offset_sk_v6_daddr);

    status.state++;
    update_offset(&status);

    return 0;
}

SEC("kprobe/ip_make_skb")
int kprobe__ip_make_skb(struct pt_regs *ctx)
{
    struct offset_guess status = {};
    if (read_offset(&status) != 0)
    {
        return 0;
    }
    if (skipConn(status.process_name, status.pid_tgid) != 0)
    {
        return 0;
    }
    if (status.conn_type != (CONN_L3_IPv4 | CONN_L4_UDP))
    {
        return 0;
    }
    struct flowi4 *fl4 = (struct flowi4 *)PT_REGS_PARM2(ctx);

    bpf_probe_read(status.daddr + 3, sizeof(__be32), (__u8 *)fl4 + status.offset_flowi4_daddr);
    bpf_probe_read(status.saddr + 3, sizeof(__be32), (__u8 *)fl4 + status.offset_flowi4_saddr);

    bpf_probe_read(&status.dport, sizeof(__u16), (__u8 *)fl4 + status.offset_flowi4_dport);
    swap_u16(&status.dport);

    status.state++;
    update_offset(&status);

    return 0;
}

SEC("kprobe/ip6_make_skb")
int kprobe__ip6_make_skb(struct pt_regs *ctx)
{
    struct offset_guess status = {};
    if (read_offset(&status) != 0 ||
        skipConn(status.process_name, status.pid_tgid) != 0 ||
        status.conn_type != (CONN_L3_IPv6 | CONN_L4_UDP))
    {
        return 0;
    }
    void *flow = (void *)(PT_REGS_PARM9(ctx) + status.offset_inet_cork_fl);
    bpf_probe_read(status.saddr, sizeof(status.saddr),
                   (__u8 *)flow + status.offset_flowi6_saddr);
    bpf_probe_read(status.daddr, sizeof(status.daddr),
                   (__u8 *)flow + status.offset_flowi6_daddr);
    bpf_probe_read(&status.sport, sizeof(status.sport),
                   (__u8 *)flow + status.offset_flowi6_sport);
    bpf_probe_read(&status.dport, sizeof(status.dport),
                   (__u8 *)flow + status.offset_flowi6_dport);
    swap_u16(&status.sport);
    swap_u16(&status.dport);
    status.state++;
    update_offset(&status);
    return 0;
}

char _license[] SEC("license") = "GPL";
// this number will be interpreted by eBPF(Cilium) elf-loader
// to set the current running kernel version
__u32 _version SEC("version") = 0xFFFFFFFE;
