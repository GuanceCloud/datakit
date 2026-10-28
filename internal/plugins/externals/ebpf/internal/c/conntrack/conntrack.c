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
                                             struct nf_reply_tuple *value, void *reply_override, int packet_alias)
{
    if (ct == NULL || conn == NULL || value == NULL)
    {
        return -1;
    }

    __u64 offset_origin = load_offset_origin_tuple();
    __u64 offset_reply = load_offset_reply_tuple();

    struct nf_conntrack_tuple *origin = DK_PTR_AT(struct nf_conntrack_tuple, ct, offset_origin);
    struct nf_conntrack_tuple *reply = DK_PTR_AT(struct nf_conntrack_tuple, ct, offset_reply);
    if (reply_override)
        reply = reply_override;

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

    /* Packet role correlation is TCP-only; keep UDP in its original NAT view. */
    if (packet_alias && l4proto != IPPROTO_TCP)
        return 1;

    conn->protocol = l4proto;
    if (reply_override)
    {
        __u16 reply_family = 0;
        __u8 reply_protocol = 0;
        bpf_probe_read(&reply_family, sizeof(reply_family), &reply->src.l3num);
        bpf_probe_read(&reply_protocol, sizeof(reply_protocol), &reply->dst.protonum);
        if (reply_family != l3num || reply_protocol != l4proto)
            return -1;
    }

    bpf_probe_read(&conn->dst_port, sizeof(__u16), &origin->dst.u);
    swap_u16(&conn->dst_port);

    bpf_probe_read(&value->src_port, sizeof(__u16), &reply->src.u);
    swap_u16(&value->src_port);

    int dnat = conn->dst_ip[0] != value->src_ip[0] || conn->dst_ip[1] != value->src_ip[1] ||
               conn->dst_ip[2] != value->src_ip[2] || conn->dst_ip[3] != value->src_ip[3] ||
               conn->dst_port != value->src_port;
    if (!dnat && !packet_alias)
        return 1;

    if (l3num == AF_INET)
        bpf_probe_read(conn->src_ip + 3, sizeof(__u32), &origin->src.u3.ip);
    else
        bpf_probe_read(conn->src_ip, sizeof(conn->src_ip), &origin->src.u3.ip6);
    bpf_probe_read(&conn->src_port, sizeof(__u16), &origin->src.u);
    swap_u16(&conn->src_port);
    if (packet_alias)
    {
        if (l3num == AF_INET)
            bpf_probe_read(value->dst_ip + 3, sizeof(__u32), &reply->dst.u3.ip);
        else
            bpf_probe_read(value->dst_ip, sizeof(value->dst_ip), &reply->dst.u3.ip6);
        bpf_probe_read(&value->dst_port, sizeof(__u16), &reply->dst.u);
        swap_u16(&value->dst_port);
        if (!dnat && conn->src_ip[0] == value->dst_ip[0] &&
            conn->src_ip[1] == value->dst_ip[1] && conn->src_ip[2] == value->dst_ip[2] &&
            conn->src_ip[3] == value->dst_ip[3] && conn->src_port == value->dst_port)
            return 1;
    }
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
    struct nat_peer *peer = bpf_map_lookup_elem(&bpfmap_conntrack_peers, &rx.dev);
    __u64 now = bpf_ktime_get_ns();
    struct nat_rx *prior = bpf_map_lookup_elem(&bpfmap_conntrack_rx, &skb);
    if (peer && prior && prior->local_ns == peer->socket_ns && prior->seen && now >= prior->seen &&
        now - prior->seen < 1000000000ULL)
    {
        rx.socket = prior->socket;
        rx.socket_birth = prior->socket_birth;
    }
    /* Local IPVS services traverse loopback before their DNAT publication.
     * Keep the earlier local-output proof; the CT namespace and full tuple
     * still have to match before it can be consumed. */
    if (!peer && prior && prior->local_ns && prior->seen && now >= prior->seen &&
        now - prior->seen < 1000000000ULL && rx.dev.name[0] == 'l' && rx.dev.name[1] == 'o' &&
        rx.dev.name[2] == 0)
        return 1;
    bpf_map_delete_elem(&bpfmap_conntrack_rx, &skb);
    if (!peer)
        return 1;
    rx.seen = now;
    if (bpf_map_update_elem(&bpfmap_conntrack_rx, &skb, &rx, BPF_ANY))
        record_conntrack_failure(2);
    /* Preserve other perf listeners on this shared tracepoint. */
    return 1;
}

