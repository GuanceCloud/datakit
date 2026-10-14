package exporter

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	eL7PayloadRecovery = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "l7_payload_recovery_total",
		Help: "Completed I/O payload recovery decisions; independent of network packet loss"}, []string{"result"})
	eL7PayloadBytes = prometheus.NewCounter(prometheus.CounterOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "l7_payload_bytes_recovered_total",
		Help: "Packet bytes used to complete already accounted application I/O"})
	eL7PayloadCache = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "l7_payload_cache_bytes", Help: "Bytes retained in the bounded L7 payload cache"})
	eL7PayloadNamespaces = prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "l7_payload_capture_namespaces", Help: "Network namespaces currently covered by L7 packet payload listeners"})

	ePtsVec = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "points_total",
			Help:      "The number of data points processed by the exporter",
		},
		[]string{"name", "category"},
	)

	eBPFMapEntriesVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "bpf_map_entries",
			Help:      "Current number of entries observed in an eBPF map",
		},
		[]string{"component", "map"},
	)

	eBPFMapMaxEntriesVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "bpf_map_max_entries",
			Help:      "Configured maximum number of entries for an eBPF map",
		},
		[]string{"component", "map"},
	)

	eBPFMapFillRatioVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "bpf_map_fill_ratio",
			Help:      "Observed fill ratio of an eBPF map",
		},
		[]string{"component", "map"},
	)

	eBPFMapCleanupVec = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "bpf_map_cleanup_total",
			Help:      "The number of eBPF map cleanup attempts",
		},
		[]string{"component", "map", "result"},
	)

	eBPFEventDropVec = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "bpf_events_dropped_total",
			Help:      "The number of dropped eBPF events observed in userspace",
		},
		[]string{"component", "event", "reason"},
	)

	eBPFMapObserveErrVec = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "bpf_map_observe_errors_total",
			Help:      "The number of errors while observing eBPF map state",
		},
		[]string{"component", "map", "operation"},
	)

	eAggEntriesVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "agg_entries",
			Help:      "Current number of entries held by an in-memory aggregation pool",
		},
		[]string{"component"},
	)

	eAggFlushPointsVec = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "agg_flush_points_total",
			Help:      "The number of points emitted by aggregation flushes",
		},
		[]string{"component", "result"},
	)

	eAggFlushDurationVec = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "agg_flush_duration_seconds",
			Help:      "Aggregation flush duration in seconds",
			Buckets:   prometheus.ExponentialBuckets(0.0005, 2, 16),
		},
		[]string{"component", "result"},
	)

	eCacheEntriesVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "cache_entries",
			Help:      "Current number of entries held by an in-memory cache or queue",
		},
		[]string{"component", "cache"},
	)

	eCacheBytesVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{Namespace: "dkebpf", Subsystem: "exporter", Name: "cache_bytes", Help: "Owned state or buffer bytes retained by a bounded cache or queue"},
		[]string{"component", "cache"},
	)

	eCacheEvictionsTotalVec = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "cache_evictions_total",
			Help:      "Total number of entries evicted from in-memory caches",
		},
		[]string{"component", "cache", "reason"},
	)

	eSenderQueueLen = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "sender_queue_length",
			Help:      "Current number of pending send tasks in the exporter queue",
		},
	)

	eSenderBatchPoints = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "sender_batch_points",
			Help:      "Number of points per exporter send batch",
			Buckets:   []float64{1, 4, 8, 16, 32, 64, 128, 256},
		},
	)

	eSenderBatchBytes = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "sender_batch_bytes",
			Help:      "Encoded bytes per exporter send batch",
			Buckets:   prometheus.ExponentialBuckets(256, 2, 12),
		},
	)

	eSenderRequestTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "sender_requests_total",
			Help:      "Total number of exporter send requests",
		},
		[]string{"result"},
	)

	eSenderDroppedPointsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "sender_dropped_points_total",
			Help:      "Total number of points discarded by the exporter",
		},
		[]string{"reason"},
	)

	eSenderRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "sender_request_duration_seconds",
			Help:      "Exporter send request duration in seconds",
			Buckets:   prometheus.ExponentialBuckets(0.001, 2, 16),
		},
		[]string{"result"},
	)

	eNetpathCandidateRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "netpath",
			Name:      "candidate_requests_total",
			Help:      "Total number of netpath candidate API requests",
		},
		[]string{"result"},
	)

	eNetpathCandidatesDroppedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "netpath",
			Name:      "candidates_dropped_total",
			Help:      "Total number of netpath candidates dropped by the eBPF reporter",
		},
		[]string{"reason"},
	)

	eNetpathPendingCandidates = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "netpath",
			Name:      "pending_candidates",
			Help:      "Current number of netpath candidates waiting for API delivery",
		},
	)

	ePerfLostTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "perf_lost_samples_total",
			Help:      "Total number of lost perf samples observed in userspace",
		},
		[]string{"component", "stream"},
	)

	threadCorrelationMisses = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "thread_correlation_misses_total", Help: "Trace lookups without retained incoming thread history",
	}, []string{"component"})
	fileReadBytes = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "file_read_bytes_total", Help: "Bytes read from collector metadata files; not block device I/O",
	}, []string{"component", "source"})
	fileReads = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "file_reads_total", Help: "Collector metadata file read attempts",
	}, []string{"component", "source"})
	fileReadErrors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "dkebpf", Subsystem: "exporter", Name: "file_read_errors_total", Help: "Failed or budget limited collector metadata reads",
	}, []string{"component", "source", "reason"})

	ePerfReadErrorsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "perf_read_errors_total",
			Help:      "Total number of perf reader errors observed in userspace",
		},
		[]string{"component", "stream"},
	)

	eTPacketStatsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "tpacket_stats_total",
			Help:      "Total number of packets, drops, and queue freezes reported by TPacket sockets",
		},
		[]string{"component", "type"},
	)

	//nolint:promlinter
	eNICGroupCountVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "nic_group_count",
			Help:      "Current number of logical NICs in each capture group",
		},
		[]string{"group", "virtual_nic"},
	)

	//nolint:promlinter
	eNICGroupRouteCountVec = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "nic_group_route_count",
			Help:      "Current number of active route bindings in each capture group",
		},
		[]string{"group", "virtual_nic"},
	)

	eAsyncQueueWaitDurationVec = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "async_queue_wait_duration_seconds",
			Help:      "Time spent waiting to enqueue async work in userspace",
			Buckets:   prometheus.ExponentialBuckets(0.00001, 2, 16),
		},
		[]string{"component"},
	)

	eAsyncProcessDurationVec = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "dkebpf",
			Subsystem: "exporter",
			Name:      "async_process_duration_seconds",
			Help:      "Time spent processing one async work item in userspace",
			Buckets:   prometheus.ExponentialBuckets(0.00001, 2, 18),
		},
		[]string{"component"},
	)
)

