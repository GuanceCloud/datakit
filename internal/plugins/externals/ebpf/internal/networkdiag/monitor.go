// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package networkdiag retains bounded, structured network evidence without
// creating another connection table or depending on the debug HTTP endpoint.
package networkdiag

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/networkmetrics"
)

const (
	EventSource               = "ebpf_network_event"
	MetricSource              = "ebpf_network"
	InputName                 = "ebpf-network-diagnostics"
	ConnectionIssue           = "tcp_connection_issue"
	DefaultGroups             = 4096
	DefaultLogBytesPerMinute  = 512 << 10
	DefaultLogPointsPerMinute = 240
	stateBudget               = 16 << 20
	queueBudget               = 8 << 20
	maxQueueBatches           = 2048
	maxCounters               = 16384
	maxSamples                = 3
	maxSampleBytes            = 1536
	maxLogBytes               = 16 << 10
	reportInterval            = time.Minute
	retention                 = 30 * time.Minute
)

type Config struct {
	FullMetrics        bool
	Enabled            bool
	MaxGroups          int
	LogBytesPerMinute  int
	LogPointsPerMinute int
}

func DefaultConfig() Config {
	return Config{Enabled: true, MaxGroups: DefaultGroups, LogBytesPerMinute: DefaultLogBytesPerMinute, LogPointsPerMinute: DefaultLogPointsPerMinute}
}

// Endpoint/process identifiers are fields in logs, not metric labels. Role must
// come from a connect/accept observation; unknown remains an explicit group.
type Entity struct {
	K8sPodName      string `json:"k8s_pod_name,omitempty"`
	K8sNamespace    string `json:"k8s_namespace,omitempty"`
	K8sWorkloadName string `json:"k8s_workload_name,omitempty"`
	ConnectionID    string `json:"connection_id,omitempty"`
	Interface       string `json:"interface,omitempty"`
	Scope           string `json:"scope"`
	NetNS           string `json:"netns,omitempty"`
	PID             uint32 `json:"pid,omitempty"`
	Process         string `json:"process_name,omitempty"`
	Service         string `json:"service,omitempty"`
	Protocol        string `json:"protocol,omitempty"`
	Role            string `json:"role,omitempty"`
	RoleSource      string `json:"role_source,omitempty"`
	LocalIP         string `json:"local_ip,omitempty"`
	RemoteIP        string `json:"remote_ip,omitempty"`
	ServicePort     uint32 `json:"service_port,omitempty"`
}

type Sample struct {
	Phase                      string `json:"phase,omitempty"`
	Reason                     string `json:"reason,omitempty"`
	AcceptQueue                uint32 `json:"accept_queue,omitempty"`
	AcceptQueueLimit           uint32 `json:"accept_queue_limit,omitempty"`
	ID                         string `json:"connection_id,omitempty"`
	AtNS                       int64  `json:"at_ns"`
	Local                      string `json:"local,omitempty"`
	Remote                     string `json:"remote,omitempty"`
	NATDestination             string `json:"nat_destination,omitempty"`
	Stage                      string `json:"stage"`
	State                      string `json:"state,omitempty"`
	Errno                      int32  `json:"errno,omitempty"`
	LastActor                  uint32 `json:"last_actor_pid,omitempty"`
	AgeMS                      uint64 `json:"age_ms,omitempty"`
	ConnectMS                  uint64 `json:"connect_duration_ms,omitempty"`
	SRTTUS                     uint32 `json:"srtt_snapshot_us,omitempty"`
	RTTVarUS                   uint32 `json:"srtt_var_snapshot_us,omitempty"`
	SampleAtNS                 int64  `json:"snapshot_at_ns,omitempty"`
	ACKProgressAtNS            int64  `json:"ack_progress_observed_at_ns,omitempty"`
	UnackedBytes               uint32 `json:"unacked_bytes"`
	UnsentBytes                uint32 `json:"unsent_bytes"`
	UnreadBytes                uint32 `json:"unread_bytes"`
	SendWindow                 uint32 `json:"send_window_bytes"`
	FaultValuesAvailable       bool   `json:"fault_values_available"`
	QueueValuesAvailable       bool   `json:"queue_values_available"`
	RetransmitsSinceObserved   uint64 `json:"retransmits_since_observed,omitempty"`
	RetransmitCounterAvailable bool   `json:"tcp_retransmit_counter_available"`
	SocketErrno                int32  `json:"socket_errno,omitempty"`
	SocketErrorAtNS            int64  `json:"socket_error_observed_at_ns,omitempty"`
	RTOFires                   uint32 `json:"rto_timer_fires,omitempty"`
	Probe0Calls                uint32 `json:"probe0_calls,omitempty"`
	ReceivedResets             uint32 `json:"received_resets,omitempty"`
	ActiveResetCalls           uint32 `json:"active_reset_calls,omitempty"`
	LifecycleIncomplete        bool   `json:"lifecycle_incomplete"`
	Final                      bool   `json:"final"`
	Detail                     string `json:"detail,omitempty"`
}

