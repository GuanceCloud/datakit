# Native i386 acceptance record

The original results below describe the 2026-09-30 implementation. The reliability
refactor and subsequent collection audits have separate 2026-10-08 and
2026-10-09 and 2026-10-12 records below. The latest acceptance section supersedes earlier
lifecycle-delivery and fixed-CPU-topology conclusions.

The `3222-feat-ebpf-i686` worktree implements native linux/386 network collection.
This record describes the acceptance run on 2026-09-30. Build and reproduction
instructions are in [I386.md](I386.md); the checks are implemented in
`i386-smoke.py` and the three guest helpers alongside it.

## Environment and scope

- Go 1.26.2, clang/LLVM 14; Debian 6.1 amd64 headers supply the BPF compiler's
  LP64 layout while `DK_KERNEL_32BIT` selects the guest ABI independently.
- Actual i686 kernels booted under QEMU/KVM, with 512 MiB RAM and one vCPU.
  The collector and guest helpers are static ELF32 executables.
- Guest BTF is hidden during collection. Socket offsets, RTT, segment counters,
  namespace pointers, conntrack tuples and modern IPv6 cork offsets are discovered
  without BTF. No probes are attached to the host.
- Traffic uses IPv4/IPv6 addresses on the guest loopback interface. Each run lasts
  135 seconds and uploads through the DataKit API protocol into a local fixture,
  with two 60-second collection intervals. There is no external guest NIC.
- The verifier helper loads every applicable object individually with reduced
  map capacities; the collector separately uses its normal loader and map sizes.

## Native kernel results

| Check | Ubuntu 4.15.0-142-generic i686 | Debian 6.1.0-50-686 |
| --- | --- | --- |
| Overall acceptance | PASS | PASS |
| Objects/programs loaded by the verifier | 11 / 77 | 16 / 133 |
| Direct IPv4 TCP connections | 1,000 | 1,000 |
| Direct IPv6 TCP connections | 1,000 | 1,000 |
| DNAT TCP connections with translated destination | 1,000 | 1,000 |
| Bytes written/read per direct TCP target | 115,000 / 146,000 | 115,000 / 146,000 |
| UDP per direction, client and server, each IP family | 800 bytes / 100 packets | 800 bytes / 100 packets |
| Refused TCP: attempts / failures / establishments | 1 / 1 / 0 | 1 / 1 / 0 |
| Cancelled dropped-SYN TCP: attempts / failures / establishments | 1 / 1 / 0 | 1 / 1 / 0 |
| Dropped-SYN retransmissions | 2 | 2 |
| RTT, packet counters, process and namespace tags | PASS | PASS |
| Incoming/outgoing sides and DNS destination association | PASS | PASS |
| Perf loss / read errors / sender errors / packet drops | 0 / 0 / 0 / 0 | 0 / 0 / 0 / 0 |
| Final TCP statistics map entries | 2 | 2 |
| Final closed-event queue | 0 | 0 |
| RSS at both monitor samples | 62,885,888 bytes (60.0 MiB) | 56,762,368 bytes (54.1 MiB) |

Established and closed counts are checked against the workload, including the
server side for direct TCP. Failed handshakes never count as established. UDP
servers use unconnected receive/send sockets, including IPv6. All 1,000 DNAT
connections must retain `10.23.0.1:18080` as the translation of
`10.23.0.2:19080`. DNS associates `i386.example.test` with the destination.

The older kernel skips five objects requiring readonly global maps and uses the
legacy objects. Both versions verify the legacy objects as well as the other
applicable programs. Missing candidate PMU/tracefs paths in the minimal guest are
reported by the monitor; available probe backends successfully attach the
collection hooks. These backend-path reports are separate from event loss and
sender errors.

Late `CLOSE_WAIT` transitions are included in teardown protection: after
`tcp_close` removes an entry, teardown cannot recreate orphaned statistics.
The acceptance checks the final state-map size and closed-event queue as well as
map-update failure counters. Conntrack entries may remain until their normal
kernel timeout; this is separate from collector TCP state reclamation.

## Regression checks

- `datakit` and `datakit-ebpf` build as static linux/386 ELF32 executables.
- All 16 BPF objects and the collector build for 386, amd64 and arm64.
- The complete eBPF Go packages, DataKit eBPF input and vendored eBPF auxv reader
  tests execute successfully as 386 and amd64 userspace programs.
- arm64 Go tests compile successfully; this is a compilation check, without
  execution on an arm64 kernel.
- Native pointer width, register/stack arguments, signed results, syscall
  tracepoint and iovec layouts pass C ABI checks compiled with
  `-Wall -Wextra -Werror`. Generated Go/C size and field-offset assertions compile
  on all three architectures.
- Tests inspect actual generated i386 BPF instructions to ensure the stack ABI
  and legacy kernel-version constants remain patchable after LLVM optimization.
- Cache identity/version rejection, independent offset confirmations, conntrack
  hook selection, UDP configuration and cross-interval handshake accounting have
  regression tests.
- Changed packages pass golangci-lint with no new issues against `67ea9c42a8`.
  Go formatting, repository copyright, prohibited-function and whitespace checks
  pass.

## Artifacts and rollout boundary

Local acceptance artifacts are retained under:

- `/tmp/dk-i386-prod/acceptance415/`
- `/tmp/dk-i386-prod/acceptance61/`

Each directory contains `serial.log`, `result.json`, the guest rootfs and its
initramfs. `result.json` includes exact counters and both memory/loss monitor
samples. The logs include uploaded points and architecture/release-bound offset
caches. These paths are local test outputs, not release artifacts.

This acceptance establishes the native network-collection path on these two
kernel builds. It does not establish compatibility with every intermediate or
vendor-patched kernel. The short loopback workload is not a long-duration soak or
a measurement of production CPU cost. In the original 2026-09-30 runs, application-specific TLS/Go/OpenSSL uprobes
have verifier/build coverage, but their runtime behavior requires acceptance
against the application's exact binaries. Before POS fleet rollout, run the same
acceptance on the vendor kernel and representative traffic, including applicable
filter rules and resource limits.

## Reliability refactor acceptance, 2026-10-08

The collector uses socket lifetimes, cumulative HASH snapshots, independently
owned deltas and a bounded in-memory encoded output queue. DataKit keeps the
previous network schema; additional lifecycle, queue and loss details are local.
There is no mandatory state directory or filesystem checkpoint. See
[I386.md](I386.md) for capacity settings and restart/shutdown boundaries.

Builds use Go 1.26.2 and clang/LLVM 14 with Ubuntu 5.15.0-198 headers. Native guests
have 512 MiB and one vCPU; BTF is hidden unless explicitly selected. Current
artifacts are retained under `/home/vico/ebpf-refactor-validation/`.

Prior hook/layout runs verified all applicable programs, exact 1000 TCP connections
per IP family, 115000 sent / 146000 read bytes per direct target and accurate UDP,
roles and reclamation. AMD64 passed both BTF and runtime inference
(`accept-amd64-btf`, `accept-amd64-guess`); i386 passed 4.15 and 6.1. These earlier
runs used the checkpoint prototype. Their cross-restart replay checks and disk
benchmarks describe that prototype and do not apply to the current memory queue.

| Run directory | Kernel | Checks |
| --- | --- | --- |
| `memory386-loss` | 6.1.0-53-686 | 1000 TCP connections per family; 6525 lost hints recovered; three 503 responses replay the identical payload; exact UDP/reliability counts |
| `memory386-pressure` | 4.15.0-213-generic i686 | 1024-entry map with visible admission failures and notification loss; all 20 fresh connections / 160 bytes after reclaim |
| `memory-amd64-late` | 6.1.0-53-amd64 | Full 1000-connection baseline plus pre-attachment packet baselines; exact bytes and TCP_INFO segment deltas |
| `memory386-restart` | 6.1.0-53-686 | Successful reporting, normal shutdown flush and fresh collector; exact workload totals; no pending-data replay guarantee |

All four runs passed with no unexpected output drops, no missed return probes
and no netflow state directory. 6.1 verifies 16 objects / 141 programs; 4.15
verifies 11 applicable objects / 81 programs.

Baseline UDP is 800 bytes / 100 packets per direction, client and server, each
family. Reliability cases cover wildcard plain reads, MSG_PEEK, zero datagrams,
MSG_TRUNC (84 copied bytes / 12 received datagrams per plain UDP server), high
server/low client ports, sendfile and an inherited socket in another process.
Late attachment excludes 200 prior exchanges, checks 20 later exchanges / 640
bytes per direction and compares packet counts against TCP_INFO deltas.

Int-return errors are sign-extended as 32-bit values; splice uses native ssize_t.
Every required accounting/namespace offset must be validated, including cached
guesses. Independent skb pointer/header offsets cover alignment and CONFIG_KCOV.
Local health, queue limits/drop counts, process-scoped missed-probe counters and
absence of a netflow state directory are checked in the native fixture.

Unit regressions cover duplicate/out-of-order snapshots, tuple reuse, independent
counter watermarks, 32-bit wrap, cross-interval handshakes, UDP windows/peers,
scan/state-capacity failure ownership, map deletion/retry, concurrent scan
omissions, FIFO byte/batch limits, capacity recovery after acknowledgement,
explicit queue-full drops without later counter replay, shutdown flush/failure
accounting, notification coalescing, exact external TCP/UDP field/tag/type
compatibility, explicit sampling, immutable retry payloads and unique
TCP tuple/namespace/lifetime joins.

The complete eBPF internal Go suite and DataKit eBPF input tests pass on amd64
with the race detector and on 386 with `-ldflags=-s=false` (unrelated executable
symbol tests need an ELF symbol table). Changed packages have no new lint issues.
All 16 BPF objects and the collector build for 386, amd64 and arm64; arm64 is
compilation coverage without native execution. The later TCP evidence changes rebuild both netflow BPF objects and regenerate
the C/Go snapshot layout; the guest verifier checks the resulting programs.

An indicative in-memory state-handoff benchmark for 10000 changing active flows
took 21.6 ms and 9.4 MB of transient allocations per iteration (three iterations,
local Ryzen 9700X/WSL, alongside guest tests). It excludes map scanning, diagnostics
and output encoding and is not a production soak or CPU guarantee.

## TCP troubleshooting and follow-up corrections, 2026-10-08