/* Bind packet-proven DNAT to the exact TCP allocation before its conntrack
 * owner can be removed or its tuple reused. Existing snapshot fields carry the
 * evidence until the flow consumer commits its counters; no history queue is
 * required. A verified ingress may carry the original local-output token. */
static __always_inline void bind_socket_nat(struct nat_rx *rx, struct nat_record *nat)
{
    if (!rx->socket || !rx->socket_birth)
        return;
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &rx->socket);
    if (!id || id->birth != rx->socket_birth || (id->conn.meta & CONN_L4_MASK) != CONN_L4_TCP ||
        id->conn.netns != nat->source_ns ||
        ((id->conn.meta & CONN_L3_MASK) == CONN_L3_IPv4 ? nat->origin.family != AF_INET
                                                        : nat->origin.family != AF_INET6) ||
        id->conn.sport != nat->origin.src_port || id->conn.dport != nat->origin.dst_port ||
        !same_ip(id->conn.saddr, nat->origin.src_ip) ||
        !same_ip(id->conn.daddr, nat->origin.dst_ip))
        return;
    struct flow_key key = {};
    key.socket = rx->socket;
    key.birth = rx->socket_birth;
    key.conn = id->conn;
    struct flow_snapshot *flow = bpf_map_lookup_elem(&bpfmap_flows, &key);
    if (!flow)
        return;
    __u32 state = flow->stats.flags & NAT_SOCKET_COUNT_MASK;
    if (state > NAT_SOCKET_CLAIM ||
        (state == NAT_SOCKET_CLAIM && (flow->stats.flags & NAT_SOCKET_READY) &&
         flow->stats.nat_dport == nat->port && same_ip(flow->stats.nat_daddr, nat->translated)))
        return;
    __sync_fetch_and_add(&flow->writers, 1);
    __sync_fetch_and_add(&flow->version, 1);
    state = flow->stats.flags & NAT_SOCKET_COUNT_MASK;
    if (!state)
    {
        /* XADD is available on legacy kernels too. At most one contender can
         * publish a complete proof; overlapping initializers stay unknown. */
        __sync_fetch_and_add(&flow->stats.flags, NAT_SOCKET_CLAIM);
        if ((flow->stats.flags & NAT_SOCKET_COUNT_MASK) == NAT_SOCKET_CLAIM)
        {
            __builtin_memcpy(flow->stats.nat_daddr, nat->translated, sizeof(nat->translated));
            flow->stats.nat_dport = nat->port;
            __sync_fetch_and_add(&flow->stats.flags, NAT_SOCKET_READY);
        }
    }
    else if (state == NAT_SOCKET_CLAIM &&
             (!(flow->stats.flags & NAT_SOCKET_READY) || flow->stats.nat_dport != nat->port ||
              !same_ip(flow->stats.nat_daddr, nat->translated)))
        __sync_fetch_and_add(&flow->stats.flags, NAT_SOCKET_CLAIM);
    __sync_fetch_and_add(&flow->version, 1);
    __sync_fetch_and_add(&flow->writers, (__u64)-1);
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

static __always_inline void nat_key(struct nat_record *record, struct nf_origin_tuple *key)
{
    *key = record->origin;
    if (record->kind)
    {
        __builtin_memcpy(key->src_ip, record->packet_source, sizeof(key->src_ip));
        __builtin_memcpy(key->dst_ip, record->translated, sizeof(key->dst_ip));
        key->src_port = record->packet_port;
        key->dst_port = record->port;
        key->pad = 1;
    }
    else
        key->netns = record->source_ns;
}

