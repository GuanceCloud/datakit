# Kubernetes raw profile snapshots (issue #3389)

This follows up [#3220](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/issues/3220)
and replaces the Kubernetes delta-processing path introduced there and refined
in #3365. Discovery, scheduled and kubelet-triggered captures, identity tags,
cooldown, cancellation, and bounded concurrency remain. Static Go pulls and SDK
uploads retain their existing behavior.

## Allocation model

Kubernetes capture keeps the original pprof attachment. A 64 KiB buffered wire
reader checks gzip integrity, Protobuf framing, packed variable-length integers, and decoded
length without allocating Sample/Location/Function graphs or retaining the
complete decoded file. Full symbol and reference validation is performed by the
central parser. Decoded length is bounded by min(body limit, 16 MiB); response
and multipart sizes are also bounded by the body limit (default 32 MiB).

There is no previous-profile baseline, delta merge, or gzip re-encoding. The
first capture and captures after Pod replacement are uploaded immediately.
Heap alloc counters remain cumulative; `inuse` counters describe the current
snapshot. Mutex/block files also contain cumulative snapshots.

The internal queue envelope carries a source header. It survives disk queue
reopening, suppresses upload-side metric extraction even with generate_metrics
set to true, and is removed before forwarding. External HTTP requests cannot
set this internal marker. Collector self-monitoring remains enabled.

The shared transport, multipart, queue Protobuf, upload, and informer buffers
still allocate memory. Byte limits are not a DataKit RSS limit. Collection
concurrency defaults to 1; start deployment with upload_workers=1 as well.

## Configuration migration

Remove max_profile_fields and kubernetes_delta_cache_mb. Positive values are
accepted with deprecation warnings and ignored; negative values are rejected.
Remove emergency_duration and cpu_emergency_*/mem_emergency_* options. Nonzero
removed options fail configuration with an explicit migration message. Use
ordinary thresholds and profile_duration. Migrate dashboards relying on
Kubernetes-derived profiling_metrics; resource triggers use kubelet data.

## Customer replay and measured memory

The original captures are attached to #3389, not committed to the repository:

| Input | Compressed bytes | Decoded bytes |
| --- | ---: | ---: |
| insert | 2325203 | 6353134 |
| select | 2455128 | 8464309 |

On the unmodified dev baseline 7b753c4fa3, the insert replay is rejected by the
64 MiB object estimate; select is rejected by the 8 MiB decoded cap. These are
protective rejections, not measured OOMs. Estimated 212/267 MiB object costs
must not be compared as RSS measurements against the numbers below.

Linux/amd64, Go 1.26.10, `GOMEMLIMIT=512MiB`. Each case runs in a separate process,
three repetitions of five measured iterations. Allocation/count/time use the
median; RSS is the maximum observed across repetitions. A wave contains the
specified number of simultaneous captures, followed by serialized uploads.

| Input | Captures/wave | Allocated bytes/wave | Allocations/wave | ms/wave | Process max RSS (KiB) |
| --- | ---: | ---: | ---: | ---: | ---: |
| insert | 1 | 34292523 | 2511 | 57.26 | 93632 |
| insert | 2 | 68569664 | 4998 | 65.55 | 101560 |
| select | 1 | 35475523 | 6106 | 67.05 | 97368 |
| select | 2 | 70939240 | 12169 | 77.83 | 109348 |

The benchmark includes real local HTTP download, streaming validation,
production multipart/queue encoding, actual disk queue read/write, production
upload handling and metadata rewriting, a real HTTP receiver, and attachment
SHA-256 verification. RSS includes process startup, fixtures, benchmark warmup,
and both local HTTP servers. It excludes other DataKit collectors and cloud
network latency, and is neither an incremental live-heap measurement nor a
production memory guarantee. A separate replay closes/reopens the queue before
each upload and repeats three captures per file.

## Real test Dataway verification

After the queue was reopened, the forwarding receiver verified both attachments
byte-for-byte against the originals. The test DataWay accepted both uploads.
Local `pprofparser` replay verified the summaries and `inuse` flame graphs.
See [#3389](https://gitlab.jiagouyun.com/cloudcare-tools/datakit/-/issues/3389) for the test results.

Deploy the companion `pprofparser` raw mutex/block and mixed-history snapshot
support before enabling those files in the new collector.

## Reproduction

```sh
go test -mod=vendor -c -o /tmp/datakit-profile-3389.test ./internal/plugins/inputs/profile
DATAKIT_PROFILE_REPLAY_FILE=/path/to/heap.pb.gz /tmp/datakit-profile-3389.test -test.run '^TestKubernetesSnapshotLocalHeapReplay$' -test.v
GOMEMLIMIT=512MiB DATAKIT_PROFILE_REPLAY_FILE=/path/to/heap.pb.gz /usr/bin/time -f 'max_rss_kib=%M' /tmp/datakit-profile-3389.test -test.run '^$' -test.bench '^BenchmarkKubernetesSnapshotUpload/workers_1$' -test.benchmem -test.benchtime=5x
```

TestKubernetesSnapshotTestDatawayUpload is opt-in: it additionally requires
DATAKIT_PROFILE_TEST_DATAWAY pointing to an explicitly authorized test workspace
upload URL. Do not print credentials or put them into tracked files.