Additional evidence is exposed only through the existing opt-in local profiling
listener, at `/debug/netflow`. It includes readable socket endpoints and syscall
error text, TCP state and timestamps, active-connect/CLOSE_WAIT duration, RTO timer
invocations, zero-window probe attempts, active-reset requests and accepted peer
resets. Optional-hook availability is explicit; unavailable hooks do not imply
zero events. Timer/probe/reset calls are not proof that a packet reached the wire.

Native fault workloads exposed and corrected several accounting/discovery bugs:

- Closing a failed handshake through both tcp_close and tcp_set_state counted the
  failure twice. Both paths now preserve a single failure.
- Asynchronous process/service enrichment split one connection's attempt and
  failure into different report frames. Display metadata no longer changes frame
  identity; handshake-only deltas remain reportable across intervals.
- Conntrack fallback had not been wired into the Go tuple resolver, and the first
  socket snapshot could precede DNAT setup. The resolver now owns the active map,
  and later I/O refreshes missing translations.
- An i386 conntrack candidate window could advance by one byte while invalid
  pointers advanced by four, skipping valid aligned candidates. Both searches
  reject unaligned namespace-inum matches and preserve candidate alignment.
- Out-of-order snapshots cannot rewind RTT, actor, errno, lifetime or TCP evidence.

| Run directory | Kernel | Checks |
| --- | --- | --- |
| `tcpdiag386-415-final-2` | 4.15.0-213-generic i686, no BTF | 100 direct TCP connections per family plus 100 DNAT; exact traffic, direction, attempts/failures and local TCP evidence; 11 objects / 85 programs verified |
| `tcpdiag386-61-final` | 6.1.0-53-686, no BTF | 500 direct TCP connections per family plus 500 DNAT; 16 objects / 149 programs verified; three-minute concurrent workload and exact totals |
| `tcpdiag-amd64-btf-2` | 6.1.0-53-amd64, BTF | 500 direct TCP connections per family; baseline counts and local TCP evidence |
| `tcpdiag386-61-final-netns` | 6.1.0-53-686, no BTF | Latest BPF verifier regression; 200 direct TCP connections per family plus 200 DNAT; kernel namespace inode agrees with every reported netns |
| `tcpdiag-amd64-final-guess` | 6.1.0-53-amd64, no BTF | Latest BPF verifier regression; 200 direct TCP connections per family; runtime inference and kernel namespace-inode agreement |
| `tcpdiag386-pressure-loss-retry` | 4.15.0-213-generic i686, no BTF | 1024-entry map, 17775 rejected flow-update attempts, 531 lost notifications, three 503 retries of identical encoded payload; all 20 fresh connections / 160 bytes after reclamation |

Every TCP evidence workload checks an active reset on a SO_LINGER=0 client and
received reset on its accepted peer; a roughly one-second CLOSE_WAIT hold;
four zero-window probe attempts during a blocked receiver; valid active-connect
timing and absence of invented passive-accept timing. The dropped-SYN cases
check one attempt, one failure, no establishment, two retransmissions and two
RTO timer invocations. NAT resolves every requested translated destination. The latest i386/amd64 runs
compare every external netns tag with `/proc/self/ns/net` (4026531840), rather
than merely checking consistency among collected points.

The 6.1 soak used 16 simultaneous clients for 180 seconds with socket rotation.
All 2704 completed connections and 17223808 bytes per direction matched on both
socket sides. RSS samples were 70.9 / 77.0 / 75.5 / 73.0 MB; final flow-map
occupancy returned to two entries. There were no unexpected admission, output,
return-probe or notification failures. This is short concurrent acceptance,
not a multi-hour production soak.

The pressure failure count measures rejected map-update attempts, including
retries for a connection; it is not the number of uniquely lost connections.
Accepted snapshots survived notification loss and HTTP retry, capacity recovered,
and subsequent fresh connections were complete. New connections rejected by a
full authoritative map cannot be reconstructed; admission loss is explicit.

Finite map/queue capacity, restart loss, unobserved detach intervals,
vendor-kernel differences, UDP offload/zero-copy and application-specific
probes still require deployment-specific coverage. Normal shutdown attempts a
flush for up to five seconds and explicitly counts unsent data; forced
termination cannot preserve pending memory state.

## Collection audit and decoder refactor, 2026-10-08

Artifacts for this follow-up are under
`/home/vico/ebpf-refactor-validation/audit-followup/`. Runs preceding this section
are historical records, rather than an assertion that the same binary passed
all workloads. Current builds include generated private ABI assertions, 64-bit
cumulative snapshots on native i386, live verification of BTF/cache candidates,
HTTP/Redis/MySQL/PostgreSQL/AMQP stream framing, HTTP/2 HPACK, DNS loss/TTL scoping,
immutable export retry and local troubleshooting evidence. DataKit's external
schema/defaults remain compatible.

The BTF namespace offset now includes `net.ns` and `ns_common.inum`; using only
the latter had produced a constant incorrect namespace on amd64. Real namespace
inode checks now confirm BTF as well as inferred offsets. UDP6 MSG_MORE reuses
its first validated tuple until push/flush, because later append calls do not
provide another initialized flowi6. The stable ip6_flush_pending_frames hook
avoids relying on an inlined udp_v6_flush_pending_frames symbol.

Earlier audit acceptance passed in `release-386-415-2`, `release-386-61-2`,
`release-amd64-btf` and `final-amd64-guess`. Four-vCPU native guests covered direct
TCP/UDP, i386 DNAT/dropped SYN, OpenSSL classic/_ex with fd/BIO binding, vector and
message syscalls, i386 socketcall, UDP4/UDP6 cork, RST/CLOSE_WAIT/probe evidence and
namespace agreement. `release-386-61-2` additionally matched exactly 4296015872
bytes on both sides of one live socket. `release-pressure-loss-retry` injected
17490 rejected flow-update attempts, 523 lost notifications and three 503 uploads;
retry/recovery bytes were identical and all 20 fresh connections/160 bytes after
reclamation were collected. These are attempt counts, not uniquely lost flows.

The follow-up also found a stale-snapshot race in the guest evidence fixture:
row existence alone could read CLOSE_WAIT at 0.75 seconds after a one-second hold.
The fixture now waits for the actual RST/CLOSE_WAIT/probe evidence within a bound;
it does not weaken the acceptance threshold. Kernel L7 failures before sequence
allocation now advance a shared generation carried by every private record.
Cross-CPU stale records and idle pending parser state are invalidated explicitly.

Unit/race regressions cover split/coalesced and pipelined operations, actual frame
bytes, error and terminal-response ownership, HPACK/decompressed-header bounds,
prepared metadata invalidation, cross-CPU/perf/kernel loss generations and memory
budget release. PostgreSQL multi-statement ReadyForQuery and AMQP multiplexed
channels/content/no-wait use exact framed regression fixtures; no live database
or RabbitMQ server acceptance is claimed. Native OpenSSL acceptance proves the
covered ELF/kernel ABI combinations, not all application TLS implementations.

Finite storage can still reject new connections, and a missing payload cannot be
recovered by parsing. Such failures are counted and clear pending pairing state.
Closed intervals/detach/restart are not reconstructed. Compressed MySQL, Redis
subscription/MONITOR, multiple PostgreSQL Execute per Sync cycle and unsupported
TLS runtimes are explicit decoder coverage boundaries. This short VM suite is not
a multi-hour vendor-kernel production soak.


## Final lifecycle ordering and capacity acceptance, 2026-10-08

Final lifecycle consumption is owned by the existing flow collector. Native
perf state/destruction rings share one monotonic cutoff and are globally sorted
before generation matching. Destruction created during a scan waits until the
next cutoff. Consumers start before accounting probes; shutdown disables native
producers, drains their mapped records and only then unmaps them. There is no
additional asynchronous lifecycle queue. Modern state records are filtered by
the tracepoint's validated protocol field. Local diagnostics identify the source,
actual state/destruction coverage, native lost-record count and read errors.
DataKit's exported fields, tags, types, units and defaults remain unchanged.

The following isolated native guests passed with the unified perf lifecycle
reader and generation-boundary correction. The default-map short-connection
workloads require exact bytes, counts, client/server sides and **zero** failures
for successful connections. Refused and dropped-SYN connections require one
attempt, one failure and zero establishments. OpenSSL, vector/message I/O, UDP,
NAT where selected, local TCP evidence and final map reclamation are also checked.

| Directory under `audit-followup` | Native guest | Result |
| --- | --- | --- |
| `final-amd64-api-pressure` | 6.1.0-53-amd64, 4 CPUs, BTF | 3000 connections per direct family; 600 live TCP pairs exceed the 1024-entry L7 identity map; 176 explicit L7 admission failures; subsequent TLS complete; no netflow admission/output loss |
| `final-415-api-pressure` | 4.15.0-213-generic i686, 4 CPUs, no BTF | 3000 connections per direct family and DNAT; same 600-pair L7 admission/recovery test; 176 explicit L7 admission failures; exact successful/failed connection counts |
| `final-386-61-multicpu-loss-r2` | 6.1.0-53-686, 4 CPUs, no BTF | 3000 connections per direct family and DNAT; SIGSTOP 20 seconds; 76430 aggregate lost perf records reported by monitor; three 503 retries preserve identical encoded bytes; authoritative netflow totals complete |
| `final-415-map-pressure-single` | 4.15.0-213-generic i686, 1 CPU, no BTF | 1024-entry netflow map; 17494 rejected update attempts and 8991 aggregate lost perf records; three identical 503 retries; all 20 fresh connections/160 bytes after reclamation |
| `final-amd64-shutdown-tls` | 6.1.0-53-amd64, 4 CPUs, BTF | Restart after an acknowledged interval; TLS workload starts at second 130 after the final ordinary reporting tick; all eight TLS sides and eight pipeline sides are exported during bounded shutdown |

The diagnostic fields were then checked in three fresh native runs using the
final local-health additions:

| Directory | Checks |
| --- | --- |
| `verified-61-api-wide` | Native 6.1 i386, 4 CPUs, 3000 connections per family/DNAT, 600-pair L7 pressure/recovery and exactly 4296015872 bytes on both sides of one live socket |
| `verified-415-pressure` | Native 4.15 i386, 1 CPU, 17485 rejected flow-update attempts, 8991 aggregate lost records, identical 503 retries and all 20 fresh connections/160 bytes after reclamation |
| `verified-amd64-shutdown` | Native 6.1 amd64/BTF, 4 CPUs, restart and all late TLS/pipeline transactions exported during shutdown |

