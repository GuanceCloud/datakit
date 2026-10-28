# NAT evidence must follow the flow lifetime

## Reproduced failure

The collector could retain all application bytes and connection counts while
losing DNAT destinations. Its authoritative flow map retained closed socket
generations until consumption. The NAT owner/index maps instead followed the
kernel conntrack lifetime. After a tuple was reused, the previous CT owner
could already be gone when userspace first consumed that flow. The new owner's
FirstSeen was later than the old flow's observation window, so refusing that
association was correct. Retrying the current index could not restore the
retired evidence.

A disposable Linux 6.1 amd64 VM reproduced this with 128 workers, a 1024-port
source range, `tcp_tw_reuse=1` and one eight-second SIGSTOP of the collector.
BPF programs remained attached. The original strict count/byte/NAT assertions
were used; no unknown rows or failed connections were excluded.

| Initial control | Connections | Bytes each direction | Connections without NAT |
| --- | ---: | ---: | ---: |
| Production `873603cec9` | 13069 | 83245056 | 417 |
| First socket-binding candidate | 13044 | 83054976 | 0 |

These are duration-based runs, so their connection totals differ. Each run is
reconciled with its own completed application exchanges. The old binary fails
strict NAT accounting while keeping both connection and byte totals intact.
The first candidate passes all those assertions. Final-source repeats and the
normal long workload are pinned separately in the dated evidence.

A separate instrumented reproduction retained 518 final unknown ledgers.
For example, source port 50132 had a socket birth at 64.000693674 seconds and
its final sample at 65.200809674. Its packet-proven owner was created at
64.000940714, retired at 66.292459, then replaced by an owner born at
66.292499254. Kernel trace coverage was complete, and the selected NAT BPF
programs reported zero recursion misses. This sample proves a lifetime gap,
not a missing NAT-hook invocation. The earlier isolated normalized `N/A` rows
do not retain enough socket identity to prove that every historical instance
had this same cause.

## Data ownership

NAT observes the actual packet and validates the original local-output socket
token against the shared socket generation, source namespace, protocol and
complete tuple. A verified veth ingress can preserve that token. It then writes
the destination into the existing authoritative flow snapshot under the same
writer/version boundary as other flow observations. Userspace preserves this
proof independently of current conntrack membership. Conflicting proof for one
TCP generation remains unknown across delayed snapshots.

The NAT runtime shares the existing socket/flow maps and attaches before data
probes start. Startup retries dispose of both runtimes' dependent resources.
Shutdown quiesces NAT and data probes before final flow recovery. There is no
additional history map, unbounded event queue, disk state or new platform
measurement/field/tag type. The kernel flow snapshot/key sizes and capacities
are unchanged. The bounded skb provenance value grows from 32 to 48 bytes,
adding at most 128 KiB of value payload across 8192 entries. The Go projection
adds a private conflict boolean; native amd64 alignment adds eight bytes per
ConnectionInfo value. Already matching socket destinations need no new flow
write on subsequent NAT packets.

UDP remains observation-scoped. Packet paths without a verifiable source
socket token still use conservative tuple ownership; this change does not
claim complete coverage of arbitrary CNI, offload, UDP reuse or unbounded
collector stalls. A full authoritative flow map remains an explicit collection
gap.

## Reproduction

Append `--nat-reuse-stall --soak-nat --soak-seconds 180
--soak-concurrency 128 --duration 400` to the existing native VM invocation,
with `--nat`, matching kernel/rootfs/setup paths and a pinned collector binary.
This mode requires a disposable VM, at least 60 seconds of NAT traffic, and no
other stall/restart mode. The serial transcript must contain both
`NAT_REUSE_STALL_BEGIN` and `NAT_REUSE_STALL_END`. All original accounting,
perf/map health, output and shutdown assertions still apply.

The instrumented diagnostic initially appended trace lines inside the offsets
JSON section. Its original parser failure is retained. Replaying the unchanged
accounting validator after removing only that identified trace section confirms
the NAT failure. The production-binary control/candidate runs above use the
ordinary harness and need no such parser repair.