static __always_inline void invalidate_packet_alias(__u64 owner, struct nf_origin_tuple *key)
{
    __u64 alias_owner = owner | 1ULL;
    struct nat_record *record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &alias_owner);
    if (!record || record->pad2)
        return;
    nat_key(record, key);
    struct nat_revision *revision = bpf_map_lookup_elem(&bpfmap_conntrack_revisions, key);
    if (!revision || revision->epoch != record->revision_epoch)
        return;
    revision_begin(revision);
    __sync_fetch_and_add(&record->writers, 1);
    __sync_fetch_and_add(&record->version, 1);
    record->pad2 = 2;
    __sync_fetch_and_add(&record->version, 1);
    __sync_fetch_and_add(&record->writers, (__u64)-1);
    revision_end(revision);
}

static __always_inline void carry_nat_rx(__u64 owner, __u64 skb, struct nat_rx *rx,
                                          struct nat_record *record, __u64 now)
{
    /* Carry verified ingress across DNAT into the source-NAT hook. A recycled
     * skb or CT must match this exact ownership birth before consuming it. */
    rx->ct_owner = owner;
    rx->ct_birth = record->first_seen;
    rx->seen = now;
    if (bpf_map_update_elem(&bpfmap_conntrack_rx, &skb, rx, BPF_ANY))
        record_conntrack_failure(2);
}

static __always_inline int observe_nat(__u64 owner, __u64 skb, int local_output,
                                       void *reply_override, int packet_alias)
{
    if (!owner || !skb)
        return 0;
    __u64 now = bpf_ktime_get_ns();
    /* CT pointers are aligned; reserve the low bit for the packet alias. */
    __u64 storage_owner = owner | (__u64)packet_alias;
    struct nat_record *record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &storage_owner);
    struct nat_record seed = {};
    seed.kind = packet_alias;
    struct nf_reply_tuple reply = {};
    if (get_nf_tuple_info((struct nf_conn *)owner, &seed.origin, &reply, reply_override, packet_alias) != 0)
        return 0;
    ct_get_netns((struct nf_conn *)owner, &seed.origin);
    if (!seed.origin.netns)
        return 0;
    struct nat_rx rx = {};
    struct nat_rx *received = bpf_map_lookup_elem(&bpfmap_conntrack_rx, &skb);
    if (received)
        rx = *received;
    bpf_map_delete_elem(&bpfmap_conntrack_rx, &skb);
    if (rx.ct_owner)
    {
        struct nat_record *source = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &owner);
        if (rx.ct_owner != owner || !source || source->writers || source->pad2 ||
            source->first_seen != rx.ct_birth || !same_origin(&source->origin, &seed.origin))
            return 0;
    }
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
    if (packet_alias)
    {
        __builtin_memcpy(seed.packet_source, reply.dst_ip, sizeof(seed.packet_source));
        seed.packet_port = reply.dst_port;
    }
    else
        bind_socket_nat(&rx, &seed);
    if (record && record->writers == 0 && record->pad2 == 0 &&
        record->source_ns == seed.source_ns && same_origin(&record->origin, &seed.origin) &&
        same_ip(record->translated, seed.translated) && record->port == seed.port &&
        same_ip(record->packet_source, seed.packet_source) && record->packet_port == seed.packet_port &&
        now >= record->last_seen && now / 1000000000ULL == record->last_seen / 1000000000ULL)
    {
        /* Packet freshness still advances when membership/index work is
         * throttled. Rapid UDP socket reuse needs the current evidence time. */
        __sync_fetch_and_add(&record->writers, 1);
        __sync_fetch_and_add(&record->version, 1);
        record->last_seen = now;
        __sync_fetch_and_add(&record->version, 1);
        __sync_fetch_and_add(&record->writers, (__u64)-1);
        if (!packet_alias)
            carry_nat_rx(owner, skb, &rx, record, now);
        return 0;
    }
    struct nf_origin_tuple key = {};
    nat_key(&seed, &key);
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
            bpf_map_update_elem(&bpfmap_conntrack_owners, &storage_owner, &seed, BPF_NOEXIST) == 0;
        record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &storage_owner);
        if (!record)
        {
            record_conntrack_failure(1);
            struct nat_index gap = {};
            gap.owner = storage_owner;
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
            !same_ip(record->translated, seed.translated) || record->port != seed.port ||
            !same_ip(record->packet_source, seed.packet_source) || record->packet_port != seed.packet_port)
            record->pad2 = 2;
        record->last_seen = now;
        __sync_fetch_and_add(&record->version, 1);
        __sync_fetch_and_add(&record->writers, (__u64)-1);
    }
    struct nat_index index = {};
    index.owner = storage_owner;
    index.birth = record->first_seen;
    index.nat_ns = seed.origin.netns;
    index.port = seed.port;
    __builtin_memcpy(index.target, seed.translated, sizeof(index.target));
    update_index(&key, &index);
    revision_end(revision);
    if (!packet_alias && record->pad2)
        invalidate_packet_alias(owner, &key);
    if (!packet_alias && !record->pad2)
        carry_nat_rx(owner, skb, &rx, record, now);
    return 0;
}

