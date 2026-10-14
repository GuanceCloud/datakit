#include <net/netfilter/nf_conntrack_tuple.h>
#include <net/netfilter/nf_conntrack.h>
#include <net/netfilter/nf_nat.h>

#include "../netflow/conn_stats.h"

#include "load_const.h"
#include "offset_read.h"
#include "bpf_helpers.h"

#include "maps.h"
#include "utils.h"

static __always_inline __u64 load_offset_origin_tuple()
{
    __u64 var = 0;
    LOAD_OFFSET(offset_ct_origin_tuple, var);
    return var;
}

static __always_inline __u64 load_offset_reply_tuple()
{
    __u64 var = 0;
    LOAD_OFFSET(offset_ct_reply_tuple, var);
    return var;
}

static __always_inline __u64 load_offset_ct_net()
{
    __u64 var = 0;
    LOAD_OFFSET(offset_ct_net, var);
    return var;
}

static __always_inline __u64 load_offset_ct_ns_common_inum()
{
    __u64 var = 0;
    LOAD_OFFSET(offset_ct_ns_common_inum, var);
    return var;
}

static __always_inline void swap_u16(__u16 *v)
{
    *v = __builtin_bswap16(*v);
}

static __always_inline void ct_get_netns(struct nf_conn *ct, struct nf_origin_tuple *tuple)
{
    struct net *sknet = NULL;
    __u64 offset = load_offset_ct_net();
    if (offset == 0)
    {
        tuple->netns = 0;
        return;
    }
    DK_READ_KERNEL_PTR(&sknet, dk_offset_ptr(ct, offset));
    offset = load_offset_ct_ns_common_inum();
    if (sknet == NULL || offset == 0)
    {
        tuple->netns = 0;
        return;
    }
    DK_READ_VALUE(tuple->netns, sknet, offset);
}

static __always_inline int get_nf_tuple_info(struct nf_conn *ct, struct nf_origin_tuple *conn,
                                             struct nf_reply_tuple *value)
{
    if (ct == NULL || conn == NULL || value == NULL)
    {
        return -1;
    }

    __u64 offset_origin = load_offset_origin_tuple();
    __u64 offset_reply = load_offset_reply_tuple();

    struct nf_conntrack_tuple *origin = DK_PTR_AT(struct nf_conntrack_tuple, ct, offset_origin);
    struct nf_conntrack_tuple *reply = DK_PTR_AT(struct nf_conntrack_tuple, ct, offset_reply);

    // l3num: AF_INET or AF_INET6
    __u16 l3num = 0;
    bpf_probe_read(&l3num, sizeof(__u16), &origin->src.l3num);
    switch (l3num)
    {
    case AF_INET:
        bpf_probe_read(conn->dst_ip + 3, sizeof(__u32), &origin->dst.u3.ip);

        bpf_probe_read(value->src_ip + 3, sizeof(__u32), &reply->src.u3.ip);
        break;
    case AF_INET6:
        bpf_probe_read(&conn->dst_ip, sizeof(__u32[4]), &origin->dst.u3.ip6);

        bpf_probe_read(&value->src_ip, sizeof(__u32[4]), &reply->src.u3.ip6);
        break;
    default:
        return -1;
    }

    conn->family = l3num;

    // l4proto: IPPROTO_TCP or IPPROTO_UDP
    __u8 l4proto = 0;
    bpf_probe_read(&l4proto, sizeof(__u8), &origin->dst.protonum);
    switch (l4proto)
    {
    case IPPROTO_TCP:
        break;
    case IPPROTO_UDP:
        break;
    default:
        return -1;
    }

    conn->protocol = l4proto;

    bpf_probe_read(&conn->dst_port, sizeof(__u16), &origin->dst.u);
    swap_u16(&conn->dst_port);

    bpf_probe_read(&value->src_port, sizeof(__u16), &reply->src.u);
    swap_u16(&value->src_port);

