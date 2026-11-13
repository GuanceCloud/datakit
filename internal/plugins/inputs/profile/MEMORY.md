# Profile parsing budgets and memory (issue #3365)

Kubernetes discovery keeps bounded Protobuf baseline buffers instead of idle
parsed profiles. A collection parses its current and previous snapshots, then
uses the consuming merge to reuse their sample/value/label storage. Surviving
stack references are repacked so a small delta cannot retain discarded slots in
the decoder's shared array. Static Go pull retains a parsed next baseline and
continues to use the copying merge. The dependency patch and ownership contract
are documented in `vendor/github.com/google/pprof/profile/DATAKIT_PATCH.md`.

Already parsed Go profiles provide the existing `metrics.json` attachment when
metrics are enabled. It survives the disk queue and avoids upload-side reparsing.
External uploads and old queued data retain their fallback. Metric extraction is
limited to two tasks per input, separately from network upload workers. Internal
multipart bodies go directly to queue encoding rather than through an HTTP
request and `ReadAll`; external HTTP bodies retain their size limit.

## Independent controls

| Control | Default or fixed limit | Scope |
| --- | --- | --- |
| HTTP body | `body_size_limit_mb`, default 32 MiB | Downloaded response |
| Decoded Protobuf | Smaller of body limit and 8 MiB | Each Kubernetes response |
| Wire complexity | `max_profile_fields`, default 1000000 | Each discovery rule |
| Pre-parse allocation estimate | Fixed 64 MiB | Each decoded profile |
| Post-parse working estimate | Fixed 64 MiB | Each profile before delta merging |
| Baseline bytes | `kubernetes_delta_cache_mb`, default 32 MiB | Shared by rules in one input |
| Collections | Global and rule concurrency, both default 2 | In-flight Kubernetes collections |

Omitted or zero `max_profile_fields` selects 1000000, never unlimited parsing.
Positive values through 8388608 are accepted; larger or negative values fail
configuration validation. Complexity cannot exceed decoded bytes with the
current accounting, so values above that hard bound are not useful.
The budget counts nested wire fields and packed numeric payload bytes, not
samples. Numeric allocation estimates count actual varints, including both
packed and unpacked representations. Invalid packed values are rejected.

The preflight runs before `ParseUncompressed` and allocates no profile object
graph. Its conservative 64-bit weights include object headers, root slice growth,
decoder indexes, sparse ID lookup maps, label buckets, and numeric-unit padding:

| Component | Estimated bytes |
| --- | ---: |
| Base state | 1024 |
| Sample | 192 |
| Location or Function | 256 |
| Mapping | 320 |
| ValueType | 64 |
| String-table entry | 64 plus payload bytes |
| Location line | 48 |
| Label record | 1024 |
| Sample value | 16 |
| Sample location reference | 24 |
| Comment reference | 48 |

Decoded input bytes are also charged. Update these weights when changing the
vendored decoder. They estimate resource size, not total allocation traffic or a
hard reservation. Slice growth, garbage collection, merge maps, compression and
queue buffers can cause additional transient memory.

The post-parse check charges shared Function/Location/Mapping metadata once.
Symbol string payloads are covered by decoded bytes, including filenames shared
between different functions. Sample arrays and labels are charged per use;
labels are copied into merge keys and can amplify a small shared string table.
Do not remove the label amplification check when fixing shared-symbol accounting.

Neither estimate is an RSS cap. Two snapshots and their delta workspace overlap;
concurrent collections, baseline buffers, uploads, informer state, and other
collectors add to process memory. Increasing a rule's wire budget does not raise
any size, allocation, cache, or concurrency limit. Static pull and external
uploads remain outside these Kubernetes parse controls.

## Customer evidence and regression coverage

Customer replay evidence is tracked in issue #3365. Regression tests use
anonymized fixtures. Only the select capture was supplied locally; the insert
and storage captures have not been independently replayed.

The local replay uses the supplied snapshot, then constructs two later
snapshots: unchanged counters and new allocations at every site. It verifies
baseline-only first collection, compaction of unchanged freed allocations,
correct allocation deltas, and precomputed metrics. These later snapshots are
synthetic, not captures of customer activity. Samples with zero `inuse_objects`
must not be discarded before subtraction: they can still carry new allocation
counters. One capture does not establish a rate of complexity growth with uptime.

`profile_budget_test.go` constructs anonymized profiles with shared long symbols
and distinct stacks. It covers rule propagation and collection above the default
budget without committing customer data. Other regressions cover both 1000000
and 2000000 exact boundaries, invalid configuration, gzip expansion, malformed
packed data, pre-parse object/label amplification, and post-parse label expansion.
Existing tests retain cache eviction, cancellation, static baseline ownership,
location remapping, and persistent metric attachment coverage.