type Observation struct {
	Entity  Entity
	Type    string
	Level   string
	Count   uint64
	Sample  Sample
	Partial bool
}

type groupKey struct {
	Entity Entity
	Type   string
}

// Enrichment can arrive after an issue starts. Its identity remains the socket
// generation, while the retained entity can acquire process/role metadata.
func (key groupKey) lookupKey() groupKey {
	if key.Type == ConnectionIssue {
		key.Entity = Entity{ConnectionID: key.Entity.ConnectionID}
	}
	return key
}

type problemGroup struct {
	Key                            groupKey
	First, Last, LastReported      time.Time
	Total, Reported, RejectedTotal uint64
	Updates                        uint64
	Level                          string
	Partial                        bool
	Samples                        [maxSamples]Sample
	ClueSinceNS                    [maxSamples]int64
	LogWindowStart                 time.Time
	LogWindowCount                 uint64
	LogReady                       bool
	SampleCount                    int
	Bytes                          int
	Recoverable                    bool
	GoodWindows                    int
	GoodAt                         time.Time
	QuietAt                        time.Time
}

type counterKey struct{ NS, Interface, Name string }
type counterState struct {
	Value uint64
	Delta uint64
	At    time.Time
}
type batch struct {
	Category point.Category
	Payload  []byte
	Points   int
	At       time.Time
}

type Monitor struct {
	mu                                            sync.Mutex
	config                                        Config
	tags                                          map[string]string
	session                                       string
	groups                                        map[groupKey]*list.Element
	order                                         *list.List
	stateBytes                                    int
	totals                                        map[string]uint64
	counters                                      map[counterKey]counterState
	health                                        map[string]int64
	capabilities                                  map[string]bool
	tokens, pointTokens                           float64
	tokenAt                                       time.Time
	lastMetric                                    time.Time
	nextID                                        uint64
	queue                                         []batch
	queueBytes                                    int
	droppedGroups, omittedSamples, limitedLogs    uint64
	droppedBatches, droppedPoints, rejectedPoints uint64
	notify                                        chan struct{}
	stop                                          chan struct{}
	done                                          chan struct{}
	stopping                                      bool
	closeOnce                                     sync.Once
	post                                          func(context.Context, batch) error
	sendCtx                                       context.Context
	sendCancel                                    context.CancelFunc
}