All three report the expected native state/destruction tracepoints, zero native
lifecycle loss and zero native lifecycle read errors. The 8991 injected lost
records are from other perf streams, not from the independent lifecycle rings.
`verified-datakit-build-386.log` confirms the main DataKit static 386 build.
`release-build-{386,amd64,arm64}.log` and `release-lint.log` confirm the final
collector builds and lint, including explicit failure when requested HTTP
collection cannot start its required netflow runtime. Repository copyright,
prohibited-function, Go/C formatting and whitespace checks pass.

The aggregate perf-loss figures include notifications/L7 streams; they are not
unique lost network connections or wire packets. The separate native lifecycle
loss series distinguishes required state/destruction records from recoverable
netflow wakeup hints. A full authoritative map necessarily rejects new data;
these tests prove visible rejection and recovery, rather than claiming lossless
collection at unlimited load.

Four-CPU netflow pressure retained exact accounting but did not overflow the
notification ring in one run (`final-415-map-pressure`). It was not accepted as a
loss-injection result. The single-CPU rerun above demonstrably injected loss.
The preceding amd64 run caught a cross-CPU refused-connect/destroy ordering race;
its replacement above passed after the common-cutoff fix. Structured output uses
a UART separate from the kernel console; reserved listener ports are excluded
from the fixture's ephemeral-client range.

`verified-tests-386.log`, `verified-tests-amd64.log` and
`verified-tests-arm64.log` cover the full eBPF internal packages, DataKit eBPF input
and explicit vendored perf package tests. AMD64 uses the race detector; native
386 exercises forward/reverse perf heads crossing 4 GiB and the independent TCP
lifecycle reader's wrap. ARM64 is compile-only coverage. All three collectors
build, and changed internal packages pass `verified-lint.log`. The BPF objects
used in these guests verify 11 objects/121 programs on 4.15 and 16 objects/221
programs on 6.1; all 16 objects also build for arm64.

This is native functional/fault acceptance, not a multi-hour fleet soak. The
native tests cover HTTP/OpenSSL transactions; PostgreSQL and AMQP framing changes
have wire-fixture unit coverage rather than live database/broker acceptance.
Unsupported framing/TLS paths, kernel differences, fixed CPU topology, bounded
capacity, forced termination and retry without server-side idempotency remain
explicit operational boundaries described in `I386.md`.

## Accuracy, native event delivery and CPU hotplug acceptance, 2026-10-09

This audit corrected successful-looking tests which did not prove actual native
TCP lifecycle delivery. A tracing BPF program returning zero on a native perf
tracepoint filters its listeners. Prior zero-loss assertions were insufficient:
those runs did not require a positive received-event count. Native lifecycle
mode now disables all BPF state/destruction tracepoint programs, retains kprobe
map evidence and requires `health.tcp_lifecycle_records > 0` in acceptance.
The negative runs remain in the artifact directory; they are not accepted results.

The same implementation also corrects:

- TCP establishment inferred from queued data, including unacknowledged Fast
  Open SYN data; only observed established state is credited. Explicit old/new
  handshake states classify failures, without inventing failure after a missed
  established transition. Final socket cleanup uses sk_destruct, rather than
  sk_free callbacks which can occur while the allocation remains live.
- CPU unplug leaving an apparently present perf fd permanently OFF. The readers
  use enabled-time progression to detect detach, replace only affected CPU
  listeners and drain their old mapped records. Budgeting includes possible
  CPUs and metadata, with bounded temporarily retired buffers. Local health
  reports actual native listener coverage and incomplete lifetimes after loss.
- Syscall completion order differing from TCP stream order across concurrent
  writers. Private L7 records carry validated socket-lock byte ranges. Both
  directions are ordered independently, including wrap, and every volume waits
  for the bounded 250 ms reorder window. Unprovable overlap is quarantined.
- A parser gap or later memory/close failure discarding already completed
  transactions or allowing an old response to match a new request. Completed
  output has independent ownership; lost framing permanently stops pairing on
  that socket. Known async queue drops quarantine their connection after at most
  5 ms backpressure. Unattributed loss has a monotonic lifetime boundary.
- Arbitrary I/O admitting an old socket after map pressure or capture loss.
  L7 identities begin at connect/accept, with visible unobserved-I/O rejection.
  Delayed protocol-filter decisions also retain their socket generation.
- Idle TLS library scans backing off for minutes and missing a new process's
  entire workload. Discovery scans immediately and at most five seconds apart;
  shutdown joins it and detaches previously observed libraries before closing
  the runtime. TTL-zero DNS removal also clears the last legacy fallback entry.

DataKit external fields, tags, value types, units, role enums and configuration
fallbacks are unchanged. Additional coverage and loss evidence stays in the
opt-in local `/metrics` and `/debug/netflow`. Pending upload state remains in
memory; no mandatory persistence directory was introduced.

All runs below use isolated QEMU/KVM guests with 512 MiB RAM. No host BPF programs
were loaded or attached. Artifacts, logs, rootfs copies and structured results
are under `/home/vico/ebpf-refactor-validation/audit-followup/accuracy-review-20261009/`.
Only runs with successful strict validation produce `result.json`.

| Run directory | Native guest | Accepted evidence |
| --- | --- | --- |
| `release-386-415` | 4.15.0-213 i686, 4 CPUs, runtime inference | 1000 direct TCP connections per family and 1000 DNAT; exact successful/failed counts and bytes; Fast Open queued 18 bytes in SYN_SENT, 1 attempt / 1 failure / 0 established; 33231 native lifecycle records, zero native loss/read errors |
| `release-amd64-hotplug` | 6.1.0-53 amd64, 4 CPUs, BTF | Initially offline CPU 3 goes online/offline/online; TLS and concurrent L7 run pinned there afterwards; all four native CPUs covered, 24248 lifecycle records, zero native loss/read errors |
| `release-386-61-native-loss` | 6.1.0-53 i686, 4 CPUs, runtime inference | Fixture pinned to CPU 0, collector SIGSTOP 60 seconds, 10000 connections per family; **216235 independent native lost records** and 78525 failed notification attempts; exact 20000 connections, 2300000 sent / 2920000 read bytes, attempts/establishments/closes; three identical 503 payload retries; all later native TLS/L7 complete |
| `release-map-pressure` | 4.15.0-213 i686, 1 CPU, runtime inference | 1024-entry authoritative map; 17492 rejected update attempts and 523 aggregate lost perf records; three identical 503 retries; all 20 fresh connections / 160 bytes after reclamation; final flow entries 4 |
| `release-api-pressure-wide` | 6.1.0-53 i686, 4 CPUs, runtime inference | 600 live TCP pairs exceed 1024 L7 identities; 176 explicit admission failures; all later TLS/pipeline/concurrent transactions complete; both sides of one live socket match exactly 4296015872 bytes |
| `release-amd64-soak` | 6.1.0-53 amd64, 4 CPUs, BTF | 180 seconds / 16 concurrent clients within a 300-second guest; 2768 completed rotating connections and 17648000 bytes per direction, exact on both sides; no sampled perf/read/sender/packet/admission errors; final flow entries 2 |
| `release-amd64-restart-final` | 6.1.0-53 amd64, 4 CPUs, BTF | Restart after acknowledged interval; native TLS starts at second 130 after the final ordinary reporting tick; all TLS, pipeline and 256 concurrent side/path/status points survive bounded shutdown |
| `release-386-late-final` | 4.15.0-213 i686, 4 CPUs, runtime inference | Pre-attachment TCP_INFO/byte baselines; only observed post-attachment deltas credited; all native TLS/vector/socketcall and concurrent points complete |

The `release-amd64-soak` acceptance above proves the stated Netflow totals and
selected native L7 transactions. Its original validator did not reject L7
stream-order/continuity counters or require all ordinary Go HTTP totals. A
subsequent audit found those semantic rejection counters despite exact Netflow
volume. It is not evidence that every L7 ordering/loss counter was zero; the
stricter zero-copy acceptance below addresses that coverage gap.

Baseline direct targets require 115000 sent / 146000 read bytes per 1000
connections and exact attempts, establishments, closes and successful failure
count zero on both client/server sides. Refused and selected dropped-SYN cases
require 1 attempt / 1 failure / 0 established. IPv4/IPv6 UDP remains exactly
800 bytes / 100 datagrams per direction on each side. Namespace tags match the
guest namespace inode; role, DNS, RST, CLOSE_WAIT, probe and selected NAT/retransmit
evidence are checked. Each L7 run requires all eight OpenSSL classic/_ex and fd/BIO
sides, native vector/message pipelines (including i386 socketcall), and each of
128 shared-socket request paths/statuses exactly once on both sides (256 points).
4.15 verifies 11 applicable objects / 136 programs; 6.1 verifies 16 / 251.

Loss/admission figures count rejected attempts or missing perf records, rather
than uniquely missing connections or wire packets. Netflow snapshots survive
lost wakeup hints and incomplete independent lifecycle events for the exercised
workloads. Full-map admission rejection and unavailable L7 plaintext cannot be
reconstructed. These boundaries are locally observable, not fabricated successes.

`tests-amd64-accepted.log` covers all eBPF internal packages, DataKit's eBPF input
and the explicit vendored perf package with the race detector. Native userspace
386 runs the same packages in `tests-386-accepted.log`; ARM64 compiles them in
`tests-arm64-accepted.log` without execution. Regression fixtures cover completed
output surviving later loss, old lifetimes not reviving after loss, HTTP framing
quarantine, validated TCP ranges/wrap/close ordering, detached perf enabled time,
old-ring draining, possible-CPU bounds, generation-carrying filters and immediate,
joined TLS discovery. `datakit-build-386-accepted.log` confirms static main DataKit.

All 16 objects and the collector build for 386, amd64 and arm64. A final cleanup
removes two dead UDP size assignments reported by clang-tidy; the rebuilt x86
netflow objects differ only in BTF line information. Program instructions, maps,
types, relocations, function information and CO-RE information are byte-identical
to the accepted guests (`final-object-equivalence.json`). Final collector rebuilds
are recorded in `go-build-{386,amd64,arm64}-final.log`.