/* Legacy kernels call this from the separate IPv4/IPv6 NAT modules. */
SEC("kprobe/nf_nat_packet")
int kprobe__nf_nat_packet(struct pt_regs *ctx)
{
    if (PT_REGS_PARM2(ctx) >= IP_CT_IS_REPLY)
        return 0;
    __u32 hook = PT_REGS_PARM3(ctx);
    if (hook != NF_INET_PRE_ROUTING && hook != NF_INET_LOCAL_OUT && hook != NF_INET_POST_ROUTING)
        return 0;
    return observe_nat(PT_REGS_PARM1(ctx), PT_REGS_PARM4(ctx), hook == NF_INET_LOCAL_OUT, NULL, hook == NF_INET_POST_ROUTING);
}

/* Modern nf_nat_packet can be inlined into nf_nat_inet_fn. The protocol
 * manipulator lives in a separate translation unit and sees actual DNAT. */
SEC("kprobe/nf_nat_manip_pkt")
int kprobe__nf_nat_manip_pkt(struct pt_regs *ctx)
{
    if (PT_REGS_PARM4(ctx) != IP_CT_DIR_ORIGINAL || PT_REGS_PARM3(ctx) > NF_NAT_MANIP_DST)
        return 0;
    return observe_nat(PT_REGS_PARM2(ctx), PT_REGS_PARM1(ctx), 0, NULL,
                       PT_REGS_PARM3(ctx) == NF_NAT_MANIP_SRC);
}
/* IPVS rewrites packets itself, then publishes the backend in the CT reply.
 * Correlate that publication with its actual skb, without guessing ip_vs_conn
 * or sk_buff layouts. A busy/stale/migrated context never supplies proof. */
struct ipvs_nat_context
{
    __u64 task, skb, started;
    __u32 depth, used;
    __u64 last_owner;
    __u32 candidate_offset, samples;
};
BPF_PERCPU_ARRAY(bpfmap_ipvs_nat_context, struct ipvs_nat_context);
struct ipvs_skb_layout
{
    __u32 offset, invalid;
};
BPF_HASH_MAP(bpfmap_ipvs_skb_layout, __u32, struct ipvs_skb_layout, 1);

static __always_inline __u64 ipvs_read_nfct(__u64 skb, __u32 offset)
{
#ifdef DK_KERNEL_32BIT
    __u32 value = 0;
#else
    __u64 value = 0;
#endif
    if (offset >= 256 || offset % sizeof(value))
        return 0;
    bpf_probe_read(&value, sizeof(value), (void *)(skb + offset));
    return value;
}

/* Learn one skb field only from the paired skb/CT pointers supplied by IPVS
 * itself. Two distinct owners must identify the same unique pointer slot.
 * Publishing the singleton is atomic; conflicting evidence disables it. No
 * ip_vs_conn offsets, module BTF, packet samples or historical cache is needed. */