    // filter without DNAPT
    if (((__u64 *)(conn->dst_ip))[0] == ((__u64 *)(value->src_ip))[0] &&
        ((__u64 *)(conn->dst_ip) + 1)[0] == ((__u64 *)(value->src_ip) + 1)[0] &&
        conn->dst_port == value->src_port

        // ignore SNAPT
        // ((__u64 *)(conn->src_ip))[0] == ((__u64 *)(value->dst_ip))[0] &&
        // ((__u64 *)(conn->src_ip) + 1)[0] == ((__u64 *)(value->dst_ip) + 1)[0] &&
        // conn->src_port == value->dst_port
    )
    {
        return 1;
    }

    /* Original source is needed only for a translated destination. Avoid
     * reading unused reply destinations on every ordinary packet. */
    if (l3num == AF_INET)
        bpf_probe_read(conn->src_ip + 3, sizeof(__u32), &origin->src.u3.ip);
    else
        bpf_probe_read(conn->src_ip, sizeof(conn->src_ip), &origin->src.u3.ip6);
    bpf_probe_read(&conn->src_port, sizeof(__u16), &origin->src.u);
    swap_u16(&conn->src_port);
    return 0;
}

static __always_inline int same_ip(__u32 a[4], __u32 b[4])
{
    return a[0] == b[0] && a[1] == b[1] && a[2] == b[2] && a[3] == b[3];
}
static __always_inline int same_origin(struct nf_origin_tuple *a, struct nf_origin_tuple *b)
{
    return same_ip(a->src_ip, b->src_ip) && same_ip(a->dst_ip, b->dst_ip) &&
           a->src_port == b->src_port && a->dst_port == b->dst_port && a->netns == b->netns &&
           a->family == b->family && a->protocol == b->protocol;
}

/* Runtime tracepoint format supplies these offsets, including the native pointer
 * width. No sk_buff or net_device layout is guessed for interface evidence. */
SEC("tracepoint/net/netif_receive_skb")
int tracepoint__netif_receive_skb(void *ctx)
{
    __u64 skb_offset = 0, name_offset = 0, skb = 0;
    LOAD_OFFSET(offset_ct_rx_skb, skb_offset);
    LOAD_OFFSET(offset_ct_rx_name, name_offset);
    if (skb_offset != 8)
        return 1;
#ifdef DK_KERNEL_32BIT
    if (name_offset != 16)
        return 1;
    __u32 pointer = 0;
    bpf_probe_read(&pointer, sizeof(pointer), (__u8 *)ctx + 8);
    skb = pointer;
    __u32 loc = 0;
    bpf_probe_read(&loc, sizeof(loc), (__u8 *)ctx + 16);
    const __u32 data_at = 20;
#else
    if (name_offset != 20)
        return 1;
    bpf_probe_read(&skb, sizeof(skb), (__u8 *)ctx + 8);
    __u32 loc = 0;
    bpf_probe_read(&loc, sizeof(loc), (__u8 *)ctx + 20);
    const __u32 data_at = 24;
#endif
    __u32 at = loc & 0xffff, size = loc >> 16;
    if (!skb || at != data_at || size < 2 || size > 16)
        return 1;
    struct nat_rx rx = {};
    /* Constant context access also works on verifiers predating bounded loops. */
    bpf_probe_read_str(rx.dev.name, sizeof(rx.dev.name), (__u8 *)ctx + data_at);
    bpf_map_delete_elem(&bpfmap_conntrack_rx, &skb);
    if (!bpf_map_lookup_elem(&bpfmap_conntrack_peers, &rx.dev))
        return 1;
    rx.seen = bpf_ktime_get_ns();
    if (bpf_map_update_elem(&bpfmap_conntrack_rx, &skb, &rx, BPF_ANY))
        record_conntrack_failure(2);
    /* Preserve other perf listeners on this shared tracepoint. */
    return 1;
}