Go formatting/imports, C formatting, copyright, prohibited-function and whitespace
checks pass. The entire eBPF internal tree passes `lint-internal-final.log` with
zero issues; inclusion of the unchanged input reports its existing ReadEnv
function-length violation, while `lint-accepted.log` has zero new issues against
the previous HEAD. C static analysis covers apiflow/netflow with their actual
legacy kernel compile flags, plus the native fixture; analyzer checks pass.
The fixture also passes cppcheck and strict `-Wall -Wextra -Werror -pedantic`
compilation. Cppcheck cannot parse the full preprocessed BPF kernel headers
(`internalAstError`); it is not counted as a passing BPF analysis. The actual
clang analyzer and native kernel verifiers cover those programs. Optional C11 Annex K API recommendations are excluded because the
Linux libc used here does not implement that interface.

Native ARM64, vendor kernel variants, unsupported TLS runtimes and live
PostgreSQL/RabbitMQ acceptance remain outside this suite. A library or socket
whose necessary probes were not present cannot yield recovered plaintext; the
up-to-five-second library discovery window is explicit. Finite capacity, forced
termination, reboot and bounded shutdown remain delivery limits. This is a
three-minute concurrent functional/fault workload, not a multi-hour fleet soak
or a guarantee of zero loss under unlimited load.

## Zero-copy ordering and delayed records acceptance, 2026-10-09

The follow-up audit distinguished actual missing payload, byte-order rejection
and Netflow accounting. Its initial AMD64 splice soak reported 275751 kernel
`stream_order` decisions despite exact Netflow totals; those decisions are not a
count of uniquely lost HTTP requests. Ordinary Go HTTP rows are aggregated, so
acceptance must sum `count`, `client_sent` and `server_sent`, not count rows.

The fixes cover three independent causes:

- Go TCP copying enters splice/sendfile paths. Some kernel builds inline the
  inner read/sendpage functions even when their symbols exist. Outer
  tcp_splice_read/tcp_sendpage and available inner hooks share one operation,
  preserve sequential segments, and correct FIN over the whole syscall span.
- A verified earlier TCP range can arrive after the 250 ms batch window. The
  diagnostic run `zero-copy-wire-debug-30` recorded an apparent missing 128-byte
  receive range and the same range about 306 ms later on another CPU. Each
  direction now retains that hole and subsequent records for up to two seconds,
  resolves it immediately on arrival, and only quarantines on explicit loss or
  expiration. CLOSE does not manufacture a late-payload event. A regression
  covers delayed arrival, and the genuine-gap regression checks expiry.
- TLS ciphertext does not own plaintext positions. Recognized record prefixes
  wait for plaintext without rejecting a slow handshake; switching to plaintext
  drops pending raw records and excludes later ciphertext from its queue. Missing
  framing before protocol detection permanently quarantines the socket generation
  instead of pairing a later visible request with an unrelated response.

Strict native acceptance now requires, in addition to the existing Netflow,
DNS, role, UDP, vector/message and OpenSSL assertions:

- 1000 ordinary Go HTTP requests per family, each exactly 115 request bytes /
  146 response bytes on both sides.
- Three fixed-length 4096-byte zero-copy request/response bodies on one live
  connection, exactly six side/path points, each 4171 request / 4137 response
  bytes, proving subsequent framing survives sendfile and splice.
- A completely sendfile-transferred request header followed by an ordinary
  request on the same socket. Its unobservable client stream produces no
  fabricated HTTP point, while both visible server requests are complete and
  `decoder/uncaptured_protocol_start` is positive.
- A native OpenSSL handshake delayed one second before acceptance. All eight
  TLS mode/side points, eight common pipeline sides (twelve with native
  i386 socketcall) and 256 concurrent side/path points remain complete.
- No positive kernel `stream_order` or event-sequence gap/wire_gap/late/
  duplicate_wire_range counter during normal traffic, including a raw TCP splice
  soak. Raw non-HTTP splice streams can still increment uncaptured-protocol-start;
  the deliberately truncated-framing fixture increments its own rejection once.

| Run directory | Native guest | Strictly accepted evidence |
| --- | --- | --- |
| `zero-copy-verified-386-415` | 4.15.0-213 i686, 4 CPUs, runtime inference | All assertions above; 30 seconds / 16 raw clients, 451 rotating connections and 2866816 bytes per direction, exact on both sides; zero perf/lifecycle/read/sender/admission errors; 11 objects / 144 programs verify |
| `zero-copy-verified-386-61` | 6.1.0-53 i686, 4 CPUs, runtime inference | All assertions above; zero perf/lifecycle/read/sender/admission errors; 16 objects / 267 programs verify |
| `zero-copy-verified-amd64-soak` | 6.1.0-53 amd64, 4 CPUs, BTF | All assertions above; 180 seconds / 16 raw clients, 2720 rotating connections and 17394432 bytes per direction, exact on both sides; zero perf/lifecycle/read/sender/admission errors and stream-order/continuity rejections; 16 objects / 267 programs verify |

`zero-copy-verified-tests-amd64.log` runs the full eBPF internal tree, DataKit
input and vendored perf tests with the race detector. The corresponding 386 log
executes native userspace tests; arm64 compiles the same packages without running
them. All three collectors build from the final changed source
(`zero-copy-verified-build-{amd64,386,arm64}.log`); modern and legacy apiflow
objects compile for all three architectures. Static main DataKit for i386 also
builds (`zero-copy-verified-datakit-build-386.log`). The entire internal tree and Go
fixture pass `zero-copy-verified-lint.log` with zero issues. Formatting,
whitespace, copyright and prohibited-function checks pass; actual-flag clang
analysis, fixture cppcheck and strict native C compilation pass.

These guests load and verify programs only inside isolated QEMU/KVM; no host
BPF program was loaded or attached. Failed diagnostic/strict runs retain their
logs and do not produce accepted `result.json`. In particular,
`zero-copy-amd64-release-soak` and `zero-copy-386-415-release` failed the stricter
continuity assertion before the verified-hole wait was implemented; their exact
HTTP/Netflow totals do not override that failed assertion.

DataKit's exported schema and defaults are unchanged. Full zero-copy headers,
uncaptured chunk delimiters and unsupported TLS plaintext remain payload
coverage boundaries: accounting can be exact while application framing cannot
be reconstructed. These need another verified payload backend to recover,
not guessed transactions. A finite reorder deadline, bounded maps/queues,
unsupported kernels and forced termination still impose explicit limits. The
native arm64 kernel and multi-hour production peak workload are not accepted
by this suite.
## Verified packet payload recovery, 2026-10-10

This follow-up closes the plain TCP full-header and chunk-delimiter gaps recorded
in the previous section. A namespace-scoped TPACKET_V3 backend copies page-backed
packet payload, including sendfile/splice bytes, into a bounded temporary cache.
Recovery requires the observed SYN base, matching namespace/endpoints, a complete
kernel-verified application I/O range and an identical captured syscall prefix.
Packet retransmissions do not add application bytes or transactions. IPv4-mapped
socket addresses are normalized only in the private cache key; the exported
address/family and every existing DataKit field/tag/type remain unchanged.

The cache charges payload and metadata, reclaims old entries with LRU under
pressure, and resumes later complete ranges after temporary capacity loss.
Confirmed active handshake identities survive idle time; validated FIN/RST
retires them after the payload guard. Conflicting payload remains quarantined.
TCP timestamp checks distinguish SYN offers from bilateral negotiation and allow
valid packet reordering and modulo wrap. Regression tests cover holes, overlap,
conflicting retransmissions, wrong lifetimes/namespaces, sequence wrap, syscall
prefix mismatch, dual-stack/NAT matching, capacity recovery, idle lifetimes,
validated close, timestamp negotiation and packet-filter lifecycle flags.

Shutdown keeps L7 decoders alive until probes detach, final perf records drain,
and queued packet blocks are read within a bounded interval. The acceptance
fixture completes a whole zero-copy exchange immediately before TERM; its two
side points must survive final flushing with exact 54 request / 38 response bytes.

Strict native acceptance additionally requires all six fixed-body sides, all four
whole-header sides (including the following ordinary request), all four whole
chunked/trailer sides (including the following GET), and both IPv4-to-dual-stack
whole-header sides. These 18 zero-copy side/path records are checked individually
for count and byte totals. Existing 1000-request ordinary HTTP totals per family,
all eight native TLS sides, vector/message pipelines and 256 shared-socket
side/path records remain required. Normal acceptance rejects positive perf,
lifecycle/read/sender/packet/admission loss and kernel stream-order or sequence
continuity rejection counters. A deliberately unobservable framing fixture
still requires an explicit rejection rather than a fabricated transaction.

All new artifacts are under
`/home/vico/ebpf-refactor-validation/audit-followup/payload-recovery-20261010/`.
Native runs use isolated 512 MiB QEMU/KVM guests; no host BPF program is loaded
or attached. Successful strict validation alone creates `result.json`.

| Run directory | Native guest | Strictly accepted evidence |
| --- | --- | --- |
| `acceptance-ready-386-415` | 4.15.0-213-generic, 4 CPUs, i686, runtime inference | All 18 zero-copy sides and existing HTTP/TLS/vector/shared-socket assertions; 11 objects / 144 programs verify; 30 seconds / 16 clients, 464 rotating connections, 2889472 bytes per direction, exact on both sides |
| `acceptance-ready-386-61` | 6.1.0-53-686, 4 CPUs, i686, runtime inference | All 18 zero-copy sides and existing HTTP/TLS/vector/shared-socket assertions; 16 objects / 267 programs verify |
| `acceptance-ready-amd64-soak` | 6.1.0-53-amd64, 4 CPUs, amd64, BTF | All 18 zero-copy sides and existing HTTP/TLS/vector/shared-socket assertions; 16 objects / 267 programs verify; 180 seconds / 16 clients, 2752 rotating connections, 17575552 bytes per direction, exact on both sides |

All accepted runs have zero observed perf/lifecycle/read/sender/packet/admission
loss and zero required stream-order/continuity rejections. The local payload
recovery counters confirm the backend was exercised: 28066 records / 4419192
additional bytes on 4.15 i686, 247 / 432025 on 6.1 i686, and 185653 / 24164072
on amd64. Each run retains one unavailable-payload decision for the deliberate
framing rejection; it must not invent a transaction.

Earlier diagnostic runs exposed packet-ring pressure: block timeout and the
number of independently reusable blocks matter in addition to byte capacity.
The final 32 x 256 KiB / 50 ms V3 rings pass the strict workloads above.
`shutdown-386-61` and `shutdown-amd64-soak` failed the final client point before
decoder lifetime was separated from caller cancellation. Their logs remain
failed evidence. The regression `TestShutdownUnavailablePayloadStillCreditsKnownFixedBody`
also failed before final waits were expired, then passed after final draining
used the existing known-length body rules. Incomplete framing still quarantines;
shutdown cannot wait again for producers that have already detached.

