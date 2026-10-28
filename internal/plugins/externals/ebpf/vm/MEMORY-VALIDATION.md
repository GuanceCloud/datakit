# eBPF resource and correctness validation

Historical report dated 2026-10-20. Branch: `3222-fix-ebpf-memory`.
Native acceptance below refers to `2428eafad1`. Later cleanup and algorithm
changes have their own verification boundaries. Historical results are tied
to their own source versions, not automatically to later HEADs.

The implementation descriptions and open acceptance items below reflect that
historical state. The supplemental L7 packet payload backend has since been
removed. See [release acceptance status](FLOW-ACCOUNTING-VALIDATION.md#release-acceptance-status)
for the 2.17.0 decision; historical measurements and failed results are retained.

This report covers collector-side resources and correctness. The related design
and reproduction material remains in [L7-RECOVERY.md](L7-RECOVERY.md),
[NAT-RECONCILIATION.md](NAT-RECONCILIATION.md),
[I386.md](I386.md) and [I386-VALIDATION.md](I386-VALIDATION.md).
[VALIDATION-HISTORY.md](VALIDATION-HISTORY.md) provides pinned originals,
including unsuccessful and inconclusive experiments.

## Implementation at the recorded revision

| Area | Retained change and ownership boundary |
| --- | --- |
| L7 event ordering | Two TCP byte streams and one completion stream share one ordered backing. Gap retries reuse it; consumed payload references and large drained backings are released. |
| Packet payload repair | Verified host-veth capture supplies namespace traffic; loopback and interfaces without a proven host peer retain namespace capture. Namespace generations, SYN anchors, TCP positions and NAT proof remain independent. A full frame has one immutable payload copy across proven recipients. |
| Perf overflow | A bounded recovery map retains original events in source order. Userspace ACK follows delivery. Recovery runs after perf batches; progress requests a 1 ms follow-up, and no progress restores the 100 ms idle poll. |
| Capture and output | DNS aggregation and completed network logs transfer ownership before encoding/output. Sender capacity includes queued and in-flight bytes. Detail-log admission is separate from aggregate accounting. |
| Netflow | One connection identity owns byte deltas and retirement. Scan markers replace duplicate identity state. Socket-error draining starts before probes and is independent of flow scans/output. |
| Process and probe work | Binary analysis holds an ownership reference without holding the process lock over ELF/DWARF I/O. One pinned executable serves a group of uprobes. Named Go syscall hooks avoid unrelated syscall traffic, with a complete raw fallback. Idle hooks retain the existing short restart grace and yield under resource pressure. |

AF_PACKET packet loss, unrecoverable source-event loss, Go worker rejection and
sender rejection are different stages. Their counters must not be interpreted
as one network packet/request loss rate. Recovery admission rejection also does
not by itself prove that every slot in the map is full.

## Memory accounting

Early cluster samples measured 689–1589 MiB collector RSS. Busy nodes mapped
324 MiB of packet rings and 42.2 MiB of perf rings; 32 namespace payload listeners
accounted for 256 MiB of those packet mappings. Packet/perf mappings are outside
the Go heap. BPF map memory is a separate measurement; do not add map memlock to
RSS as though they measured disjoint resident userspace allocations.

The event free lists have seven size classes, with approximately 2 MiB accounted
idle capacity per class. Active events remain charged to their owners. Payload
repair checks complete byte coverage before allocating the recovered range.
Identity, queue, decoder and sender budgets remain explicit and bounded.

When neither an explicit collector memory limit nor `GOMEMLIMIT` is set, a
finite cgroup limit supplies a Go soft budget: 35% for DataKit children (also when
the parent cannot be read), 70% standalone. Visible v1/v2 ancestors are considered
once at startup. A shared 2000 MiB cgroup therefore gives the child approximately
700 MiB of Go budget. This is not a total RSS cap or a reservation against the
DataKit parent. `dkebpf_runtime_memory_bytes{type="go_limit"}` exposes the budget.

## Most recent measured results

| Validation | Source | Result and boundary |
| --- | --- | --- |
| Strict complex traffic, 600 seconds, 32 workers | `bbfe2b2f`, source/binary hashes in state report | Linux 6.1 amd64, KVM, no BTF, CPU offline/online: 18,335 connections, 915,476 HTTP requests, 1,830,952 client/server sides, 117,180,928 bytes per direction; strict connection/byte/NAT/L7 accounting passed. |
| Strict complex regression, 120 seconds, 32 workers | `2428eafad1`, source/binary hashes in recovery report | Same guest class: 3,618 connections, 180,476 HTTP requests, 360,952 sides, 23,100,928 bytes per direction; strict accounting passed. This shorter run does not replace final 600-second acceptance. |
| Deliberately constrained perf burst, 5,121 events/run | Control `bbfe2b2f` versus `2428eafad1` | Control delivered 2,064/rejected 3,057. Candidate delivered all 5,121 with zero admission rejection, duplicates or reordering in three runs each on amd64 and native i686 Linux 6.1. This fixture is not a cluster loss-rate estimate. |
| Shared captured frame, host plus one proven peer | State report | 1460-byte payload: 3325 → 1789 B/op, 2 → 1 allocations. 16384-byte payload: about 33005 → 16621 B/op, 2 → 1 allocations. |
| Isolated retained scan state, 65,536 flows | State report | Median live heap 299.1 → 288.1 MiB with the fake store, ledger, diagnostic rows and scratch retained across GC; not whole-process or kernel-map memory. |
| Empty recovery check | Recovery report | 357–587 ns/op, 92 B/op, 6 allocations/op on the isolated native amd64 guest; not overall collector CPU. |

Both complex runs loaded 16 BPF objects / 295 programs. Selected monitor counters
(perf lost/read errors, sender errors, AF_PACKET drops and flow admission
failures) were zero, with complete final lifecycle CPU coverage. Separate health
notification failures were **26** in the 600-second run and **13** in the
120-second run. These results must not be described as “all quality counters zero.”

Sampled maximum RSS was 183.95 MiB and 159.46 MiB respectively. These are
correctness fixtures with a smaller topology, not same-load comparisons and not
evidence that a 1.5 GiB customer workload now fits in that memory.

Exact commands, source/binary hashes and result hashes remain in:

- [state-storage-validation-20261020.json](state-storage-validation-20261020.json)
- [recovery-scheduling-validation-20261020.json](recovery-scheduling-validation-20261020.json)

## Algorithm follow-up, 2026-10-20

Metadata generation validation now belongs to each event worker. Slow proc-stat
reads no longer hold one mutex across every worker; the existing 20 ms validation
scope, PID/birth checks and 8192-entry bound remain per consumer. Catalog lookup
already checks metadata freshness, so the immediately repeated epoch read lock
was removed. Exec-coverage loss still invalidates previously checked identities.

The local Go 1.26.2 / amd64 comparison against `f1f4f40d6c` used the same
benchmark API (a source overlay only adapts the old method signature).
At GOMAXPROCS=4, median cached lookup throughput time changed about 127 → 62 ns/op;
uncached lookup changed about 10.0 → 2.4 microseconds/op. Throughput is not CPU:
cached total-process CPU per operation changed about 203 → 226 ns at four
workers and 131 → 159 ns at two workers, while uncached four-worker CPU changed
about 15.9 → 8.8 microseconds/op. Per-worker validation can repeat proc reads
and cached entries across workers. These tradeoffs need same-load cluster
measurement; there is no claim of a whole-collector CPU/RSS reduction.

Payload recovery avoids walking old spans when the requested range is fully
inside the last sequence span. The cross-span copy starts at its first
contributing span after complete coverage is proved. With 512 retained spans,
median last-span recovery changed about 974 → 17 ns/op and a two-span tail
about 1005 → 492 ns/op; allocation count and bytes were unchanged. Tests cover
overlap, missing bytes, wrap, exact retained capacity and buffer independence.

Raw comparisons and source hashes are local to
`/home/vico/labs/dk-ebpf-algorithms-20261020`. Full package tests, related race
tests (three runs), architecture builds and bounded payload fuzzing are separate
from native long-load acceptance; the latter was not repeated for this follow-up.

## Pending queues and scheduling, 2026-10-20

Gap retries now walk an intrusive list of queued connections in each existing
shard, rather than scanning both connection maps. Queue transitions update the
list after releasing the decoder lock; close, expiry and shutdown unlink under
the shard lock. Moving an entry into the closed map preserves its scheduling.
Close finalization checks current map ownership, removing the old snapshot flag.

Source deduplication first checks the observed sequence bounds. Values outside
those bounds cannot duplicate a pending source identity on any CPU. Small
windows retain the allocation-free scan; a potentially duplicate source in a
backlog of at least 256 records creates a pending-only identity index.
Consumed identities are removed before records return to the pool. The index
is dropped below that threshold and rebuilt after substantial shrinkage.
TLS transitions and release also drop it. Map high-water storage is charged to
the existing flow-state budget; no queue limit or capture timeout was added.

Local Go 1.26.2 / linux-amd64, GOMAXPROCS=4 medians, three repetitions against
`a5b64a5333`:

| Isolated operation | Before | After |
| --- | ---: | ---: |
| 36 increasing-source admissions | 341 ns/burst | 224 ns/burst |
| 256 increasing-source admissions | 11.1 us/burst | 1.69 us/burst |
| 4096 increasing-source admissions | 3.49 ms/burst | 25.0 us/burst |
| 4096 interleaved-CPU admissions | 3.53 ms/burst | 293 us/burst |
| 4096 decreasing-source admissions | 3.55 ms/burst | 24.5 us/burst |
| Gap retry: four queued, 4096 idle connections | 27.4 us/sweep | 0.675 us/sweep |
| Gap retry: four queued, 65536 idle connections | 795 us/sweep | 0.673 us/sweep |

The admission benchmark uses one TCP direction and reused record/backing
storage to isolate source deduplication and admission. It does not measure
cross-direction slice movement, packet capture or end-to-end loss. Interleaved
4096-record bursts now allocate about 413 KiB in 37 allocations while building
and growing their index; monotonic bursts, all tested 36/256-record cases and
these gap retries allocate nothing. This allocation volume includes transient
map growth, not a claim about retained heap. The 4096-identity retained-budget
estimate is about 256 KiB.

Packing queue flags keeps the amd64 FlowPipe allocation at 576 B/object in both
versions (the struct's measured size changes from 528 to 552 B). This is specific
to this Go/architecture allocator; it is not a whole-collector RSS measurement.

Regressions cover a seeded pending-record admission oracle, uint64 counter
bounds, partial/full drain, index shrinkage, TLS, budget release, open-to-closed
movement, intrusive-list unlinking, expiry and retirement races. Raw commands,
comparisons and source hashes are local to
`/home/vico/labs/dk-ebpf-pending-20261020`. Full package/race/lint checks and Linux amd64/386/arm64 builds are
recorded there. The new targeted 386 userspace regressions also passed three
runs under the amd64 WSL kernel's compatibility mode; this does not validate
native i386 kernel probes. Native long-load and same-load cluster acceptance were not
repeated for this follow-up.

## Metadata resolution and proc-stat parsing, 2026-10-20

The two-thread resolver saturation recorded at `1e11dc31be` is now reproduced
and corrected. Resolve and ResolveWithProcFD deleted a PID after a cache miss,
allowing a concurrent publisher's result to be erased before the next exec
saved its connection owner. Deletion now requires an observed name/start-time
mismatch; a miss alone never authorizes it. No lock, cache or retry layer was
added. A deterministic delayed-publication regression fails for both paths on
the old implementation and passes with the fix.

The unchanged concurrent-resolution race test exceeded a 20-second deadline
at GOMAXPROCS=2 before the fix. The deletion-only fix passed that test and both
new path regressions three times in about 2.2 seconds, before changing the stat
parser. Final complete L7/procwatch race tests passed three repetitions at two
execution threads, including the previously uncompleted saturation case.

Proc stat parsing now iterates fields through start time without copying the
full record or splitting all fields into a slice. Only the owned process name
escapes. An original-parser oracle covers errors, field boundaries, Unicode
whitespace and names with spaces/parentheses/newlines; bounded fuzzing passed
95,603 inputs. It changes neither proc reads nor process-generation checks.

Local Go 1.26.2 / linux-amd64 / GOMAXPROCS=2, three-run medians:

| Operation | Time before / after | Allocated bytes before / after |
| --- | ---: | ---: |
| Parse current proc-stat identity | 569 / 195 ns | 1216 / 16 B |
| Cached Resolve, parallel, including real proc reads | 4.61 / 4.24 us | 1649 / 448 B |

These isolate allocation and resolver behavior, not whole-node RSS or CPU.
Commands, comparisons and source hashes are local to
`/home/vico/labs/dk-ebpf-resolve-20261020`. Full eBPF/input/external tests,
lint, three-architecture builds and targeted 386 userspace regressions are
recorded there; userspace compatibility tests do not replace native kernel
probe or same-load cluster acceptance.

## TCP stream delivery allocations, 2026-10-20

The bpf-netlog HTTP/HTTP2 path allocated a delivery slice for every normal
payload-bearing TCP packet. The usual single delivery now travels inline in the
return value; only additional deliveries drained from a reorder backlog need a
slice. Results remain independent of subsequent Push calls. The temporary
return value is larger, but no persistent connection fields, caches or limits
were added, and exported fields and transaction accounting are unchanged.

Draining also used to advance the buffered slice past its consumed prefix,
discarding capacity needed by the next reorder burst. The drain now compacts
pending segments once and clears consumed slots, preserving reusable capacity
within the existing segment bound without retaining delivered payloads.

Local Go 1.26.2 / linux-amd64 / GOMAXPROCS=2, five-run medians:

| Operation | Time before / after | Allocated bytes before / after | Allocations before / after |
| --- | ---: | ---: | ---: |
| Consume an in-order payload packet | 71.1 / 32.7 ns | 64 / 0 B | 1 / 0 |
| HTTP transaction, whole header | 1015 / 794 ns | 656 / 528 B | 8 / 6 |
| HTTP transaction, split header | 1032 / 937 ns | 784 / 592 B | 11 / 8 |
| HTTP2 transaction | 1175 / 1115 ns | 1456 / 1328 B | 21 / 19 |

An isolated continuous reorder-burst comparison, after inline delivery was
already enabled, reduced metrics-only buffer allocation from 64 to 0 B/burst;
payload capture fell from 133 to 69 B/burst. Buffered payloads still require
owned copies, and extra deliveries still allocate. Timing varies on the local
host; these are handler/allocation measurements, not whole-collector RSS or CPU
acceptance.

Full eBPF/input/external package tests, three L4 race repetitions, lint and
CGO-disabled Linux amd64/386/arm64 builds passed. HTTP and HTTP2 fragmentation
fuzzers passed 35,688 and 22,528 inputs respectively. New regressions cover result
lifetime, early consumer exit, sequence wrap and partial drains with buffered
FIN metadata and released payload references. Targeted 386 userspace tests
passed three runs under amd64 WSL compatibility mode; native i386 probe and
same-load cluster acceptance were not repeated. Commands, raw benchmarks and
logs are local to `/home/vico/labs/dk-ebpf-stream-20261020`.

## Database stream input copies, 2026-10-20

Redis, MySQL, PostgreSQL and AMQP copied every input batch into decoder-owned
storage before parsing, even when all frames were complete. With no pending
partial frame, they now borrow input only during Decode and clone an incomplete
tail before returning. An existing partial frame keeps its owned append/compact
path. No state fields, caches, limits or exported fields were added.

The shared change is one batch-entry helper and a borrowed-tail branch in the
existing batch finalizer. Frame timestamps, correlation sequences and byte
accounting remain unchanged. Regressions compare stable input against immediately
overwritten pooled input, both whole and fragmented, for all four protocols.
Omitting the tail copy in a local negative control fails all four cases.

Local Go 1.26.2 / linux-amd64 / GOMAXPROCS=2, five-run medians. Body cases contain
32 KiB application data in complete input batches and include transaction export:

| Operation | Time before / after | Allocated bytes before / after |
| --- | ---: | ---: |
| Redis bulk reply | 6855 / 1564 ns | 43856 / 2872 B |
| MySQL result body | 8191 / 1766 ns | 43848 / 2856 B |
| PostgreSQL result body | 8238 / 2100 ns | 44432 / 3440 B |
| AMQP publish body | 6953 / 1312 ns | 43952 / 2992 B |
| Existing MySQL 100-small-row benchmark | 2567 / 2397 ns | 2456 / 1792 B |

Fragmented bodies still need assembly. Five alternating baseline/candidate runs
of the fragmented Redis case measured 25.96 / 26.03 us medians, with no material
timing change. The existing Redis 64-command pipeline allocated 125898 / 124682 B
and measured 59.6 / 60.6 us; no CPU gain is established for that small-frame case.
These are cumulative allocations and local timings, not collector RSS or
same-load cluster acceptance.

Full eBPF/input/external tests, L7 race repetitions and lint passed. The final
ownership regressions passed three race repetitions and 31,348 fuzz inputs.
Linux amd64/386/arm64 CGO-disabled builds passed; the targeted 386 userspace
regressions also ran successfully three times under amd64 WSL compatibility.
No BPF objects or native kernel-probe acceptance were rerun. Commands, overlays,
raw benchmarks and logs are local to
`/home/vico/labs/dk-ebpf-stream-borrow-20261020`.

## Cleanup verification, 2026-10-20

After removing unused tag/trace/serialization wrappers, the full eBPF, input and
external-process package tests passed without the Go test cache. Related L4/L7/
netflow race tests passed three runs, lint reported zero issues, and CGO-disabled
Linux amd64/386/arm64 builds passed. Formatting, diff whitespace, archived-report
hashes and surviving local document links were checked. The reproducible tests,
fixtures and native harness remain; this cleanup did not rebuild BPF objects or
rerun native complex-load acceptance.

## Reproduction

Run ordinary checks from the repository root:

```sh
go test -mod=vendor ./internal/plugins/externals/ebpf/... ./internal/plugins/inputs/ebpf ./internal/plugins/inputs/external
go test -mod=vendor -race -count=3 ./internal/plugins/externals/ebpf/internal/l4log ./internal/plugins/externals/ebpf/internal/l7flow/... ./internal/plugins/externals/ebpf/internal/netflow
golangci-lint run ./internal/plugins/externals/ebpf/... ./internal/plugins/inputs/ebpf/... ./internal/plugins/inputs/external/...

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -mod=vendor -tags=ebpf,netgo -o /tmp/datakit-ebpf-amd64 ./internal/plugins/externals/ebpf/cmd/datakit-ebpf
CGO_ENABLED=0 GOOS=linux GOARCH=386 go build -mod=vendor -tags=ebpf,netgo -o /tmp/datakit-ebpf-386 ./internal/plugins/externals/ebpf/cmd/datakit-ebpf
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -mod=vendor -tags=ebpf,netgo -o /tmp/datakit-ebpf-arm64 ./internal/plugins/externals/ebpf/cmd/datakit-ebpf
```

Native tests requiring maps, packet sockets, CPU hotplug or probe attachment can
skip in an ordinary unprivileged Go run. The native reports record guest kernels,
fixture objects, environment and explicit executed test names; a build or
skipped unit test is not runtime validation.

For a fresh strict acceptance, provision the guest inputs documented in
[I386.md](I386.md), then run the existing harness (replace the input/output paths):

```sh
python3 internal/plugins/externals/ebpf/vm/i386-smoke.py \
  --arch amd64 --kernel KERNEL --busybox BUSYBOX --binary COLLECTOR \
  --rootfs ROOTFS --setup SETUP --output OUTPUT \
  --nat --nat-followup --nat-identity --soak-nat --soak-http \
  --soak-seconds 600 --soak-concurrency 32 --duration 780 --connections 100 \
  --l7 --l7-delay 50 --cpu-hotplug --network-diagnostics \
  --require-diagnostic-offsets --full-network-metrics \
  --cpus 4 --memory 1536 --resource-sampling 30
```

The harness retains strict counts, fails on kernel panic/lockup markers, and
exports result/serial artifacts. Also retain the exact tested commit, binary
hash, invocation and failed samples. `resource-plan.json` and
`resource-workloads.py` remain the reusable resource-workload input/driver.

## Acceptance items open at the report date

- The latest functional candidate needs its own final 600-second complex traffic
  run. The prior successful 600-second result remains scoped to its earlier source.
- The final candidate needs same-load testing/customer measurements for collector
  RSS, container working set, BPF map memory, CPU, disk I/O, loss at each stage
  and additional exported data volume.
- Prior cluster observations on `bbfe2b2f` still showed AF_PACKET drops and L7
  worker contention on payload-cache/process metadata locks. The perf scheduling
  fix does not establish that those separate bottlenecks are resolved.
- Native arm64 runtime and representative customer kernel/CNI coverage remain
  open; cross-build success is not runtime acceptance.
- An earlier native i386 shutdown soft lockup did not reproduce in later matched
  runs, but its root cause was not established. Repeated shutdown/hotplug
  validation remains necessary. The complete original failure is retained in
  [the historical evidence](VALIDATION-HISTORY.md).

As of the last observation during the scheduling investigation, the testing
cluster ran `bbfe2b2f`. This cleanup does not deploy or read a new cluster state.