func New(config Config, tags map[string]string) *Monitor {
	if config.MaxGroups <= 0 {
		config.MaxGroups = DefaultGroups
	}
	config.MaxGroups = min(config.MaxGroups, DefaultGroups)
	if config.LogBytesPerMinute <= 0 {
		config.LogBytesPerMinute = DefaultLogBytesPerMinute
	}
	config.LogBytesPerMinute = max(4096, min(config.LogBytesPerMinute, 1<<20))
	if config.LogPointsPerMinute <= 0 {
		config.LogPointsPerMinute = DefaultLogPointsPerMinute
	}
	config.LogPointsPerMinute = min(config.LogPointsPerMinute, DefaultGroups)
	m := &Monitor{config: config, tags: map[string]string{}, groups: map[groupKey]*list.Element{},
		order: list.New(), totals: map[string]uint64{}, counters: map[counterKey]counterState{},
		health: map[string]int64{}, capabilities: map[string]bool{},
		tokens: float64(config.LogBytesPerMinute * 4), pointTokens: float64(config.LogPointsPerMinute * 4), tokenAt: time.Now(),
		notify: make(chan struct{}, 1), stop: make(chan struct{}), done: make(chan struct{})}
	for k, v := range tags {
		m.tags[k] = v
	}
	var session [12]byte
	if _, err := rand.Read(session[:]); err != nil {
		m.session = strconv.FormatInt(time.Now().UnixNano(), 16)
	} else {
		m.session = hex.EncodeToString(session[:])
	}
	return m
}