`tests-{amd64,386,arm64}-ready.log` covers the full eBPF tree, DataKit eBPF input
and vendored perf tests. AMD64 uses the race detector, i386 executes native
userspace tests, and ARM64 compiles without execution. All three collectors
build in `build-{amd64,386,arm64}-ready.log`; static main DataKit i386 builds in
`datakit-build-386-verified.log`. Modern and legacy apiflow objects compile for
all three architectures, and generated private ABI assertions pass. The entire
eBPF tree passes `lint-ready.log` with zero issues; the existing unknown
`stylecheck` nolint warning is retained. Formatting/imports, C formatting,
Python syntax, whitespace, copyright and prohibited-function checks pass.
The actual-flag C analyzer passes for the changed BPF source.

`ready-source-manifest.json` records hashes of the tested source, all 48 BPF
objects and four binaries. `accepted-manifest.json` associates the final commit
with the three accepted result files and their hashes. ELF and VM artifacts
remain outside Git.

The recovery backend is bounded to 32 visible namespace readers, a 32 MiB
charged cache and 1 MiB per completed I/O range. It requires an observed SYN;
new namespace discovery, unavailable packet privileges, eviction or packet loss
can leave a range unavailable. Unsupported TLS runtimes remain unobserved
plaintext and cannot be decrypted by this packet backend. Restart retains no
payload or pending output on disk. Native ARM64, vendor kernel variants and
multi-hour production peak workloads remain outside this acceptance. The
three-minute concurrent functional workload establishes the stated results,
with finite capacity and capture/delivery boundaries kept explicit.


## Plugin and stress acceptance, 2026-10-12

The plugin audit fixes NAT identity, DNS resource-loss epochs, standalone TLS
configuration, optional L7 failure isolation, Bash UID/login attribution and
shutdown delivery, netlog final aggregation, IPv6 HTTP identity and independent
tracing protocol selection. Existing DataKit measurements, tags, field types,
units and reporting categories are preserved. NAT coverage and startup failure
semantics are described in [I386.md](I386.md).

Native runs use isolated QEMU/KVM guests with 1 GiB RAM, Go 1.26.2 and clang/LLVM
14. Kernel BTF is hidden. The amd64 soak has four vCPUs; namespace/NAT and
small-map retry runs have two, and the 4.15 i686 TLS run has one. All guest
libraries, certificates, tools and modules stay in the test initramfs. Test
traffic and uploaded line protocol provide independent expected/actual totals.

| Final native scenario | Kernel | Result and exact evidence |
| --- | --- | --- |
| 64 concurrent TCP clients, 120 seconds of rotation; 240-second guest run | 6.1.0-53-amd64 | PASS; 6,272 connections; 39,949,696 application bytes in each direction on both client/server aggregates |
| Identical TCP/UDP four-tuples in two simultaneous private namespaces | 6.1.0-53-686 | PASS; TCP backends 18089/18090 and UDP backends 18189/18190 stay separate; each TCP flow has 32 bytes/direction and UDP has 16 |
| 1024-entry netflow map, 20-second collector stall, three HTTP 503 rejections | 6.1.0-53-amd64 | PASS; 18,308 admission-failure events are observable; 20 fresh connections/160 bytes recover after reclamation; all retries and the accepted payload have the same SHA-256 |
| `httpflow-tls` alone; 600 live connections against 1024 L7 identities, followed by recovery | 4.15.0-213-generic i686 | PASS; 176 identity admissions rejected; four OpenSSL classic/extended and fd/BIO modes recover; each side reports one request, 4,063 request bytes and 40 response bytes |
| Four writers sharing one TCP stream after L7 pressure | 4.15.0-213-generic i686 | PASS; 128 paths/statuses appear exactly once on each side, 256 observations total; vectored I/O and native socketcall pipelines also match |

The full baseline remains 1,000 successful connections per IP family and target,
115,000 written/146,000 read bytes per direct TCP target, and 800 bytes/100 UDP
packets per direction for client and server in each family. The small-map case
uses 20 baseline connections per family. Namespace acceptance also includes
1,000 root-namespace DNAT connections and dropped-SYN retransmissions.

The final soak loads 16 objects/275 programs. Perf loss, read errors, sender
errors, packet-ring drops and flow-admission failures are all zero in the monitor
samples. Sampled RSS is 121,606,144, 140,042,240 and 146,317,312 bytes (116.0,
133.6 and 139.5 MiB); final TCP state has two entries and no pending close hints.
Namespace/NAT sampled RSS is at most 89,481,216 bytes (85.3 MiB). Old-kernel TLS
sampled RSS is at most 103,014,400 bytes (98.2 MiB), with 11 legacy-compatible
objects/148 programs loaded. These are interval samples, not peak RSS or CPU-cost
measurements. RSS excludes separately charged kernel BPF-map memory; total node
resource cost is not measured here. The soak rotates roughly 52 connections/second while deliberately
pacing each exchange; it is not a throughput-limit benchmark.

Forced pressure intentionally loses admissions. The L7 run records
`connections_full`, `connection_unobserved` and continuity refusals, preserving
unknown/incomplete streams rather than fabricating transactions. Recovery checks
verify fresh TLS, socketcall, vector and concurrent messages after state release.
The ordinary soak does not claim zero loss under hard capacity exhaustion.
Network fault simulation also uploads refusal, unreachable, reset, zero-window,
listen pressure, UDP/ICMP and DNS problem samples, with bounded samples per group.
The final soak has 27 problem logs and five node metric points, at most three
samples per log; this is fixture output volume rather than a cluster sizing rule.

Regression tests execute for the complete eBPF package tree and DataKit input on
amd64, with the race detector, and on 386. The 386 command preserves ELF symbols
with `-ldflags="-s=false -w=false"` because existing process-symbol tests inspect
their own test executable. New tests cover distinct UID/GID, 10,000 accepted Bash
records at shutdown, remaining netlog TCP/HTTP aggregates, reader/gather joins,
IPv6 `::2`/`::3`, trace blacklist separation, nil process watcher, authoritative
NAT guard withdrawal, and optional sequence-discovery failure preserving base
accounting. DNS reassembly saturation stays within its memory cap and clears
pending timeout candidates through the loss epoch. All BPF objects and the
collector build for amd64, 386 and arm64. Changed packages have no new
`golangci-lint` findings; formatting, copyright, prohibited-function and whitespace
checks pass. Python syntax and the native C fixture's warning-as-error build pass.

The first draft's per-CPU NAT key loaded on 6.1 but was rejected by the 4.15
verifier. The final lookup reuses the existing stack admission seed and passes
both native kernels. The combined no-BTF fixture also exposed TLS traffic before
probe readiness and a fault-test port colliding with a closed HTTP test socket;
readiness gates, pressure/recovery sequencing and separate reserved ports remove
those simulation errors. Failures are retained alongside the successful runs.

Final local artifacts are under
`/home/vico/ebpf-refactor-validation/plugin-fixes-20261012/`:

- `native-amd64-soak-final/`
- `native-386-nat-identity-final/`
- `native-amd64-pressure-retry/`
- `native-386-415-tls-only-pressure-verified/`

Each native result has its command JSON, serial evidence and validated result.
This is bounded scenario acceptance, not a days-long production soak. Arm64 has
build coverage without a native kernel run. Bash/netlog shutdown has unit and
race coverage; this run does not add a native interactive-Bash or real CNI/veth
shutdown workload. At this earlier acceptance point, cross-namespace NAT and
unverified conntrack zones were unavailable. The NAT follow-up below adds verified
veth ingress coverage; platform metadata is not used to invent correlation.
Vendor kernels and actual CNI, offload and application-library combinations still
need representative deployment acceptance.


## NAT lifecycle and veth acceptance, 2026-10-12

The follow-up replaces namespace-wide, restart-only ambiguity with per-tuple
membership, immutable conntrack identities and versioned projections. Source
provenance comes from actual local output or a bidirectionally verified veth
packet. Existing platform measurements and `dst_nat_ip`/`dst_nat_port` semantics
are preserved. The local bounded `/debug/conntrack` endpoint adds no platform
points, fields or time series. No NAT state is persisted.

Two runtime defects appeared only in native traffic. An AF_PACKET consumer can
call `consume_skb` while another reference still delivers the same packet to NAT;
cleaning ingress at that entry erased valid provenance. Final `__kfree_skb` now
cleans scratch evidence. On both Debian 6.1 guests, module disassembly shows
`nf_nat_inet_fn` calling `nf_nat_manip_pkt` directly, bypassing the separately
attachable `nf_nat_packet` symbol. The modern path hooks the actual manipulator
and obtains local-output evidence before NAT. The 4.15 path retains its separate
packet call. UDP identity is created before sending, and a fixed three-attempt
read retries transient writers without sleeping or accepting ambiguous evidence.

| Native coverage, kernel BTF hidden | Result |
| --- | --- |
| 6.1.0-53-amd64, two vCPUs, 1 GiB | Verified veth TCP/UDP, pre-existing TCP and namespace isolation; sampled RSS 118.0–120.4 MiB |
| 6.1.0-53-686, two vCPUs, 1 GiB | Same endpoint and byte checks; sampled RSS 88.3–88.7 MiB |
| 4.15.0-213-generic i686, one and two vCPUs, 1 GiB | Same endpoint and byte checks; observed one redundant `sk_destruct` entry miss per run, recorded explicitly below |
| 6.1.0-53-amd64, four vCPUs, 1 GiB, sustained DNAT | 64 concurrent clients for 120 seconds; 6,656 connections and 42,353,792 bytes per direction match on both sides; sampled RSS 114.8–136.9 MiB |

Each baseline verifies 1,000 direct TCP connections in each IP family and 1,000
root DNAT connections, with 115,000 written and 146,000 read application bytes per
target. UDP contributes 800 bytes/100 completed datagrams per direction and side
in each family. The veth client sees backend 18289 with 64 TCP bytes/direction and
backend 18389 with 32 UDP bytes/direction. Twenty rapidly recreated UDP sockets
reuse one four-tuple while its conntrack owner survives; all 320 bytes/direction
retain backend 18389. A TCP connection established before collector startup
retains backend 18288 after its next 32-byte exchange. Two simultaneous private
namespaces reuse TCP and UDP four-tuples with distinct backends 18089/18090 and
18189/18190, without crossing endpoints. An early zero-byte handshake snapshot
may still precede NAT evidence; it stays unknown instead of claiming a backend.

