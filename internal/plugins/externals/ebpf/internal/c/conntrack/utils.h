#ifndef __CONNTRACK_UTILS__
#define __CONNTRACK_UTILS__
#include <linux/types.h>

struct nf_origin_tuple
{
    // 与 netflow 的 src 含义不同，
    // src 表示报文来源 ip:port,
    // 不一定是本机 ip:port
    __u32 src_ip[4];
    __u32 dst_ip[4];

    __u16 src_port;
    __u16 dst_port;

    __u32 netns;
    __u16 family;
    __u8 protocol;
    __u8 pad;
};

struct nf_reply_tuple
{
    __u64 ts;

    __u32 src_ip[4];
    __u32 dst_ip[4];

    __u16 src_port;
    __u16 dst_port;

    __u32 netns;
    __u64 owner;
    __u64 ambiguous;
};

struct nat_device
{
    char name[16];
};
struct nat_peer
{
    __u32 nat_ns;
    __u32 socket_ns;
};
struct nat_rx
{
    struct nat_device dev;
    __u64 seen;
    __u32 local_ns;
    __u32 pad;
    __u64 socket;
    __u64 socket_birth;
    __u64 ct_owner;
    __u64 ct_birth;
};
struct nat_record
{
    __u64 writers;
    __u64 version;
    __u64 first_seen;
    __u64 last_seen;
    struct nf_origin_tuple origin;
    __u32 kind;
    __u32 translated[4];
    __u16 port;
    __u16 pad2;
    __u32 source_ns;
    struct nat_device ingress;
    __u64 revision_epoch;
    __u32 packet_source[4];
    __u16 packet_port;
    __u16 reserved;
    __u32 padding;
};
struct nat_revision
{
    __u64 epoch;
    __u64 writers;
    __u64 version;
    __u64 members;
};
struct nat_index
{
    __u64 owner;
    __u64 birth;
    __u64 epoch;
    __u64 version;
    __u64 blocked;
    __u32 target[4];
    __u16 port;
    __u16 pad;
    __u32 nat_ns;
};
struct nat_command
{
    __u32 op;
    __u32 pad;
    __u64 owner;
    __u64 birth;
    __u64 last_seen;
};
#endif