static __always_inline void revision_begin(struct nat_revision *r)
{
    __sync_fetch_and_add(&r->writers, 1);
    __sync_fetch_and_add(&r->version, 1);
}
static __always_inline void revision_end(struct nat_revision *r)
{
    __sync_fetch_and_add(&r->version, 1);
    __sync_fetch_and_add(&r->writers, (__u64)-1);
}
static __always_inline struct nat_revision *get_revision(struct nf_origin_tuple *key)
{
    struct nat_revision *r = bpf_map_lookup_elem(&bpfmap_conntrack_revisions, key);
    if (!r)
    {
        struct nat_revision seed = {};
        seed.epoch = bpf_ktime_get_ns();
        bpf_map_update_elem(&bpfmap_conntrack_revisions, key, &seed, BPF_NOEXIST);
        r = bpf_map_lookup_elem(&bpfmap_conntrack_revisions, key);
    }
    return r;
}
static __always_inline void update_index(struct nf_origin_tuple *key, struct nat_index *value)
{
    if (bpf_map_update_elem(&bpfmap_conntrack_tuple, key, value, BPF_NOEXIST) == 0)
        return;
    struct nat_index *old = bpf_map_lookup_elem(&bpfmap_conntrack_tuple, key);
    if (!old)
    {
        record_conntrack_failure(0);
        return;
    }
    if (old->owner == value->owner && old->birth == value->birth)
    {
        if (old->blocked == 0)
        {
            old->epoch = 0;
            old->version = 0;
        }
        return;
    }
    /* The complete ownership scan may restore only this conflicting tuple. */
    __sync_fetch_and_add(&old->blocked, 1);
}

static __always_inline int observe_nat(__u64 owner, __u64 skb, int local_output)
{
    if (!owner || !skb)
        return 0;
    struct nat_rx rx = {};
    struct nat_rx *received = bpf_map_lookup_elem(&bpfmap_conntrack_rx, &skb);
    if (received)
        rx = *received;
    bpf_map_delete_elem(&bpfmap_conntrack_rx, &skb);
    __u64 now = bpf_ktime_get_ns();
    struct nat_record *record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &owner);
    struct nat_record seed = {};
    struct nf_reply_tuple reply = {};
    if (get_nf_tuple_info((struct nf_conn *)owner, &seed.origin, &reply) != 0)
        return 0;
    ct_get_netns((struct nf_conn *)owner, &seed.origin);
    if (!seed.origin.netns)
        return 0;
    if (local_output || (rx.local_ns && rx.local_ns == seed.origin.netns && rx.seen &&
                         now >= rx.seen && now - rx.seen < 1000000000ULL))
        seed.source_ns = seed.origin.netns;
    else if (rx.seen && now >= rx.seen && now - rx.seen < 1000000000ULL)
    {
        struct nat_peer *peer = bpf_map_lookup_elem(&bpfmap_conntrack_peers, &rx.dev);
        if (peer && peer->nat_ns == seed.origin.netns)
        {
            seed.source_ns = peer->socket_ns;
            seed.ingress = rx.dev;
        }
    }
    /* Packet origin is unknown without local-output or verified ingress evidence. */
    if (!seed.source_ns)
        return 0;
    __builtin_memcpy(seed.translated, reply.src_ip, sizeof(seed.translated));
    seed.port = reply.src_port;
    if (record && record->writers == 0 && record->pad2 == 0 &&
        record->source_ns == seed.source_ns && same_origin(&record->origin, &seed.origin) &&
        same_ip(record->translated, seed.translated) && record->port == seed.port &&
        now >= record->last_seen && now / 1000000000ULL == record->last_seen / 1000000000ULL)
    {
        /* Packet freshness still advances when membership/index work is
         * throttled. Rapid UDP socket reuse needs the current evidence time. */
        __sync_fetch_and_add(&record->writers, 1);
        __sync_fetch_and_add(&record->version, 1);
        record->last_seen = now;
        __sync_fetch_and_add(&record->version, 1);
        __sync_fetch_and_add(&record->writers, (__u64)-1);
        return 0;
    }
    struct nf_origin_tuple key = seed.origin;
    key.netns = seed.source_ns;
    struct nat_revision *revision = get_revision(&key);
    if (!revision)
    {
        record_conntrack_failure(1);
        return 0;
    }
    revision_begin(revision);
    if (!record)
    {
        seed.first_seen = now;
        seed.last_seen = now;
        seed.writers = 1;
        seed.version = 1;
        seed.revision_epoch = revision->epoch;
        int created =
            bpf_map_update_elem(&bpfmap_conntrack_owners, &owner, &seed, BPF_NOEXIST) == 0;
        record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &owner);
        if (!record)
        {
            record_conntrack_failure(1);
            struct nat_index gap = {};
            gap.owner = owner;
            gap.birth = now;
            gap.blocked = NAT_CAPACITY_GAP;
            gap.nat_ns = seed.origin.netns;
            gap.port = seed.port;
            __builtin_memcpy(gap.target, seed.translated, sizeof(gap.target));
            if (bpf_map_update_elem(&bpfmap_conntrack_tuple, &key, &gap, BPF_ANY))
            {
                /* A failed guard publication must not expose a singleton. */
                __sync_fetch_and_add(&revision->members, 1);
                record_conntrack_failure(0);
            }
            revision_end(revision);
            return 0;
        }
        if (created)
        {
            __sync_fetch_and_add(&revision->members, 1);
            __sync_fetch_and_add(&record->version, 1);
            __sync_fetch_and_add(&record->writers, (__u64)-1);
        }
    }
    else
    {
        __sync_fetch_and_add(&record->writers, 1);
        __sync_fetch_and_add(&record->version, 1);
        if (record->source_ns != seed.source_ns)
            record->pad2 = 1; /* One CT observed through conflicting source namespaces. */
        /* Never rewrite a published owner's identity. A missed destroy or
         * changed ingress makes this record unusable until reclamation. */
        if (record->revision_epoch != revision->epoch ||
            !same_origin(&record->origin, &seed.origin) ||
            !same_ip(record->translated, seed.translated) || record->port != seed.port)
            record->pad2 = 2;
        record->last_seen = now;
        __sync_fetch_and_add(&record->version, 1);
        __sync_fetch_and_add(&record->writers, (__u64)-1);
    }
    struct nat_index index = {};
    index.owner = owner;
    index.birth = record->first_seen;
    index.nat_ns = seed.origin.netns;
    index.port = seed.port;
    __builtin_memcpy(index.target, seed.translated, sizeof(index.target));
    update_index(&key, &index);
    revision_end(revision);
    return 0;
}