static __always_inline void ipvs_learn_nfct(struct ipvs_nat_context *call, __u64 owner)
{
    __u32 zero = 0;
    struct ipvs_skb_layout *layout = bpf_map_lookup_elem(&bpfmap_ipvs_skb_layout, &zero);
    if (layout)
    {
        if (!layout->invalid && (ipvs_read_nfct(call->skb, layout->offset) & ~7ULL) != owner)
            __sync_fetch_and_add(&layout->invalid, 1);
        return;
    }
    __u32 found = 0, candidate = 0;
#ifdef DK_KERNEL_32BIT
    __u32 value = 0;
#else
    __u64 value = 0;
#endif
    /* Reuse the probe destination across the unrolled pointer reads. */
#pragma unroll
    for (__u32 at = 0; at < 256; at += sizeof(value))
    {
        value = 0;
        bpf_probe_read(&value, sizeof(value), (void *)(call->skb + at));
        if (owner && (value & ~7ULL) == owner)
        {
            if (found)
                return;
            found = 1;
            candidate = at;
        }
    }
    if (found != 1)
        return;
    if (call->samples && call->candidate_offset == candidate && call->last_owner != owner)
    {
        struct ipvs_skb_layout publish = {.offset = candidate};
        if (bpf_map_update_elem(&bpfmap_ipvs_skb_layout, &zero, &publish, BPF_NOEXIST))
        {
            layout = bpf_map_lookup_elem(&bpfmap_ipvs_skb_layout, &zero);
            if (layout && !layout->invalid && layout->offset != candidate)
                __sync_fetch_and_add(&layout->invalid, 1);
            if (!layout)
                record_conntrack_failure(2);
        }
    }
    else
    {
        call->candidate_offset = candidate;
        call->samples = 1;
    }
    call->last_owner = owner;
}

SEC("kprobe/ip_vs_update_conntrack")
int kprobe__ip_vs_update_conntrack(struct pt_regs *ctx)
{
    __u32 zero = 0;
    struct ipvs_nat_context *call = bpf_map_lookup_elem(&bpfmap_ipvs_nat_context, &zero);
    if (!call)
        return 0;
    __u64 now = bpf_ktime_get_ns();
    if (call->depth && now >= call->started && now - call->started < 1000000000ULL)
    {
        call->used = 2;
        if (call->depth < 0xffffffffU)
            call->depth++;
        return 0;
    }
    call->task = bpf_get_current_pid_tgid();
    call->skb = PT_REGS_PARM3(ctx) == 1 ? PT_REGS_PARM1(ctx) : 0;
    call->started = now;
    call->depth = 1;
    call->used = 0;
    return 0;
}

SEC("kretprobe/ip_vs_update_conntrack")
int kretprobe__ip_vs_update_conntrack(struct pt_regs *ctx)
{
    __u32 zero = 0;
    struct ipvs_nat_context *call = bpf_map_lookup_elem(&bpfmap_ipvs_nat_context, &zero);
    if (call && call->task == bpf_get_current_pid_tgid() && call->depth)
    {
        /* A confirmed/preexisting CT does not call alter_reply. Read it only
         * after IPVS finishes, so a pending second DNAT stage cannot publish
         * an intermediate target as the final socket destination. */
        __u64 now = bpf_ktime_get_ns();
        if (call->depth == 1 && !call->used && call->skb && now >= call->started &&
            now - call->started < 1000000000ULL)
        {
            struct ipvs_skb_layout *layout = bpf_map_lookup_elem(&bpfmap_ipvs_skb_layout, &zero);
            if (layout && !layout->invalid)
            {
                __u64 value = ipvs_read_nfct(call->skb, layout->offset);
                if ((value & 7) < IP_CT_IS_REPLY && (value & ~7ULL))
                    observe_nat(value & ~7ULL, call->skb, 0, NULL, 0);
            }
        }
        call->depth--;
        if (!call->depth)
        {
            call->skb = 0;
            call->used = 3;
        }
    }
    return 0;
}

SEC("kprobe/nf_conntrack_alter_reply")
int kprobe__nf_conntrack_alter_reply(struct pt_regs *ctx)
{
    __u32 zero = 0;
    struct ipvs_nat_context *call = bpf_map_lookup_elem(&bpfmap_ipvs_nat_context, &zero);
    __u64 now = bpf_ktime_get_ns();
    if (!call || call->depth != 1 || call->used || !call->skb ||
        call->task != bpf_get_current_pid_tgid() || now < call->started ||
        now - call->started >= 1000000000ULL || !PT_REGS_PARM1(ctx) || !PT_REGS_PARM2(ctx))
        return 0;
    call->used = 1;
    return observe_nat(PT_REGS_PARM1(ctx), call->skb, 0, (void *)PT_REGS_PARM2(ctx), 0);
}

/* Separate programs keep offset calibration and NAT publication below the
 * legacy stack/instruction limits. Attachment order does not affect learning. */