A separate actual-kernel map fixture runs 1,000 conflict/reclamation cycles.
Two owners prevent attribution; a stale retirement command cannot remove a newer
owner; removing one owner leaves the index blocked until Go verifies singleton
membership. A captured projection is rejected after a source revision changes,
and an unrelated writer does not stall another tuple. With 1,024 slots, 76 of
1,100 owner admissions fail visibly; releasing 256 slots admits 76 fresh owners.
Stale prune commands are rejected. The real private Unix socket filter path and
bounded conntrack netlink dump execute successfully on all three kernels. This
map fixture exercises kernel admission and maintenance with synthetic owners;
it does not establish an arbitrarily high live conntrack capacity.

The final DNAT soak has zero sampled NAT-map admission failures, flow-admission
failures, perf loss/read errors, packet-ring drops and sender errors. It emits
30 grouped problem logs and six node metric points, at most three samples/log;
these include intentional business faults and bounded collection-coverage notices.
Partial ownership scans defer uncovered repairs while already verified tuples
remain usable. The 6.1 suite loads 16 objects/283 programs; 4.15 loads 11 compatible
objects/152 programs. RSS is sampled process memory, not peak/node memory; it
excludes separately charged kernel BPF maps. Traffic is deliberately paced and
this is not a throughput-limit or multi-day production benchmark.

Both final 4.15 runs observe one `sk_destruct` entry-probe miss, and upload a
`capture_loss` problem. This entry applies to every socket family; the miss's
socket cannot be identified from the kernel profile. Independent native
`tcp:tcp_destroy_sock` perf records have zero loss/read errors, all measured TCP
connections/bytes match, and final socket identities remain within the fixture's
small live-socket bound. The validator records this residual miss instead of
mislabeling it as an I/O return-probe loss. Other missed probes, missing/replayed
traffic, an incomplete destroy stream or an unreclaimed identity backlog still
fail acceptance. Earlier generic zero-miss failures are retained, and their
serial evidence was revalidated with this explicit rule. This result does not
claim loss-free instrumentation on every 4.15 workload.

The complete eBPF Go tree passes amd64, race and 386 tests with ELF symbols
preserved. DataKit's eBPF input tests pass. All BPF objects and collectors build
for amd64, 386 and arm64; arm64 still lacks a native run. Changed-code lint,
Go/C formatting, copyright, prohibited-function, Python syntax and whitespace
checks pass. Markdown checks compare new findings against the existing document
baseline.

Local evidence is under
`/home/vico/ebpf-refactor-validation/nat-followup-20261012/`:

- `native-amd64-manip-v2/`
- `native-386-manip-v2/`
- `native-386-415-retry-accepted/`
- `native-386-415-final-single-cpu/`
- `native-amd64-nat-soak-retry/`
- `accepted-summary.json`

Commands, raw serial logs and validated results are retained. Missing privileges,
unverified ingress, undiscovered namespace/veth topology, unknown zones, offload,
socket load balancing and multi-stage CNI paths can still leave endpoints unknown.
Representative customer CNI/vendor kernels require deployment acceptance.

## Review regressions, 2026-10-14

The review against 5e080ad259 identified three remaining defects. The PG/AMQP
first-frame sequence and unknown socket direction regressions fail before the
fix and pass afterwards. Frame tests cover every two-part split position in
pipelined request/response data and both connection directions. Only explicit
incoming/outgoing socket evidence suppresses the packet-direction fallback.

Metadata exec readers now refresh CPU rings every second. A ring addition or
retirement invalidates cached process ownership; the tracing path also schedules
reconciliation. Coverage gaps have no exact lost-event count and are not reported
as a fabricated perf LostSamples value.

Native KVM tests ran on amd64 Linux 6.1.0-53 and i386 Linux 4.15.0-213. Each ran
12 same-PID/same-name exec cases: CPU 1 offline before reader startup, online
refresh, old metadata invalidation, exec pinned to the newly online CPU, and
rejection of confident pre-gap socket ownership. Both metadata-only and tracing
paths, with full and stripped Go executables, passed three repetitions each.
The old metadata reader, rebuilt with a Go overlay, fails the same offline to
online test. CPU hotplug is only enabled by DK_EBPF_TEST_CPU_HOTPLUG=1 in an
explicit isolated guest; the test restores CPU 1 on cleanup.

Evidence is retained outside the repository under
/home/vico/labs/dk-ebpf-acceptance-20261013/guests/review-20261014-hotplug-*
(command, test binary SHA-256, initrd and raw serial output), with unit/race/lint
logs under the sibling logs directory. All eBPF internal/pkg and input tests pass
on amd64 and 386; the changed protocol, netflow, procwatch and vendored perf
packages pass race tests. Full make lint passes. All 16 amd64 and 386 BPF objects
were rebuilt into the lab without replacing repository objects. The attempted
arm64 BPF rebuild lacked matching local kernel headers; arm64 native execution
remains unverified.

This review regression run does not close the final long-duration connection,
byte, NAT and L7 accounting acceptance, or the customer same-load RSS, kernel
map, CPU, disk I/O, loss and data-volume comparison. Those remain separate
acceptance requirements; a successful CI or short native regression does not
substitute for them.

The subsequent amd64 native run without CPU hotplug passed full accounting:
120 seconds, 32 concurrent DNAT workers, 3,680 connections and 23,532,416 bytes
per direction, plus concurrent L7, TLS and network fault fixtures. A separate
600-second run with CPU hotplug matched 18,355 connections, 117,359,616 bytes
per direction and NAT attribution, but strict L7 continuity validation failed
on coverage gaps during hotplug. That combined run is not a full acceptance
pass; both raw logs and the failed result remain in the lab. These runs used
5f9117ade0, before the optional-field export change below.

New netflow diagnostics now omit counters without nonzero interval increments.
Duration and SRTT groups require a sample count; real zero measurements remain
present. Internal role counters still aggregate numerically, while export uses
one string field, tcp_role_observed (client/server/unknown/mixed), omitted when
no new roles were observed. Output compatibility regressions cover mixed roles,
missing fields, zero-valued samples and the unchanged legacy fields/tags. The
collector measurement declaration and both language documents use the same
string schema. No native acceptance is claimed for this export-only revision.


## 2026-10-14 dependency fork migration

The cilium/ebpf corrections are maintained in GuanceCloud/ebpf on branch
`datakit-v0.11`, tag `v0.11.0-dk.1`, commit
`ac3fac7e94cf76debbdeb7e6accf6b0e10e44722`, based on upstream `v0.11.0`.
DataKit pins that version with a module replacement. All six dependency
implementation files are byte-for-byte identical to the pre-migration vendor
patches; this migration does not alter the collector or its exported fields.
A complete module vendor generation reproduced the cilium implementation
without manual source patches. Dependency tests now live in the fork, since
`go mod vendor` intentionally excludes test files.

Validation:

- Fork amd64/386 focused regressions, amd64 race regressions and arm64 build
  passed. GitHub workflow run `38550731012` passed both architecture jobs.
- Fork-native perf tests ran in isolated KVM guests: amd64 Linux 6.1.0-53 and
  i386 Linux 4.15.0-213. Both passed detached-event detection, retired-buffer
  draining and actual perf batch delivery, sparse-tail and blocked-close
  tests. i386 additionally passed forward/reverse counter-wrap regressions.
  None of these native tests skipped. Guest commands, binary hashes and raw
  serial logs are archived under `guests/fork-perf-{amd64,386}`; the combined
  result is `logs/fork-perf-native-result.json` in the validation lab.
- DataKit amd64/386 bpfutil, procwatch, netflow, protocol and eBPF input tests
  passed with the pinned fork. The full DataKit `make lint` passed.

This verifies dependency migration and focused reader behavior. It does not
close the outstanding full long-duration traffic/L7 accounting, customer
same-load resource comparison, or native arm64/kernel/CNI acceptance items.

## Network diagnostic volume sample

This historical no-BTF native fixture result was moved from the user-facing
collection-quality guide during the 2.15.0 documentation review. It is not a
new validation run or a claim about all production workloads.

- Approximately 145 seconds produced 22 diagnostic summaries and four node
  metric points, with 40 metric time series.
- Summary line-protocol records were 1770 B minimum, approximately 2190 B on
  average, and 3519 B maximum.
- At the end, `logs_limited_total`, `output_rejected_points_total` and
  `output_dropped_points_total` were zero; `connection_evidence_complete` was 1.
- `samples_omitted_total=6` counted omitted representative samples, not six
  complete problems lost.
- For 1000 TCP short connections in each of IPv4 and IPv6, sent and received
  byte totals matched the injected workload.

These results apply to that fixture. Customer-scale kernels, connection
lifetimes and fault rates still require resource, coverage and volume baselines.


## 2026-10-14 L7 recovery from dev

The recovery branch starts at dev 561ba9e297. Runtime candidate
6faffe2ffb0a2f3d526dc5b604592a81c3fbc8ec passed the original 600-second
combined amd64 Linux 6.1.0-53 CPU-hotplug scenario with strict L7 continuity
checks retained. Binary SHA-256:
be969b0a875c227be0fe3bedd29112b0c73dc037afd42333c6d9eea74ca8ba66.

| Accounting | Result |
| --- | --- |
| DNAT soak, 32 workers / 600 seconds | 18,303 connections, exact |
| Application bytes | 116,974,592 in each direction, exact |
| NAT | soak, preexisting/veth repair and separate namespace identity cases passed |
| Concurrent L7 | 128 requests / 256 client-server sides, exact |
| OpenSSL | 4 modes / 8 sides, 4,063 request and 40 response bytes, exact |
| Zero-copy L7 | fixed/chunked/mapped/header/shutdown cases passed |
| CPU coverage | 0, 1, 2, 3; complete at final snapshot |
| Recovery | 249 buffered / 249 delivered; no recovery admission loss |
| Continuity | wire_gap, close_wire_gap, source_gap and output_failed all absent |

Exact command (run only in the isolated privileged validation environment):