/* Legacy kernels call this from the separate IPv4/IPv6 NAT modules. */
SEC("kprobe/nf_nat_packet")
int kprobe__nf_nat_packet(struct pt_regs *ctx)
{
    if (PT_REGS_PARM2(ctx) >= IP_CT_IS_REPLY)
        return 0;
    __u32 hook = PT_REGS_PARM3(ctx);
    if (hook != NF_INET_PRE_ROUTING && hook != NF_INET_LOCAL_OUT)
        return 0;
    return observe_nat(PT_REGS_PARM1(ctx), PT_REGS_PARM4(ctx), hook == NF_INET_LOCAL_OUT);
}

/* Modern nf_nat_packet can be inlined into nf_nat_inet_fn. The protocol
 * manipulator lives in a separate translation unit and sees actual DNAT. */
SEC("kprobe/nf_nat_manip_pkt")
int kprobe__nf_nat_manip_pkt(struct pt_regs *ctx)
{
    if (PT_REGS_PARM3(ctx) != NF_NAT_MANIP_DST || PT_REGS_PARM4(ctx) != IP_CT_DIR_ORIGINAL)
        return 0;
    return observe_nat(PT_REGS_PARM2(ctx), PT_REGS_PARM1(ctx), 0);
}
static __always_inline int remember_local_output(struct pt_regs *ctx)
{
    __u64 net = PT_REGS_PARM1(ctx), skb = PT_REGS_PARM3(ctx);
    __u64 offset = load_offset_ct_ns_common_inum();
    if (!net || !skb || !offset)
        return 0;
    struct nat_rx rx = {};
    DK_READ_VALUE(rx.local_ns, (void *)net, offset);
    if (!rx.local_ns)
        return 0;
    rx.seen = bpf_ktime_get_ns();
    if (bpf_map_update_elem(&bpfmap_conntrack_rx, &skb, &rx, BPF_ANY))
        record_conntrack_failure(2);
    return 0;
}
SEC("kprobe/__ip_local_out")
int kprobe___ip_local_out(struct pt_regs *ctx)
{
    return remember_local_output(ctx);
}
SEC("kprobe/__ip6_local_out")
int kprobe___ip6_local_out(struct pt_regs *ctx)
{
    return remember_local_output(ctx);
}

