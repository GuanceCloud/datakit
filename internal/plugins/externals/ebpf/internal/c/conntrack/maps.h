#ifndef __CONNTRACK_MAPS__
#define __CONNTRACK_MAPS__
#include "bpf_helpers.h"
#include "utils.h"

/* Reuse the authoritative socket generation and flow storage. NAT evidence
 * must outlive conntrack removal while its flow awaits userspace consumption. */
BPF_HASH_MAP(bpfmap_sockets, __u64, struct socket_identity, 65536);
BPF_HASH_MAP(bpfmap_flows, struct flow_key, struct flow_snapshot, 65536);

/* An index only points to packet-proven ownership. Conflicts belong to one
 * tuple, never to every connection in a namespace. */
BPF_HASH_MAP(bpfmap_conntrack_tuple, struct nf_origin_tuple, struct nat_index, 65535);
BPF_HASH_MAP(bpfmap_conntrack_revisions, struct nf_origin_tuple, struct nat_revision, 65535);
BPF_HASH_MAP(bpfmap_conntrack_owners, __u64, struct nat_record, 65535);
BPF_ARRAY_MAP(bpfmap_conntrack_update_fail, __u32, __u64, 3);
BPF_HASH_MAP(bpfmap_conntrack_rx, __u64, struct nat_rx, 8192);
BPF_HASH_MAP(bpfmap_conntrack_peers, struct nat_device, struct nat_peer, 4096);

#define NAT_CAPACITY_GAP (1ULL << 63)
static __always_inline void record_conntrack_failure(__u32 key)
{
    __u64 *count = bpf_map_lookup_elem(&bpfmap_conntrack_update_fail, &key);
    if (count)
        __sync_fetch_and_add(count, 1);
}
#endif
