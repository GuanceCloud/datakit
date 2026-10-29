#ifndef __CONN_STATS_H
#define __CONN_STATS_H

#include <linux/types.h>

// ------------------------------------------------------
// ---------------- define or enum ----------------------

#define KERNEL_TASK_COMM_LEN 16

enum
{
    PORT_CLOSED = 0,
    PORT_LISTENING,
};

enum
{
    CONN_DIRECTION_AUTO = 0x0,
    CONN_DIRECTION_INCOMING,
    CONN_DIRECTION_OUTGOING,
    CONN_DIRECTION_UNKNOWN,
};

enum
{
    CONN_SYNC_SENT_MASK = 0b0001,   // 0b0001
    CONN_SYNC_RCVD_MASK = 0b0010,   // 0b0010
    CONN_ESTABLISHED_MASK = 0b0100, // 0b0100

    CONN_SYNC_SENT = 0b0001,   // 0b0001 << 0
    CONN_SYNC_RCVD = 0b0010,   // 0b0001 << 1
    CONN_ESTABLISHED = 0b0100, // 0b0001 << 2
};

enum ConnLayerP
{
    CONN_L3_MASK = 0xFF, // 0xFF
    CONN_L3_IPv4 = 0x00, // 0x00
    CONN_L3_IPv6 = 0x01, // 0x01

    CONN_L4_MASK = 0xFF00, // 0xFF00
    CONN_L4_TCP = 0x0000,  // 0x00 << 8
    CONN_L4_UDP = 0x0100,  // 0x01 << 8

    CONN_L7_MASK = 0xFF000000, // 0xFF000000
    CONN_L7_DNS = 0x00000000,
    CONN_L7_HTTP = 0x01000000
};

// key of bpf map conn_stats
#define NAT_SOCKET_CLAIM (1U << 16)
#define NAT_SOCKET_READY (1U << 15)
#define NAT_SOCKET_COUNT_MASK 0xffff0000U

typedef struct connection_info
{
    __be32 saddr[4]; // src ip address； Use the last element to store the IPv4 address
    __be32 daddr[4]; // dst ip address
    __u16 sport;     // src port
    __u16 dport;     // dst port
    __u32 pid;
    __u32 netns; // network namespace
    __u32 meta; // first byte: 0x0000|IPv4 or 0x0001|IPv6; second byte 0x0000|TCP or 0x0100|UDP; ...
} conn_inf_t;

struct connection_stats
{
    __u64 sent_bytes;
    __u64 recv_bytes;

    __u64 sent_packets;
    __u64 recv_packets;

    __u64 timestamp;
    __u32 flags; // tcp three-way handshake

    __be32 nat_daddr[4]; // dst ip address
    __u16 nat_dport;     // dst port

    __u8 direction;

    __u8 _pad0;

    __u8 cmd[KERNEL_TASK_COMM_LEN];
};

struct connection_tcp_stats
{
    __u16 state_transitions; // TCP_CLOSE, TCP_ESTABLISHED
    __u32 retransmits;
    __u32 rtt;
    __u32 rtt_var;
    __u32 connect_attempts;
    __u32 connect_failures;
    __u32 close_wait;
    __u32 last_ack;
    __u32 time_wait;
};

struct connection_closed_info
{
    struct connection_info conn_info;
    struct connection_stats conn_stats;
    struct connection_tcp_stats conn_tcp_stats;
};

struct port_bind
{
    __u32 netns;
    __u16 port;
    __u16 _pad;
};

struct pid_fd
{
    __u32 pid;
    __s32 fd;
};

/* Internal collector ABI. The public DataKit tuple and measurements stay unchanged.
 * A socket pointer is only unique together with its birth timestamp. UDP flows
 * are cumulative within immutable monotonic-minute windows. */
struct flow_key
{
    __u64 socket;
    __u64 birth;
    __u64 epoch;
    struct connection_info conn;
};
/* Optional TCP evidence: timestamps are monotonic and counts describe hook
 * invocations, not proof that a packet reached the wire or a peer. */
struct flow_tcp_diagnostics
{
    __u64 established;
    __u64 state_changed;
    __u64 close_wait_start;
    __u64 close_wait_end;
    __u64 last_rto;
    __u64 last_probe0;
    __u64 last_reset;
    __u32 state;
    __u32 rto_fires;
    __u32 probe0_calls;
    __u32 active_reset_calls;
    __u32 received_resets;
    __u32 _pad;
};
/* Error buckets are bounded and exclude nonblocking/pending/interrupted I/O.
 * Queue values are snapshots, never packet-loss or application latency claims. */
/* Diagnostic endpoints intentionally aggregate SO_REUSEPORT listeners. */
struct listener_stats
{
    __u64 version, writers;
    __u64 syn_requests, queue_full_samples, last_seen;
    __u32 accept_queue, accept_queue_limit, queue_available, pad;
};
/* Monotonic timestamps can coincide across tasks and CPUs. Immutable error
 * samples need task identity as well as time; this key never leaves the agent. */
struct socket_error_key
{
    __u64 at, task;
};
struct connect_failure
{
    __u64 start, end, sk, birth;
    struct connection_info conn;
    __s32 error;
    __u32 pad;
    __u32 actor, actor_pad;
    char cmd[16];
};
struct flow_faults
{
    __u64 last_error_at;
    __u64 socket_error_at;
    __u64 sampled_at;
    __u64 ack_progress_at;
    __u64 errors[8];
    __u64 send_errors;
    __u64 recv_errors;
    __s32 last_error;
    __s32 socket_error;
    __u32 flags; /* queue valid:1; errno observed:2; RTT valid:4; userspace joined:8 */
    __u32 snd_una;
    __u32 unacked_bytes;
    __u32 unsent_bytes;
    __u32 unread_bytes;
    __u32 send_window;
};
#define FLOW_SNAPSHOT_FIELDS                                                                       \
    __u64 version;                                                                                 \
    __u64 writers;                                                                                 \
    struct connection_stats stats;                                                                 \
    struct connection_tcp_stats tcp;                                                               \
    __u32 lifecycle; /* bit 0: application close, bit 1: final destruction */                      \
    __s32 last_error;                                                                              \
    __u32 send_errors;                                                                             \
    __u32 recv_errors;                                                                             \
    __u32 last_actor;                                                                              \
    __u64 app_close;                                                                               \
    __u64 destroy;                                                                                 \
    struct flow_tcp_diagnostics diagnostics;
struct flow_snapshot
{
    FLOW_SNAPSHOT_FIELDS
};
/* Userspace joins the generation-owned fault payload under flow version checks. */
struct flow_observation
{
    FLOW_SNAPSHOT_FIELDS struct flow_faults faults;
};
struct fault_key
{
    __u64 socket, birth;
};
struct socket_identity
{
    __u64 birth;
    struct connection_info conn;
    __u32 direction;
    __u32 packets_in_base;
    __u32 packets_out_base;
    __u32 retransmits_base;
};

#endif // !__CONN_STATS_H