static __always_inline int retire_owner(__u64 owner, __u64 birth, __u64 last)
{
    struct nat_record *record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &owner);
    if (!record ||
        (birth && (record->writers || record->first_seen != birth || record->last_seen != last)))
        return 0;
    struct nf_origin_tuple key = record->origin;
    key.netns = record->source_ns;
    struct nat_revision *r = bpf_map_lookup_elem(&bpfmap_conntrack_revisions, &key);
    if (!r || record->revision_epoch != r->epoch)
    {
        bpf_map_delete_elem(&bpfmap_conntrack_owners, &owner);
        return 0;
    }
    revision_begin(r);
    /* Maintenance must recheck after entering the same publication boundary. */
    if (birth && (record->writers || record->first_seen != birth || record->last_seen != last))
    {
        revision_end(r);
        return 0;
    }
    struct nat_index *index = bpf_map_lookup_elem(&bpfmap_conntrack_tuple, &key);
    if (index && index->owner == owner && index->blocked == 0)
        bpf_map_delete_elem(&bpfmap_conntrack_tuple, &key);
    if (bpf_map_delete_elem(&bpfmap_conntrack_owners, &owner) == 0)
        __sync_fetch_and_add(&r->members, (__u64)-1);
    revision_end(r);
    if (r->members == 0 && r->writers == 0)
    {
        bpf_map_delete_elem(&bpfmap_conntrack_tuple, &key);
        bpf_map_delete_elem(&bpfmap_conntrack_revisions, &key);
    }
    return 0;
}

SEC("kprobe/nf_ct_delete")
int kprobe__nf_ct_delete(struct pt_regs *ctx)
{
    return retire_owner(PT_REGS_PARM1(ctx), 0, 0);
}

/* Final reclamation also covers namespace teardown and missed early delete. */
SEC("kprobe/nf_conntrack_free")
int kprobe__nf_conntrack_free(struct pt_regs *ctx)
{
    return retire_owner(PT_REGS_PARM1(ctx), 0, 0);
}

/* A private Unix socket invokes bounded maintenance through the same atomics
 * as producers; userspace never overwrites live membership counts. */
SEC("socket/nat_maintenance")
int socket__nat_maintenance(struct __sk_buff *skb)
{
    struct nat_command cmd = {};
    if (bpf_skb_load_bytes(skb, 0, &cmd, sizeof(cmd)) != 0)
        return skb->len;
    if (cmd.op == 1)
        retire_owner(cmd.owner, cmd.birth, cmd.last_seen);
    return skb->len;
}

struct nat_prune_command
{
    struct nf_origin_tuple key;
    __u32 pad;
    __u64 epoch;
    __u64 version;
};
SEC("socket/nat_prune")
int socket__nat_prune(struct __sk_buff *skb)
{
    struct nat_prune_command cmd = {};
    if (bpf_skb_load_bytes(skb, 0, &cmd, sizeof(cmd)))
        return skb->len;
    struct nat_revision *r = bpf_map_lookup_elem(&bpfmap_conntrack_revisions, &cmd.key);
    if (!r || r->epoch != cmd.epoch || r->version != cmd.version || r->writers || r->members)
        return skb->len;
    revision_begin(r);
    if (r->members == 0 && r->writers == 1)
    {
        bpf_map_delete_elem(&bpfmap_conntrack_tuple, &cmd.key);
        bpf_map_delete_elem(&bpfmap_conntrack_revisions, &cmd.key);
    }
    revision_end(r);
    return skb->len;
}

SEC("kprobe/__kfree_skb")
int kprobe___kfree_skb(struct pt_regs *ctx)
{
    __u64 skb = PT_REGS_PARM1(ctx);
    bpf_map_delete_elem(&bpfmap_conntrack_rx, &skb);
    return 0;
}

char _license[] SEC("license") = "GPL";
__u32 _version SEC("version") = 0xFFFFFFFE;