```sh
python3 /home/vico/worktrees/dk-ebpf-l7-recovery/internal/plugins/externals/ebpf/vm/i386-smoke.py --arch amd64 --kernel /home/vico/labs/dk-ebpf-acceptance-20261013/guests/amd64-61/vmlinuz --busybox /home/vico/labs/dk-ebpf-acceptance-20261013/guests/386-61/base-root/bin/busybox --binary /home/vico/labs/dk-ebpf-acceptance-20261013/datakit-ebpf-l7-recovery-v2-candidate-amd64 --rootfs /home/vico/labs/dk-ebpf-acceptance-20261013/guests/amd64-61/base-root --setup /home/vico/labs/dk-ebpf-acceptance-20261013/guests/amd64-61/base-root/setup --nat --nat-followup --nat-identity --soak-nat --soak-seconds 600 --soak-concurrency 32 --duration 780 --connections 100 --l7 --l7-delay 50 --require-diagnostic-offsets --full-network-metrics --cpus 4 --memory 1536 --resource-sampling 30 --output /home/vico/labs/dk-ebpf-acceptance-20261013/guests/l7-recovery-v2-long-amd64 --cpu-hotplug --network-diagnostics
```

Full accounting is guests/l7-recovery-v2-long-amd64/result.json; command and
binary identity are logs/l7-recovery-v2-long-amd64-command.json in the lab.
Raw serial.log is retained alongside that result. Baseline failed samples remain
under guests/review-20261014-native-complex-amd64 (wire_gap=12,
close_wire_gap=3, source_gap=1, output_failed=153).

The old-kernel direct hash-value attempt failed native Linux 4.15 verification
and is retained under guests/l7-recovery-short-386. The corrected array/ownership
implementation loads all 65 legacy apiflow programs there. Independent native
amd64 Linux 6.1 and i386 Linux 4.15 syscall fixtures both passed: all 2,048 admitted
records delivered in order, the 2,049th rejected explicitly, and a failed ACK did
not reopen perf. Both kernels also passed actual 1,000-record batch and orderly
stream-shutdown draining tests. None of these isolated tests skipped.

The first full 4.15 guest overlay had mismatched 6.1 modules and exited before
traffic; this is recorded, not counted as an acceptance pass. Native complex
traffic passed with a matching i386 6.1 overlay: 120 seconds / 32 workers,
3,680 connections and 23,408,640 bytes per direction, with exact NAT and L7
accounting. Customer paired
RSS/map/CPU/disk-I/O/loss/data-volume validation and native arm64/kernel/CNI
coverage remain separate requirements. Arbitrary HTTP header/HPACK/other
protocol gaps still require conservative framing protection; see L7-RECOVERY.md.

## 2026-10-18: current transaction candidate native rerun

The current transaction candidate passes the strict combined native scenarios
with the same accounting checks retained:

| Case | Load duration / concurrency | Connections | Bytes per direction | Process RSS high-water |
| --- | --- | --- | --- | --- |
| native-amd64-final | 600 s / 32 | 18,208 | 116,441,088 | 174.72 MiB |
| native-386-final | 180 s / 32 | 5,411 | 34,589,824 | 137.41 MiB |
| native-amd64-128 | 120 s / 128 | 14,720 | 93,537,024 | 221.35 MiB |

All three runs match connection/byte/NAT/L7 totals, including ten zero-copy
rounds, 128 concurrent L7 requests / 256 client/server sides, CPU hotplug,
diagnostics and shutdown. The 600-second amd64 run also includes a 220-second
keepalive idle pause. All perf, packet-socket, sender and admission loss/error
counters are zero; final CPU coverage is complete and the TCP stats map ends
at two entries.

These results replace the historical strict-L7 failure as evidence for this
candidate's targeted fixture. Native HTTP/1 and bidirectional HTTP/2 packet
capture/encoding tests and a real-wire race run also pass. See
[transaction-native-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/transaction-native-validation-20261018.json)
for exact candidate source/binary identity, full commands, raw log hashes and
failed baseline samples; see the latest MEMORY-VALIDATION.md section for
component-test pacing and resource scope. Customer paired resource/data-volume
comparison, native arm64 and representative kernel/CNI acceptance remain open.

## 2026-10-18 default-cadence burst follow-up

The current Go-only completion-consumption candidate passes a fresh native
Linux 6.1.0-53-686 KVM run: 4096 HTTP/1 transactions and 8192 HTTP/2 endpoint
records without per-batch consumer pacing, no ring drops or retained owners,
and a 60-second/concurrency-32 IPVS/NAT/connection/byte/L7/hotplug regression.
Full commands, exact source/binary hashes and loss/map counters are retained
in [default-gather-validation-20261018.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/default-gather-validation-20261018.json).
This does not replace customer all-plugin resource acceptance or represent a
new long-duration candidate run. Existing BPF objects were loaded, not rebuilt.

## 2026-10-19: continuous HTTP, NAT views and failed-payload repair

Earlier sustained runs combined a bounded L7 fixture with raw TCP soak traffic.
The new `--soak-http` fixture sends independently checked HTTP requests and
responses for the entire soak, rotates connections every 50 transactions and
repeats CPU offline/online while those transactions are active. Strict checks
cover both endpoint counts/bytes/status and the client's translated endpoint.
Lost, duplicated, byte-mismatched, wrong-status and wrong-NAT control mutations
are all rejected by the validator on both architectures.

The original 600-second i386 baseline completed 891,454 application transactions
but exported 891,365 client and 891,411 server transactions; 38,186 client
transactions lacked NAT tags. A diagnostic reproduction identified a completed
128-byte write with no captured payload at transaction 32: the exact remaining
19 client transactions were lost. Keeping socket NAT proof repaired that client
path, but a separate 600-second rerun still lost 22 server transactions.

Fault injection then established the other endpoint's root cause: local IPVS
server I/O uses its backend address while replies at the packet socket can use
the service VIP. Injecting capture failures at the 32nd request/response on both
endpoints completed 44,846 application transactions but exported only 27,830
server transactions. The corrected existing-cache NAT-view binding passed the
same class of injection: 3,452 intentional failed payload reads, 43,238 client
transactions and 43,238 server transactions, with exact bytes and NAT tags.

These failure binaries/logs remain in `/home/vico/labs/dk-ebpf-soak-20261019`.
Injection is confined to a local test object; production objects were restored.
All eBPF/input package unit tests, three L7 race rounds, lint and all three
collector builds pass. Native Linux 4.15 i386 verification loads all 65 legacy
API-flow programs, among 156 programs across 11 compatible objects; this is a
verifier check, separate from a traffic run. Native arm64 and customer paired
resource/data-volume/kernel/CNI acceptance remain outside these local results.

Final continuous-traffic acceptance on the same implementation passes:

| Native kernel / NAT | Application transactions | Client / server transactions | Connections | Bytes per direction | Sampled RSS peak | Collector CPU |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| amd64 Linux 6.1 / netfilter | 905,425 | 905,425 / 905,425 | 18,118 | 115,894,400 | 180.96 MiB | 0.162 cores |
| i386 Linux 6.1 / IPVS | 901,262 | 901,262 / 901,262 | 18,046 | 115,361,536 | 146.49 MiB | 0.248 cores |

Both runs use four vCPUs, 1,536 MiB guest RAM, a 600-second HTTP soak,
32 workers, no BTF, active CPU hotplug and a 220-second keepalive idle case.
The connection count exceeds the fixture's 16,384-port ephemeral range.
Client NAT tags, HTTP status, connection/byte totals, TLS/vector/zero-copy
fixtures and final shutdown all pass. Native checks load all 291 programs
across 16 objects on each Linux 6.1 guest. The TCP lifecycle lost/read-error and
flow/socket/diagnostic admission counters are zero; online CPU coverage is
complete. Netflow wakeup notifications fail 47/29 times, but snapshot-based
accounting remains exact. i386 also records one user-payload read failure
without an application/L7 accounting gap. General recovery/drop counters are
retained; this is not a claim that every counter or arbitrary stream gap is zero.

RSS is sampled from the collector process; CPU is the process average over
guest uptime 150–650 seconds and excludes BPF time charged to applications.
The initramfs fixture cannot measure production physical-disk I/O. Resource
figures are local controlled-load results, not a customer 1.5 GiB reduction claim.

[continuous-http-nat-validation-20261019.json](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/blob/2428eafad1f93597398b25e7ecb496e26b054e50/internal/plugins/externals/ebpf/vm/continuous-http-nat-validation-20261019.json)
records full commands, binary/object/source identities, raw log/result hashes,
retained failed controls and strict validator mutations. One post-build comment
clarification is recorded explicitly; executable statements and layouts are
unchanged. The corresponding production changes are described in
[L7-RECOVERY.md](L7-RECOVERY.md).


## 2026-10-27: NAT publication and cross-CPU recovery accounting

The local customer-fix candidate passed fresh native Linux 6.1 runs with BTF
hidden, continuous HTTP, CPU offline/online, DNAT follow-up and namespace
identity checks, TLS, vector I/O, and zero-copy metadata safety checks:

| Native architecture | HTTP load / workers | HTTP transactions per endpoint | Connections | Bytes per direction | Sampled process RSS peak |
| --- | --- | ---: | ---: | ---: | ---: |
| amd64 | 600 s / 64 | 1,817,446 | 36,373 | 232,633,088 | 191.14 MiB |
| i386 | 60 s / 32 | 88,075 | 1,785 | 11,273,600 | 110.58 MiB |

Both endpoints match the independent application totals, including the client
NAT endpoint. All 295 programs across 16 objects load on each guest. TCP
lifecycle lost/read errors and flow/socket/diagnostic admission failures are
zero. No wire/source gap or stream quarantine is present. Recovery buffers and
delivers 4,342/4,342 amd64 and 2,506/2,506 i386 records. Netflow wakeup
notification failures are 4 and 94 respectively; snapshot accounting remains
exact. Recovery `no_entry` is a transport decision counter, not a count of lost
application transactions.

The retained failing NAT sample proves that the userspace ESTABLISHED marker
occupied a NAT publication bit and invalidated a correct kernel mapping. The
marker now uses an independent low bit. A separate retained 600-second sample
has 1,755,763 application requests but 1,755,273 client and 1,755,353 server
transactions. Its parser could expire while an earlier CPU record was still
inside the transport-recovery wait. The parser deadline now includes that wait,
the polling interval and the consumer tick; deterministic red/green coverage
and the fresh long run above exercise the repaired ordering.

The zero-copy validator no longer requires the removed packet-capture backend
to reconstruct HTTP headers it never observes. It still checks exact TCP bytes,
observed fixed-body/header transactions, explicit framing-gap counters and all
normal HTTP/TLS/NAT accounting. It rejects fabricated unseen-header transactions.
Seven negative controls cover dropped/duplicate HTTP, incorrect NAT, fabricated
headers, missing TCP bytes, a restored packet backend and missing gap counters.
The global wire/source continuity guard remains strict.