Linux conntrack can delete a time-wait owner when a new SYN reuses its tuple;
see [TCP conntrack state processing](https://github.com/torvalds/linux/blob/v6.1/net/netfilter/nf_conntrack_proto_tcp.c).
That normal kernel lifecycle must not control the retention of unconsumed flow
evidence.

## Concurrent publication regression

Two CPUs must not silently overwrite conflicting NAT destinations for one
socket generation. NAT proof publication uses the existing flags word with a
monotonic atomic claim count and a separate completion bit. A single completed
claim is authoritative. Overlapping initializers or a later conflicting claim
remain unknown, including across delayed userspace snapshots. This uses XADD,
which is also supported by the legacy objects, and adds no map/value storage.

The disposable-VM executable in `vm/nat-bindingcheck` loads only the socket
filter wrapper in `fixtures/binding.c`. That wrapper includes and invokes the
production `bind_socket_nat` helper. Build it using the same clang/llc flags as
`conntrack_legacy.o`, replacing the input source with that fixture. Run:

```sh
/nat-bindingcheck -object /nat-binding-check-atomic.o -rounds 4000
```

Use at least two guest CPUs. The runner pins its two Unix socket senders to
different CPUs and resets the same flow between rounds. It checks single proof
with unknown role, sequential conflicts, generation/tuple/namespace mismatches,
and simultaneous conflicting initialization. A diagnostic-only control also
inserts 64 unrolled `bpf_get_prandom_u32()` calls immediately before copying the
NAT destination, widening the valid initialization interleaving without changing
the algorithm. With helper source `0c16e3ab54`, that control incorrectly accepted
344 of 4000 conflicting pairs. The atomic helper accepted zero conflicts both
without instrumentation and with the same widened window (4000 pairs each).
This is a concurrency regression, not a production performance measurement.
The fixture is excluded from production objects and attaches no live NAT hooks.

## IPVS publication is a separate packet path

The testing node runs IPVS with conntrack enabled. A five-second read-only
program-counter sample confirmed that its existing NAT and local-output
programs executed 28354 and 27479 times respectively and shared the authoritative
flow/socket map IDs, while the owner map remained empty. Linux IPVS rewrites
packet destinations itself and can update the CT reply through
`ip_vs_update_conntrack` / `nf_conntrack_alter_reply`, outside the selected
netfilter destination-manipulation path. See the upstream
[IPVS transmitter](https://github.com/torvalds/linux/blob/v5.10/net/netfilter/ipvs/ip_vs_xmit.c)
and [conntrack integration](https://github.com/torvalds/linux/blob/v5.10/net/netfilter/ipvs/ip_vs_nfct.c).

A disposable Linux 6.1 VM with real `ip_vs` / `ip_vs_rr` modules reproduced this
using the ordinary strict NAT validator. Production `202cbcf1b6` retained 1696
connections and all 10825216 bytes in each direction, but every connection had
an unknown NAT destination. The initial IPVS publication candidate reconciled
new connections; the expanded candidate also passes pre-attachment TCP,
verified veth TCP/UDP, rapid UDP reuse and the 60-second soak (1715 connections,
10859520 bytes per direction). This short result is not substituted for final
pinned long/runtime evidence.

IPVS hooks attach as one optional group; partial attachment is removed. The
existing CT owner/index/retirement machinery and socket generation proof stay
shared. A 48-byte context per possible CPU scopes the actual skb to its kernel
reply-publication call. A singleton pointer-layout record allows preexisting
connections to be observed after the update function returns. Calibration uses
two distinct, packet-paired CT pointers identifying the same unique aligned
skb field, and conflicting evidence disables that field. Scanning is bounded
to the initial 256-byte search and stops after confirmation; it does not scan
payloads or connection tables in the steady path. Fresh local-output proof
can survive loopback while still requiring the CT namespace and full tuple.
No IPVS module structure offsets or module BTF are required.

`--soak-ipvs --soak-nat` selects the actual IPVS fixture; its guest overlay must
load `ip_vs` and `ip_vs_rr` and enable IPVS conntrack. With `--nat-followup`, the
preexisting and veth TCP/UDP fixtures must also use IPVS. The harness requires
all three setup/warmup markers and retains every original count/byte/NAT gate.
The exact production pointer learner is also exercised by the private getpid
probe in `nat-bindingcheck/fixtures/ipvs_layout.c`. Native Linux 6.1 amd64 and
Linux 4.15 i386 pass seven negative/confirmation checks: one owner, a repeated
owner, duplicate pointer slots and disagreeing offsets do not publish a layout;
two distinct owners confirm it; a conflict is latched and cannot be revived.
The test attaches no live NAT hook.

One initial candidate run failed in the unchanged no-BTF TCP offset guesser
before NAT attached (`TCP offset discovery exceeded 2048 bytes`). The identical
binary subsequently passed; that does not prove the initialization failure
fixed. Its transcript is retained, and the fatal message now identifies field
progress/offsets without changing search bounds or acceptance rules.


## Final IPVS candidate and testing canary (2026-10-16)

Production source `972c02397502941f74dea7e841189649ce9bb937` passed all five
pinned native runs. Exact commands, binary hashes, clean source checks and
results are in [ipvs-validation-20261016.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/ipvs-validation-20261016.json); assertions were not relaxed.

| Native workload | Seconds / workers | Connections | Bytes each direction |
| --- | ---: | ---: | ---: |
| Linux 6.1 amd64 IPVS + hotplug | 600 / 32 | 14263 | 91183104 |
| Linux 6.1 amd64 netfilter + hotplug | 600 / 32 | 14450 | 92380416 |
| Linux 6.1 amd64 IPVS reuse + 8-second pause | 180 / 128 | 10535 | 66974976 |
| Linux 6.1 i386 IPVS reuse + 8-second pause | 120 / 128 | 5853 | 37015552 |

Each soak reconciles both client/server establishments, closures, application
bytes and required NAT destinations with its completed fixture exchanges.
The IPVS followups also match preexisting TCP, veth TCP/UDP and twenty rapidly
reused UDP sockets; the separate identical-tuple namespace fixtures still pass.
Sampled perf/read/output/ring/admission loss counters are zero for these
controlled workloads. Both long runs pass bounded strict HTTP/TLS/zero-copy
and concurrent L7 fixtures with CPU offline/online coverage. They do not claim
continuous strict L7 transaction accounting across the full 600 seconds.
Linux 4.15 i386 additionally passes full legacy-object verification and its
controlled connection/byte/packet/L7 fixtures without NAT runtime modules.
Native arm64 runtime and the retained offset-initialization failure remain
outside this successful acceptance result.

The testing image is pinned to manifest digest
`sha256:eeacc08165bc05206485388de54be38d5d8c09c8ff1bfd60175ab3923839658c`.
Its main binary reports source `972c023975`. CI completion was not read; image
publication/source verification and native test results are recorded directly.
At 08:52:44 UTC the existing OnDelete deployment was updated, and only the
172.16.161.45 canary was recreated as `datakit-wpj45` (started 08:53:10 UTC).
Resources and the non-image template hash are unchanged; six nodes retain
their prior images. Real IPVS owner population and layout readiness are checked
separately from resource/loss acceptance. Whole-agent memory and uncontrolled
traffic loss are not considered solved by the NAT correctness fixtures.


The 08:54:00-08:59:24 UTC canary window contains eight valid samples (the
startup-only sample is excluded). RSS is 724-910 MiB, median 905 MiB, with
0.540 process CPU cores, zero physical read bytes, 45056 physical write bytes,
and no OOM or restart. Combined host/shared/fallback L7 capture counted
8361204 packets and 36767 ring drops (0.440%); this is not a request-loss rate.
There are also 1067 L7 perf-lost samples, 1360 DNS queue rejections and nonzero
accept-return probe misses. Netflow lifecycle lost/read errors, map admission
failure counters, output rejection and pending bytes were zero at the retained
health sample. Whole-agent collection loss and memory remain open.

The IPVS layout reports ready, its owner map contains 738 entries at the
retained probe sample (previous canary: zero), and a bounded 1000-connection
debug sample includes eleven proven NAT destinations. Ordinary non-NAT
connections are included, so eleven out of 1000 is not a coverage estimate.
All three NAT evidence-update failure counters and conflict count are zero.
A heap sample retains approximately 402.5 MiB; L4/L7 state, headers and
netflow diagnostic/ledger state are prominent. A thirty-second CPU profile
uses 15.27 CPU seconds, with recoverFromStore at 44.79% cumulative sampled CPU.
These profile snapshots are diagnostic evidence, not a causal before/after
improvement claim. The other six nodes remain on their previous images.


## Packet roles after source NAT (2026-10-20)

The previous map retained DNAT destinations but explicitly ignored source NAT.
A host packet tuple therefore could not join the original pod socket tuple or
namespace when handshake capture was missed. Packet aliases now reuse the
existing owner/index/revision maps and verified ingress proof. Translation
restores identity only: a unique original socket and its observed role are
still required. No role is inferred from port magnitude or conntrack ordering.
The association is resolved during gathering, outside the capture lock, and
is not latched into the packet connection's permanent handshake facts.

An isolated Linux 6.1 i386/no-BTF test opens a client socket on port 12000,
SNATs it to port 2000–2999, and connects to service port 45000. Its task-owned
AF_PACKET sockets deliberately omit the handshake while socket probes remain
active. One hundred exchanges send 1600 bytes and receive 800 bytes. Baseline
`4114ebb53f` reports the host packet flow as `unknown`, with both ports `*`;
the candidate reports the traffic as `outgoing`, client port `*`, service port
45000. Both retain exactly 1600/800 bytes. The socket collector independently
reports one establishment and one close. After NAT retirement a packet-only
closing counter remains `unknown`; its byte/close totals are retained, without
inventing a role after the proof has disappeared. This does not claim role
recovery for every NAT/CNI or for connections without observed socket roles.

The native map tests also reject tuple reuse, namespace/zone ambiguity and
cached aliases after invalidation, and verify paired retirement. Test owners
use aligned synthetic CT pointers: their low bit is reserved for packet
aliases, matching kernel CT pointer alignment. No new maps, probes, packet
readers or namespace scans were added. The private owner value grows from
128 to 152 bytes, ingress proof from 48 to 64 bytes; TCP packet aliases
share the existing map capacity. UDP retains its original NAT view. A connection with both original and packet
views may consume two owner entries. This bounded local proof is not an
all-plugin production resource or loss acceptance result.

Raw sources, commands, binary hashes, comparison results and failed fixture
controls are retained at
`/home/vico/labs/dk-ebpf-aggregation-20261020/nat`.
The real traffic command is `python3 run-snat-vm.py`; it runs only a disposable
QEMU guest. `snat-comparison.json` validates the captured uploaded points.
The opt-in production-map checks run with `DK_EBPF_NATIVE_NAT_TESTS=1` in the
same class of isolated native guest; ordinary unit runs skip privileged work.

Final binaries also pass 60-second, concurrency-32 native Linux 6.1 regressions
on amd64 (netfilter) and i386 (IPVS), including IPv4/IPv6 TCP/UDP, connection
and byte reconciliation, continuous HTTP/L7, NAT namespace isolation and CPU
hotplug. The aggregate-aware validator combines the 32-byte UDP fixture with
its 320-byte reused-socket fixture, and still rejects wrong NAT backends,
wrong namespaces and a one-byte deficit. Final legacy verification on native
Linux 4.15 i386 loads all 158 compatible programs across 11 objects. Full
eBPF/input unit tests, affected race tests x3, 386 tests x3, lint and six
conntrack object/three collector builds pass. Native arm64 execution and
customer same-load resource acceptance remain outside these local results.