func trim(s string, limit int) string {
	if len(s) > limit {
		s = s[:limit]
		for len(s) > 0 && !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	// Own the bounded string: a short slice must not retain a large source buffer.
	return strings.Clone(strings.ToValidUTF8(s, "?"))
}
func normalizeEntity(e Entity) Entity {
	e.K8sPodName, e.K8sNamespace, e.K8sWorkloadName = trim(e.K8sPodName, 256), trim(e.K8sNamespace, 64), trim(e.K8sWorkloadName, 256)
	e.ConnectionID = trim(e.ConnectionID, 64)
	e.Interface = trim(e.Interface, 16)
	e.Scope = trim(e.Scope, 24)
	e.NetNS = trim(e.NetNS, 32)
	e.Process = trim(e.Process, 64)
	e.Service = trim(e.Service, 64)
	e.Protocol = trim(e.Protocol, 8)
	e.Role = trim(e.Role, 16)
	e.RoleSource = trim(e.RoleSource, 24)
	e.LocalIP = trim(e.LocalIP, 64)
	e.RemoteIP = trim(e.RemoteIP, 64)
	return e
}
func sampleBytes(s Sample) int {
	return int(unsafe.Sizeof(s)) + len(s.ID) + len(s.Local) + len(s.Remote) + len(s.NATDestination) + len(s.Stage) + len(s.State) + len(s.Detail) + len(s.Phase) + len(s.Reason)
}
func entityBytes(e Entity) int {
	return len(e.ConnectionID) + len(e.Interface) + len(e.Scope) + len(e.NetNS) + len(e.Process) + len(e.Service) + len(e.Protocol) + len(e.Role) + len(e.RoleSource) + len(e.LocalIP) + len(e.RemoteIP) + len(e.K8sPodName) + len(e.K8sNamespace) + len(e.K8sWorkloadName)
}
func normalizeSample(s Sample) Sample {
	s.Phase, s.Reason = trim(s.Phase, 16), trim(s.Reason, 32)
	s.ID = trim(s.ID, 64)
	s.Local = trim(s.Local, 96)
	s.Remote = trim(s.Remote, 96)
	s.NATDestination = trim(s.NATDestination, 96)
	s.Stage = trim(s.Stage, 24)
	s.State = trim(s.State, 24)
	s.Detail = trim(s.Detail, 256)
	return s
}

func validType(name string) bool {
	switch name {
	case ConnectionIssue, "connect_refused", "connect_timeout", "connect_unreachable", "connect_resource", "connect_permission", "connect_failed", "connect_pending", "connect_slow", "connect_canceled", "connect_unknown",
		"io_refused", "io_timeout", "io_unreachable", "io_resource", "io_permission", "io_message_size", "io_reset", "io_other",
		"tcp_socket_error", "listener_queue_full", "tcp_retransmit", "tcp_rto", "tcp_zero_window_probe", "tcp_received_reset", "tcp_active_reset", "tcp_ack_stall", "tcp_receive_backlog", "tcp_srtt_elevated", "tcp_close_wait",
		"listener_overflow", "listener_drop", "tcp_receive_drop", "tcp_memory_abort", "udp_receive_error", "udp_receive_buffer", "udp_send_buffer", "udp_no_port", "ip_discard", "interface_error", "icmp_unreachable", "icmp_time_exceeded", "icmp_packet_too_big",
		"dns_no_response", "dns_error_response", "dns_slow", "capture_loss", "capture_unavailable", "map_pressure", "output_backlog":
		return true
	}
	return false
}

// Observe performs no I/O and never waits for the sender. Totals are retained
// even when a high-cardinality incident cannot enter the bounded group table.
func (m *Monitor) Enabled() bool { return m != nil && m.config.Enabled }

func (m *Monitor) Observe(o Observation) {
	if m == nil || !m.config.Enabled || o.Count == 0 || !validType(o.Type) {
		return
	}
	now := time.Unix(0, o.Sample.AtNS)
	if o.Sample.AtNS == 0 {
		now = time.Now()
		o.Sample.AtNS = now.UnixNano()
	}
	if o.Type == ConnectionIssue {
		if o.Entity.Scope != "connection" || o.Entity.Protocol != "tcp" || o.Sample.ID == "" {
			return
		}
		o.Entity.ConnectionID = o.Sample.ID
	}
	o.Entity = normalizeEntity(o.Entity)
	o.Sample = normalizeSample(o.Sample)
	if o.Level != "warn" {
		o.Level = "info"
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return
	}
	if o.Type != ConnectionIssue {
		m.totals[o.Type] += o.Count
	}
	if o.Level != "warn" && countOnlyClue(o.Type) {
		return
	}
	key := groupKey{o.Entity, o.Type}
	el := m.groups[key.lookupKey()]
	if el == nil {
		bytes := int(unsafe.Sizeof(problemGroup{})) + entityBytes(o.Entity) + len(o.Type) + 128
		if len(m.groups) >= m.config.MaxGroups || bytes > stateBudget-m.stateBytes {
			m.droppedGroups++
			return
		}
		g := &problemGroup{Key: key, First: now, Last: now, Level: o.Level, Bytes: bytes,
			Recoverable: strings.HasPrefix(o.Type, "connect_") && o.Type != "connect_pending" && o.Type != "connect_slow" && o.Type != "connect_canceled" && o.Type != "connect_unknown"}
		if o.Type == ConnectionIssue && o.Sample.Phase != "started" {
			g.Partial = true
		}
		el = m.order.PushBack(g)
		m.groups[key.lookupKey()] = el
		m.stateBytes += bytes
	}
	g := el.Value.(*problemGroup)
	if o.Type == ConnectionIssue {
		// Keep first-observed ownership after exit or PID/IP reuse. Metadata
		// enrichment cannot change the owner of an existing socket timeline.
		if g.Key.Entity.K8sPodName != "" {
			o.Entity.K8sPodName, o.Entity.K8sNamespace, o.Entity.K8sWorkloadName = g.Key.Entity.K8sPodName, g.Key.Entity.K8sNamespace, g.Key.Entity.K8sWorkloadName
		}
		if o.Entity.Process == "" {
			o.Entity.Process = g.Key.Entity.Process
		}
		if o.Entity.Service == "" {
			o.Entity.Service = g.Key.Entity.Service
		}
		if o.Entity.Role == "unknown" && g.Key.Entity.Role != "" && g.Key.Entity.Role != "unknown" {
			o.Entity.Role, o.Entity.RoleSource = g.Key.Entity.Role, g.Key.Entity.RoleSource
		}
		delta := entityBytes(o.Entity) - entityBytes(g.Key.Entity)
		if delta <= stateBudget-m.stateBytes {
			g.Key.Entity = o.Entity
			g.Bytes += delta
			m.stateBytes += delta
		} else {
			g.Partial = true
		}
	}
	g.Total += o.Count
	g.Updates++
	g.Last = now
	g.GoodWindows = 0
	g.GoodAt = time.Time{}
	if o.Level == "warn" {
		g.Level = o.Level
	}
	if g.Level == "warn" || g.logInterval() == reportInterval {
		g.LogReady = true
	}
	g.Partial = g.Partial || o.Partial || o.Sample.LifecycleIncomplete
	if o.Type == ConnectionIssue {
		if complete, known := m.health["connection_evidence_complete"]; known && complete == 0 {
			g.Partial = true
		}
	}
	size := sampleBytes(o.Sample)
	if size > maxSampleBytes {
		m.omittedSamples++
		return
	}
	// First and worst samples stay; the last slot rotates through distinct
	// generations instead of storing every repeated error on one socket.
	index := g.SampleCount
	for i := 0; i < g.SampleCount; i++ {
		if g.Samples[i].ID != "" && g.Samples[i].ID == o.Sample.ID {
			index = i
			break
		}
	}
	if o.Type == ConnectionIssue && g.SampleCount > 0 {
		index = 1
		if o.Sample.Phase == "closed" {
			index = min(g.SampleCount, maxSamples-1)
		}
	}
	if index >= maxSamples {
		index = 2
		if o.Sample.AgeMS > g.Samples[1].AgeMS || o.Sample.RTOFires > g.Samples[1].RTOFires {
			index = 1
		}
		m.omittedSamples++
	}
	old := 0
	if index < g.SampleCount {
		old = sampleBytes(g.Samples[index])
	}
	if size-old > stateBudget-m.stateBytes {
		m.omittedSamples++
		return
	}
	g.qualifyLog(o, now, index)
	g.Samples[index] = o.Sample
	g.Bytes += size - old
	m.stateBytes += size - old
	if index >= g.SampleCount {
		g.SampleCount++
	}
}

// ConfirmSuccess contributes to recovery only for the exact same observed
// process/service/namespace. No traffic and missing evidence are not recovery.
func (m *Monitor) ConfirmSuccess(e Entity, at time.Time, complete bool) {
	if m == nil || !m.config.Enabled {
		return
	}
	e = normalizeEntity(e)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.totals["connect_success"]++
	if !complete || (m.health["connection_evidence_complete"] == 0 && len(m.health) > 0) {
		return
	}
	for typ := range m.totals {
		if !strings.HasPrefix(typ, "connect_") {
			continue
		}
		if el := m.groups[groupKey{e, typ}]; el != nil {
			g := el.Value.(*problemGroup)
			if g.Recoverable && at.After(g.Last) {
				g.GoodAt = at
			}
		}
	}
}
func (m *Monitor) Count(name string, n uint64) {
	if m == nil || !m.config.Enabled || n == 0 {
		return
	}
	switch name {
	case "connect_canceled", "connect_unknown", "dns_answer", "dns_query_unknown":
	default:
		return
	}
	m.mu.Lock()
	m.totals[name] += n
	m.mu.Unlock()
}

// Counter timestamps and resets are handled per source. The initial namespace
// value is a baseline, never a burst of historical errors attributed to now.
func (m *Monitor) Counter(ns, name string, value uint64, at time.Time) uint64 {
	if m == nil || !m.config.Enabled {
		return 0
	}
	return m.counter(ns, "", name, value, at)
}

func (m *Monitor) InterfaceCounter(ns, iface, name string, value uint64, at time.Time) uint64 {
	return m.counter(ns, iface, name, value, at)
}

func (m *Monitor) counter(ns, iface, name string, value uint64, at time.Time) uint64 {
	if m == nil || !m.config.Enabled {
		return 0
	}
	ns = trim(ns, 32)
	iface = trim(iface, 16)
	name = trim(name, 64)
	m.mu.Lock()
	defer m.mu.Unlock()
	key := counterKey{ns, iface, name}
	old, exists := m.counters[key]
	if !exists && len(m.counters) >= maxCounters {
		m.health["namespace_counter_limit_total"]++
		return 0
	}
	if exists && !at.After(old.At) {
		return 0
	}
	delta := uint64(0)
	if exists && value >= old.Value {
		delta = value - old.Value
	}
	m.counters[key] = counterState{Value: value, Delta: old.Delta + delta, At: at}
	return delta
}
func (m *Monitor) Health(values map[string]int64, capabilities map[string]bool) {
	if m == nil || !m.config.Enabled {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	// Callers provide a fixed schema, never arbitrary process/endpoint labels.
	for key, value := range values {
		m.health[key] = value
	}
	for key, value := range capabilities {
		m.capabilities[key] = value
	}
	if value, known := values["connection_evidence_complete"]; known && value == 0 {
		for _, el := range m.groups {
			g := el.Value.(*problemGroup)
			g.GoodWindows = 0
			if g.Key.Type == ConnectionIssue {
				g.Partial = true
			}
			g.GoodAt = time.Time{}
		}
	}
}

type eventDocument struct {
	Schema        string          `json:"schema"`
	Session       string          `json:"collector_session"`
	Entity        Entity          `json:"entity"`
	Type          string          `json:"problem_type"`
	Status        string          `json:"status"`
	FirstNS       int64           `json:"first_seen_ns"`
	LastNS        int64           `json:"last_seen_ns"`
	WindowStartNS int64           `json:"window_start_ns"`
	Count         uint64          `json:"occurrences"`
	Total         uint64          `json:"occurrences_total"`
	Partial       bool            `json:"evidence_partial"`
	Capabilities  map[string]bool `json:"capabilities"`
	Samples       []Sample        `json:"samples"`
}

func (m *Monitor) eventPoint(g *problemGroup, now time.Time, status string) (*point.Point, error) {
	start := g.LastReported
	if start.IsZero() {
		start = g.First
	}
	doc := eventDocument{Schema: "ebpf_network_event/v1", Session: m.session, Entity: g.Key.Entity,
		Type: g.Key.Type, Status: status, FirstNS: g.First.UnixNano(), LastNS: g.Last.UnixNano(),
		WindowStartNS: start.UnixNano(), Count: g.Total - g.Reported, Total: g.Total,
		Partial: g.Partial, Capabilities: m.capabilities, Samples: g.Samples[:g.SampleCount]}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	kvs := point.NewTags(m.tags)
	kvs = kvs.AddTag("source", EventSource).AddTag("problem_type", g.Key.Type).AddTag("level", g.Level)
	kvs = kvs.Add("status", g.Level).Add("event_status", status).Add("message", string(raw)).Add("collector_session", m.session).
		Add("event_id", fmt.Sprintf("%s-%d", m.session, m.nextID)).Add("scope", g.Key.Entity.Scope).
		Add("occurrences", int64(doc.Count)).Add("occurrences_total", int64(doc.Total)).
		Add("first_seen_ns", doc.FirstNS).Add("last_seen_ns", doc.LastNS).Add("evidence_partial", doc.Partial).
		Add("pid", int64(g.Key.Entity.PID)).Add("netns", g.Key.Entity.NetNS).
		Add("process_name", g.Key.Entity.Process).Add("service", g.Key.Entity.Service).
		Add("transport", g.Key.Entity.Protocol).Add("conn_side", g.Key.Entity.Role).
		Add("local_ip", g.Key.Entity.LocalIP).Add("remote_ip", g.Key.Entity.RemoteIP).
		Add("service_port", int64(g.Key.Entity.ServicePort)).Add("interface", g.Key.Entity.Interface)
	if g.Key.Type == ConnectionIssue {
		kvs = kvs.Add("connection_id", g.Key.Entity.ConnectionID)
		if g.Key.Entity.K8sPodName != "" {
			kvs = kvs.Add("k8s_pod_name", g.Key.Entity.K8sPodName).Add("k8s_namespace", g.Key.Entity.K8sNamespace).Add("k8s_workload_name", g.Key.Entity.K8sWorkloadName)
		}
	}
	return point.NewPoint(EventSource, kvs, append(point.CommonLoggingOptions(), point.WithTime(now))...), nil
}

func (m *Monitor) metricPoints(now time.Time) []*point.Point {
	fields := map[string]any{"diagnostics_enabled": true, "diagnostic_max_groups": int64(m.config.MaxGroups), "diagnostic_log_bytes_per_minute": int64(m.config.LogBytesPerMinute), "diagnostic_log_points_per_minute": int64(m.config.LogPointsPerMinute), "problem_groups": int64(len(m.groups)),
		"diagnostic_state_bytes": int64(m.stateBytes), "diagnostic_queue_bytes": int64(m.queueBytes),
		"group_admission_failures_total": int64(m.droppedGroups), "samples_omitted_total": int64(m.omittedSamples),
		"logs_limited_total": int64(m.limitedLogs), "output_dropped_batches_total": int64(m.droppedBatches),
		"output_dropped_points_total": int64(m.droppedPoints), "output_rejected_points_total": int64(m.rejectedPoints)}
	for name, n := range m.totals {
		fields[name+"_total"] = int64(n)
	}
	for name, n := range m.health {
		fields[name] = n
	}
	for name, on := range m.capabilities {
		fields[name+"_available"] = on
	}
	fields["diagnostic_queue_oldest_age_seconds"] = int64(0)
	if len(m.queue) > 0 {
		fields["diagnostic_queue_oldest_age_seconds"] = int64(now.Sub(m.queue[0].At) / time.Second)
	}
	if !m.config.FullMetrics {
		fields = nodeMetricFields(fields)
	}
	opts := append(point.DefaultMetricOptions(), point.WithTime(now))
	pts := []*point.Point{point.NewPoint(MetricSource, append(point.NewTags(m.tags), point.NewKVs(fields)...), opts...)}
	type sourceKey struct{ NS, Interface string }
	namespaces := map[sourceKey]map[string]any{}
	for key, value := range m.counters {
		if now.Sub(value.At) > retention {
			delete(m.counters, key)
			continue
		}
		// Keep source baselines and expiry in node mode for accurate fault logs,
		// without allocating or exporting a metric group for every namespace.
		if !m.config.FullMetrics {
			continue
		}
		name, known := networkmetrics.CounterName(key.Name)
		if !known {
			continue
		}
		source := sourceKey{key.NS, key.Interface}
		ns := namespaces[source]
		if ns == nil {
			ns = map[string]any{}
			namespaces[source] = ns
		}
		ns[name+"_total"] = int64(value.Value)
		ns[name+"_delta"] = int64(value.Delta)
		if previous, ok := ns["sample_at_ns"].(int64); !ok || value.At.UnixNano() < previous {
			ns["sample_at_ns"] = value.At.UnixNano()
			ns["sample_age_seconds"] = int64(max(now.Sub(value.At)/time.Second, 0))
		}
	}
	for source, fields := range namespaces {
		if source.Interface == "" {
			continue
		}
		changed := false
		for name, value := range fields {
			if strings.HasSuffix(name, "_delta") {
				if n, ok := value.(int64); ok && n > 0 {
					changed = true
					break
				}
			}
		}
		if !changed {
			delete(namespaces, source)
		}
	}
	keys := make([]sourceKey, 0, len(namespaces))
	for ns := range namespaces {
		keys = append(keys, ns)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].NS != keys[j].NS {
			return keys[i].NS < keys[j].NS
		}
		return keys[i].Interface < keys[j].Interface
	})
	for _, ns := range keys {
		kvs := point.NewTags(m.tags).AddTag("netns", ns.NS)
		if ns.Interface != "" {
			kvs = kvs.AddTag("scope", "interface").AddTag("interface", ns.Interface)
		} else {
			kvs = kvs.AddTag("scope", "namespace")
		}
		pts = append(pts, point.NewPoint(MetricSource, append(kvs, point.NewKVs(namespaces[ns])...), opts...))
	}
	return pts
}