[final-accounting-validation-20261027.json](final-accounting-validation-20261027.json)
records full commands, binary/validator/raw-result hashes, production source
identity and retained failing controls. These no-BTF runs precede only the final
current-sysfs-BTF resolver fast path; that separate path is validated on native
arm64. The candidate remains local and uncommitted. Process RSS/CPU excludes
kernel map memory, parent DataKit and BPF CPU charged to applications; initramfs
I/O cannot establish customer disk overhead. Customer same-load and representative
kernel/CNI acceptance remain separate requirements.


## 2026-10-27: arm64 startup regression and current-kernel BTF

On native Ubuntu arm64 Linux 6.8.0-147-generic, official 2.14.3 starts through
its BTF path; 2.15.0 and 2.16.1 reproduce the IPv6 cork discovery failure.
In an isolated PID namespace, 2.14.3 starts, while 2.15.0 reports a missed TCP
offset event. The new mandatory socket confirmation exposes a preexisting
ARM ninth-argument ABI error and assumes that userspace PID/TID equals the
kernel probe identity.

The candidate fixes the ARM stack argument location and rejects changing
TCP_INFO reference samples without advancing offset candidates. It also uses
complete BTF from the current kernel's fixed sysfs path directly for base/TCP
sequence and HTTP fields. External BTF, incomplete fields and cached candidates
still require live confirmation; no process scan or namespace helper was added.
Startup failures also reach the existing configured collector log.

The exact final ARM binary passes two independent 200-request HTTP tests, with
and without PID namespace isolation: 200 transactions at each endpoint, one
established/closed connection, and matching 21,400/20,600 directional bytes.
A forced no-BTF cold start with the test-created cache removed also passes;
all 34 base offsets agree with the current-kernel BTF path. Earlier repeated
native socket confirmation passed 100/100 after the TCP reference repair.
Commands, source/binary identities, original version failures and cleanup are
included in the same JSON evidence above. No test process or kprobe remains.

The user's Apple VM Linux 6.18 environment was unavailable. PID namespace tests
share the host network namespace and run the fixture outside the collector PID
namespace; they establish startup and transaction/byte accounting, not complete
process/Kubernetes metadata support in every container configuration.


## 2026-10-28: BTF reuse and bounded no-BTF startup

Startup now uses complete conntrack offsets from the same current-kernel BTF
layout as base and HTTP offsets. An optional missing L7 sequence field no longer
forces verified base offsets through a second private-socket discovery.

Native ARM 6.8 investigation found that the old no-BTF sequence scanner only
searched upward from srtt_us=1672, but write_seq is at 1572. It exhausted its
31.262-second scan, delayed netflow readiness to about 34.9 seconds and disabled
HTTP. The replacement uses the existing bounded private-socket/SYN/changed-value
confirmation. It forwards verified fields so the later diagnostics stage only
confirms the remaining retransmit field. The old 64 MiB temporary packet ring,
65,536-entry packet tuple map, 4,096-entry sequence-control hash map and two old
programs per object were removed; the existing 1 MiB private validation ring
remains temporary. This is startup allocation, not a steady-state RSS claim.

The same investigation found a stable-but-wrong base counter match: delivered
at 1684 was accepted as segs_in at 1736. A first greeting/echo attempt also
mistook segs_out at 1536 for segs_in. Both failed native controls are retained.
The final private workload receives a multi-segment greeting before echo
exchanges; equal Segs_in/Segs_out/Delivered reference values do not advance or
confirm candidates. Search limits remain unchanged. Ten native ARM no-BTF cold
runs match the current BTF offsets, and a real accepted old cache is corrected
from 1684 to 1736 on warm startup.

Measured ARM startup to HTTP readiness with the same feature configuration:

| Case | Before | After |
| --- | --- | --- |
| Current-kernel BTF, cold | 0.828 s | 0.746 s |
| Current-kernel BTF, warm | 0.746 s | 0.746 s |
| No BTF, cold, HTTP requested | netflow at 34.926 s; HTTP unavailable | 4.232 s; HTTP available |
| No BTF, accepted old erroneous cache | erroneous segs_in seed | 3.164 s; correct segs_in |

The earlier startup candidate also passed strict native Linux 6.1 regression
on its production source: amd64 with BTF completes 90,302 HTTP transactions at each endpoint,
1,824 connections and 11,558,656 bytes per direction; i386 without BTF completes
85,839 HTTP transactions per endpoint, 1,728 connections and 10,987,392 bytes
per direction. Both use 60 seconds / 32 workers with CPU hotplug, NAT identity
and follow-up, TLS/vector/zero-copy contracts and final shutdown. All 291
programs across 16 objects load on each guest. Lifecycle lost/read errors and
flow/socket/diagnostic admission failures are zero. Netflow notification
failures are 35/38; snapshot accounting remains exact.

[startup-offset-validation-20261028.json](startup-offset-validation-20261028.json)
retains full commands, source/binary/raw-log hashes, failed controls, native
checks and ARM timing evidence. The final ARM binary also passes two independent
200-request HTTP checks: ordinary no-BTF and BTF with an isolated PID namespace.
Each has exactly 200 client/server transactions, one established/closed
connection and matching 21,400/20,600 directional bytes. Cold timing removes the
collector offset cache without flushing OS page cache; it is one timing trial
per configuration, not a cross-environment latency guarantee. At that earlier run the ARM
host had no conntrack/NAT modules loaded, so actual NAT accounting used the native VM
results above; the dual-host extension below adds native ARM NAT evidence. Test processes, temporary probes and authentication helpers were
cleaned up. The user Apple VM 6.18 kernel and customer
same-load resource/CNI acceptance remain outside these local results. No
collector configuration or deployment was changed.


## 2026-10-28 dual ARM host extension

The final ARM candidate **0f629455eb7d** includes three focused root fixes:
nested namespace offsets beyond the old fixed thresholds; IPv6 TCP's direct
LOCAL_OUT path; and HTTP keepalive background-reader thread attribution.
The IPv6 change adds one optional ip6_xmit hook and reuses the existing
socket generation and same-skb proof. It adds no map, field offset, scan or
wait. Untracked sockets clear stale tokens; proof does not transfer to a
replacement skb.

| Temporary ARM environment | Offset verification | Native collection result |
| --- | --- | --- |
| Ubuntu 24.04.5, 6.8.0-147-generic | 10 cold no-BTF rounds, all 36 offsets match current BTF; cold no-BTF and isolated-PID-namespace BTF HTTP pass | IPv4/IPv6 TCP/UDP and DNAT pass with/without BTF; HTTP, OpenSSL and synchronous Go thread correlation pass |
| Ubuntu 26.04.1, 7.0.0-38-generic | 10 cold no-BTF rounds, all 36 offsets match BTF; ct_net=136, nested namespace inode=280; cold and intentionally wrong-cache warm paths pass | IPv4/IPv6 TCP/UDP and DNAT pass with/without BTF; L7 remains affected by the kernel regression below |

Each native NAT case checks 12 family/protocol/endpoint groups. Per family it
sends 200 HTTP requests over one connection (21,400/20,600 application bytes),
10 short TCP connections (640/960 bytes), and 100 UDP datagrams of 32 bytes in
each direction. Counts, bytes, UDP packets, namespace and backend IP/port must
all match. Before the IPv6 fix, short-connection NAT owners/labels were missing
on both kernels; after it all ten owners appear immediately and every final
group passes. Cases stop normally after a six-second bound and validate the
shutdown flush; they do not add a production delay. Kernel 7 netflow/conntrack
readiness is 0.403 s with current BTF and 3.868 s cold without BTF. Wrong-cache
warm readiness is 0.504/2.814 s, with erroneous segs_in=1756 corrected to 1824.

On 6.8 the same final binary also passes two 200-request HTTP checks: cold no-BTF
and current BTF inside an isolated PID namespace. OpenSSL's four read/write
API/binding combinations produce eight correct endpoint transactions, each
with 4063/40 plaintext bytes. A synchronous Go frontend/backend test has 200
requests per hop, 800 observed endpoint spans with GoIDs and 200 matching
incoming/outgoing thread IDs. Its old split-header regression fails and the
new unit/native checks pass. Go crypto/tls plaintext is not implemented: ten
successful encrypted requests have L4 bytes and no plaintext HTTP output.
Asynchronous Go HTTP writer goroutines do not gain automatic causal propagation;
their failed correlation control is retained and is not called full-chain
success.

Kernel 7 L7 loss is independently reproduced with a PID/FD-filtered native
observer and 256 writes pinned to each CPU. On 6.8, named and raw syscall
tracepoints both see 256/256 on all four CPUs. On 7.0.0-38, the named write entry
sees 256 only on CPU 0 and 0 on CPUs 1–3; the raw control sees 256 everywhere.
The faulty stable backport returns before running BPF on the other CPUs.
This matches the [upstream kernel regression report](https://github.com/actions/runner-images/issues/15003)
and [Ubuntu bug 2170225](https://bugs.launchpad.net/ubuntu/+source/linux/+bug/2170225).
Map/ring capacity does not repair this trigger gap. No kernel upgrade,
CPU-pinning workaround or extra packet-capture path was applied; this kernel
needs a fix before L7 completeness can be claimed.

Final-source native Linux 6.1 regressions also pass on amd64/BTF and i386/no-BTF:
60 seconds with 32 workers, CPU hotplug, NAT identity/follow-up, concurrent
requests, TLS/vector/zero-copy contracts and all 293 programs across 16 objects.
Strict HTTP endpoint totals are 70,535/54,762, connection totals 1432/1116 and
bytes per direction 9,028,480/7,009,536 respectively. Lifecycle lost/read errors
and flow/socket/diagnostic admission failures are zero. i386 has seven
notification failures; the authoritative snapshots still account exactly.

The dual_host_extension in
[startup-offset-validation-20261028.json](startup-offset-validation-20261028.json)
records final source/object/binary hashes, commands, failed controls and archived
raw evidence. Relevant race/unit tests and lint pass. Test processes, temporary
probes, TLS key, copied VM roots/images and private network namespaces are
cleaned up. Host network rules are unchanged; automatically loaded netfilter
modules remain loaded. SSH authentication sessions are closed. No release or
cluster configuration was changed. The exact customer Apple VM 6.18 kernel and
customer same-load resource/CNI acceptance are outside these results.