func ObserveBPFMap(component, mapName string, entries, maxEntries uint32) {
	eBPFMapEntriesVec.WithLabelValues(component, mapName).Set(float64(entries))
	eBPFMapMaxEntriesVec.WithLabelValues(component, mapName).Set(float64(maxEntries))

	fillRatio := 0.0
	if maxEntries > 0 {
		fillRatio = float64(entries) / float64(maxEntries)
	}
	eBPFMapFillRatioVec.WithLabelValues(component, mapName).Set(fillRatio)
}

func AddBPFMapCleanup(component, mapName, result string, n float64) {
	if n <= 0 {
		return
	}
	eBPFMapCleanupVec.WithLabelValues(component, mapName, result).Add(n)
}

func IncBPFEventDrop(component, event, reason string) {
	eBPFEventDropVec.WithLabelValues(component, event, reason).Inc()
}

func AddBPFEventDrop(component, event, reason string, n uint64) {
	if n > 0 {
		eBPFEventDropVec.WithLabelValues(component, event, reason).Add(float64(n))
	}
}

func IncBPFMapObserveError(component, mapName, operation string) {
	eBPFMapObserveErrVec.WithLabelValues(component, mapName, operation).Inc()
}

func ObserveAggEntries(component string, entries int) {
	eAggEntriesVec.WithLabelValues(component).Set(float64(entries))
}

func ObserveAggFlush(component string, points int, dur time.Duration, result string) {
	eAggFlushPointsVec.WithLabelValues(component, result).Add(float64(points))
	eAggFlushDurationVec.WithLabelValues(component, result).Observe(dur.Seconds())
}

func ObserveCacheEntries(component, cache string, entries int) {
	eCacheEntriesVec.WithLabelValues(component, cache).Set(float64(entries))
}

func AddCacheEvictions(component, cache, reason string, entries int) {
	if entries <= 0 {
		return
	}
	eCacheEvictionsTotalVec.WithLabelValues(component, cache, reason).Add(float64(entries))
}

func ObserveSenderQueue(entries int) {
	eSenderQueueLen.Set(float64(entries))
}