```sh
go test -mod=vendor ./internal/plugins/inputs/profile/... ./internal/plugins/inputs/pyroscope -count=1
go test -race -p 4 -mod=vendor ./internal/plugins/inputs/profile/... -count=1
DATAKIT_PROFILE_REPLAY_FILE=/path/to/heap.pb.gz go test -mod=vendor ./internal/plugins/inputs/profile -run '^TestKubernetesProfileLocalHeapReplay$' -count=1 -v
```

The optional replay requires the standard four-value Go heap layout. Captures
stay local and are not copied into the repository or uploaded to GitLab.
Accepted parse DEBUG logs give the full consumed budget and allocation estimate.
Early preflight rejection logs describe only the portion scanned before stopping; their values
must not be treated as the full profile's cost.

## Memory measurements

The original comparison benchmark uses two 20000-sample snapshots with numeric
labels, disjoint sample sets, and no stacks. It covers parsing both snapshots,
delta merging, gzip serialization, and summary extraction. Its reference already
includes the lazy-map dependency patch. A Linux/amd64 Go 1.26.10 run with
`GOMEMLIMIT=512MiB` and 10 iterations measured:

| Path | Allocated bytes/op | Allocations/op | Time/op | Process max RSS |
| --- | ---: | ---: | ---: | ---: |
| Copying merge and summary reparse | 95125640 | 1040474 | 57.9 ms | 153200 KiB |
| Consuming merge and precomputed summary | 43510571 | 520383 | 33.4 ms | 121516 KiB |

```sh
go test -mod=vendor ./internal/plugins/inputs/profile -run '^$' -bench '^BenchmarkProfileDeltaMemory$' -benchmem -benchtime=10x
```

`BenchmarkKubernetesHeapCollection` exercises the bounded collector with a mocked
HTTP transport: gzip download/decode, preflight, current and cached-baseline
parsing, consuming delta merge, gzip output, and metrics. Every site gains one
allocation according to its `bytes` label; inuse counters stay unchanged.
It excludes real network latency, disk queue, upload, and the rest of DataKit.
Each iteration processes one collection wave, containing one or two simultaneous
collections; bytes/op for two workers are the sum of both collections.

The default synthetic input has 35000 samples and 24 references per stack,
consumes 1400239 units, and estimates 66588319 bytes (63.5 MiB), close to the
64 MiB guard. The customer-shaped run uses the local select capture and a
synthetic later snapshot. Separate test processes, three iterations, same Go
version and `GOMEMLIMIT`, measured:

| Input | Simultaneous collections | Allocated bytes/wave | Wall time/wave | Process max RSS |
| --- | ---: | ---: | ---: | ---: |
| Near-limit synthetic | 1 | 132976328 | 92.6 ms | 178628 KiB |
| Near-limit synthetic | 2 | 265938077 | 118.9 ms | 299572 KiB |
| Select capture + synthetic next | 1 | 97856922 | 111.3 ms | 143864 KiB |
| Select capture + synthetic next | 2 | 195698706 | 125.1 ms | 225584 KiB |

Allocation and time values are from the final run. RSS is the largest observed
across local reruns; it includes fixture preparation and test startup and varies
with garbage collection scheduling. These are local calibration
measurements, not production RSS promises or worst-case bounds. Older 1000000 /
1200000 stress results without the new resource guard are not representative of
the current accepted-input policy.

```sh
go test -mod=vendor -c -o /tmp/datakit-profile-budget.test ./internal/plugins/inputs/profile
GOMEMLIMIT=512MiB /usr/bin/time -f 'max_rss_kib=%M' /tmp/datakit-profile-budget.test -test.run '^$' -test.bench '^BenchmarkKubernetesHeapCollection/one$' -test.benchmem -test.benchtime=3x
GOMEMLIMIT=512MiB /usr/bin/time -f 'max_rss_kib=%M' /tmp/datakit-profile-budget.test -test.run '^$' -test.bench '^BenchmarkKubernetesHeapCollection/two$' -test.benchmem -test.benchtime=3x
```

Set `DATAKIT_PROFILE_REPLAY_FILE` for the optional local-capture benchmark. Initial
customer canaries should use global and rule collection concurrency 1, retain the
32 MiB baseline cache, and verify at least two collection rounds and actual
uploads. Before broader rollout, obtain real time-separated captures, replay
insert/storage, and measure container memory headroom, CPU, duration, cache
churn, and upload backlog. Application restart or baseline eviction requires a
new baseline. These deployment checks remain separate from local regression
success.