SEC("kprobe/ipvs_nfct_layout")
int kprobe__ipvs_nfct_layout(struct pt_regs *ctx)
{
    __u32 zero = 0;
    struct ipvs_nat_context *call = bpf_map_lookup_elem(&bpfmap_ipvs_nat_context, &zero);
    __u64 now = bpf_ktime_get_ns();
    if (!call || call->depth != 1 || (call->used & 2) || !call->skb ||
        call->task != bpf_get_current_pid_tgid() || now < call->started ||
        now - call->started >= 1000000000ULL || !PT_REGS_PARM1(ctx))
        return 0;
    ipvs_learn_nfct(call, PT_REGS_PARM1(ctx));
    return 0;
}

static __always_inline int remember_local_proof(__u64 socket, __u64 skb, __u32 netns,
                                                struct socket_identity *id)
{
    if (!skb || !netns)
        return 0;
    struct nat_rx rx = {};
    rx.local_ns = netns;
    if (id && id->birth && id->conn.netns == netns &&
        (id->conn.meta & CONN_L4_MASK) == CONN_L4_TCP)
    {
        rx.socket = socket;
        rx.socket_birth = id->birth;
    }
    rx.seen = bpf_ktime_get_ns();
    if (bpf_map_update_elem(&bpfmap_conntrack_rx, &skb, &rx, BPF_ANY))
        record_conntrack_failure(2);
    return 0;
}

static __always_inline int remember_local_output(struct pt_regs *ctx)
{
    __u64 net = PT_REGS_PARM1(ctx), socket = PT_REGS_PARM2(ctx), skb = PT_REGS_PARM3(ctx);
    __u64 offset = load_offset_ct_ns_common_inum();
    if (!net || !offset)
        return 0;
    __u32 netns = 0;
    DK_READ_VALUE(netns, (void *)net, offset);
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &socket);
    return remember_local_proof(socket, skb, netns, id);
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

/* TCP's ip6_xmit invokes LOCAL_OUT directly, without __ip6_local_out.
 * Require the existing socket generation. Evidence stays keyed to this skb;
 * it is never transferred across a head expansion or a task-local cache. */
SEC("kprobe/ip6_xmit")
int kprobe__ip6_xmit(struct pt_regs *ctx)
{
    __u64 socket = PT_REGS_PARM1(ctx), skb = PT_REGS_PARM2(ctx);
    struct socket_identity *id = bpf_map_lookup_elem(&bpfmap_sockets, &socket);
    if (!id || !id->birth || !id->conn.netns ||
        (id->conn.meta & CONN_L4_MASK) != CONN_L4_TCP)
    {
        bpf_map_delete_elem(&bpfmap_conntrack_rx, &skb);
        return 0;
    }
    return remember_local_proof(socket, skb, id->conn.netns, id);
}

static __always_inline int retire_record(__u64 owner, __u64 birth, __u64 last)
{
    struct nat_record *record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &owner);
    if (!record ||
        (birth && (record->writers || record->first_seen != birth || record->last_seen != last)))
        return 0;
    struct nf_origin_tuple key = {};
    nat_key(record, &key);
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

static __always_inline int retire_owner(__u64 owner, __u64 birth, __u64 last)
{
    if (!(owner & 1ULL) && birth)
    {
        struct nat_record *record = bpf_map_lookup_elem(&bpfmap_conntrack_owners, &owner);
        if (!record || record->writers || record->first_seen != birth || record->last_seen != last)
            return 0;
        retire_record(owner | 1ULL, 0, 0);
    }
    return retire_record(owner, birth, last);
}

SEC("kprobe/nf_ct_delete")
int kprobe__nf_ct_delete(struct pt_regs *ctx)
{
    retire_owner(PT_REGS_PARM1(ctx) | 1ULL, 0, 0);
    return retire_owner(PT_REGS_PARM1(ctx), 0, 0);
}

/* Final reclamation also covers namespace teardown and missed early delete. */
SEC("kprobe/nf_conntrack_free")
int kprobe__nf_conntrack_free(struct pt_regs *ctx)
{
    retire_owner(PT_REGS_PARM1(ctx) | 1ULL, 0, 0);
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