func ObserveSenderBatch(points int, bytes int) {
	eSenderBatchPoints.Observe(float64(points))
	eSenderBatchBytes.Observe(float64(bytes))
}

func ObserveSenderRequest(result string, dur time.Duration) {
	eSenderRequestTotal.WithLabelValues(result).Inc()
	eSenderRequestDuration.WithLabelValues(result).Observe(dur.Seconds())
}

func AddSenderDropped(reason string, points int) {
	if points <= 0 {
		return
	}
	eSenderDroppedPointsTotal.WithLabelValues(reason).Add(float64(points))
}

func ObserveNetpathCandidateRequest(result string) {
	eNetpathCandidateRequestsTotal.WithLabelValues(result).Inc()
}

func AddNetpathCandidatesDropped(reason string, candidates int) {
	if candidates <= 0 {
		return
	}
	eNetpathCandidatesDroppedTotal.WithLabelValues(reason).Add(float64(candidates))
}

func ObserveNetpathPendingCandidates(candidates int) {
	eNetpathPendingCandidates.Set(float64(candidates))
}

func AddPerfLost(component, stream string, count uint64) {
	ePerfLostTotal.WithLabelValues(component, stream).Add(float64(count))
}

func IncPerfReadError(component, stream string) {
	ePerfReadErrorsTotal.WithLabelValues(component, stream).Inc()
}

func AddTPacketStats(component string, packets, drops, freezes uint64) {
	if packets > 0 {
		eTPacketStatsTotal.WithLabelValues(component, "packets").Add(float64(packets))
	}
	if drops > 0 {
		eTPacketStatsTotal.WithLabelValues(component, "drops").Add(float64(drops))
	}
	if freezes > 0 {
		eTPacketStatsTotal.WithLabelValues(component, "queue_freezes").Add(float64(freezes))
	}
}

func ObserveNICGroupCount(group string, virtualNIC bool, count int) {
	eNICGroupCountVec.WithLabelValues(group, strconv.FormatBool(virtualNIC)).Set(float64(count))
}

func ObserveNICGroupRouteCount(group string, virtualNIC bool, count int) {
	eNICGroupRouteCountVec.WithLabelValues(group, strconv.FormatBool(virtualNIC)).Set(float64(count))
}

func ObserveAsyncQueueWait(component string, dur time.Duration) {
	eAsyncQueueWaitDurationVec.WithLabelValues(component).Observe(dur.Seconds())
}

func ObserveAsyncProcess(component string, dur time.Duration) {
	eAsyncProcessDurationVec.WithLabelValues(component).Observe(dur.Seconds())
}

var eSenderQueueBytes = prometheus.NewGauge(prometheus.GaugeOpts{Namespace: "dkebpf", Subsystem: "exporter", Name: "sender_queue_bytes", Help: "Encoded bytes retained in queued and in-flight tasks"})
var eDeliveryPoints = prometheus.NewCounterVec(prometheus.CounterOpts{Namespace: "dkebpf", Subsystem: "exporter", Name: "delivery_points_total", Help: "Points by input and delivery stage"}, []string{"input", "stage"})

func ObserveSenderQueueBytes(n int) { eSenderQueueBytes.Set(float64(n)) }
func ObserveDelivery(input, stage string, points int) {
	eDeliveryPoints.WithLabelValues(input, stage).Add(float64(points))
}

func AddL7PayloadRecovery(result string, bytes int) {
	eL7PayloadRecovery.WithLabelValues(result).Inc()
	if bytes > 0 {
		eL7PayloadBytes.Add(float64(bytes))
	}
}
func ObserveL7PayloadCache(bytes int)      { eL7PayloadCache.Set(float64(bytes)) }
func ObserveL7PayloadNamespaces(count int) { eL7PayloadNamespaces.Set(float64(count)) }

func ObserveCacheBytes(component, cache string, bytes int64) {
	eCacheBytesVec.WithLabelValues(component, cache).Set(float64(bytes))
}

// Source and reason must be fixed collector classes, never file paths or PIDs.
func ObserveFileRead(component, source string, bytes int64, reason string) {
	fileReads.WithLabelValues(component, source).Inc()
	if bytes > 0 {
		fileReadBytes.WithLabelValues(component, source).Add(float64(bytes))
	}
	if reason != "" {
		fileReadErrors.WithLabelValues(component, source, reason).Inc()
	}
}

func AddThreadCorrelationMisses(component string, count uint64) {
	if count > 0 {
		threadCorrelationMisses.WithLabelValues(component).Add(float64(count))
	}
}
