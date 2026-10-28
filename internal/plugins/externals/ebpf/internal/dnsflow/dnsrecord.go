//go:build linux
// +build linux

package dnsflow

import (
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/gopacket/layers"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
	dknetflow "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/netflow"
)

type DNSAnswerRecord struct {
	sync.RWMutex
	record      map[string]dnsAnswerEntry
	lastCleanup time.Time
	limit       int
	captureNS   string
}

type dnsAnswerEntry struct {
	domain  string
	ts      time.Time
	domains map[string]dnsAnswerLifetime
}

// One contiguous validity interval per candidate, not a DNS history. A short
// cleanup grace lets the next netflow report consume a late-processed answer.
type dnsAnswerLifetime struct {
	firstNS, latestNS, expiresNS int64
}

const (
	dnsAnswerRecordTTL             = 10 * time.Minute
	dnsAnswerRecordCleanupInterval = time.Minute
	dnsAnswerRecordLimitEnv        = "DK_EBPF_DNSFLOW_ANSWER_RECORD_LIMIT"
	defaultDNSAnswerRecordLimit    = 65_536
	maxDNSAnswerRecordLimit        = 1_000_000
)

func dnsRecordKey(netns, client, ip string) string {
	if netns == "" && client == "" {
		return ip
	}
	return netns + "|" + client + "|" + ip
}
func (c *DNSAnswerRecord) LookupAddr(ip string) string { return c.LookupScoped(ip, "", "") }
func (c *DNSAnswerRecord) LookupScoped(ip, client, netns string) string {
	if c == nil || ip == "" {
		return ""
	}
	c.RLock()
	defer c.RUnlock()
	v, ok := c.record[dnsRecordKey(netns, client, ip)]
	if !ok {
		return ""
	}
	return dnsAnswerDomain(v, time.Now())
}

// The capture namespace describes where a packet was observed, not the Pod
// namespace owning its client IP. Only this recorder's local capture may bridge
// that difference; arbitrary namespace records and IP-only lookups may not.
func (c *DNSAnswerRecord) LookupForConnection(ip, client, netns string) string {
	return c.LookupForConnectionAt(ip, client, netns, time.Now())
}

func (c *DNSAnswerRecord) LookupForConnectionAt(ip, client, netns string, at time.Time) string {
	if c == nil || ip == "" || at.IsZero() {
		return ""
	}
	c.RLock()
	defer c.RUnlock()
	if v, ok := c.record[dnsRecordKey(netns, client, ip)]; ok {
		return dnsAnswerDomain(v, at)
	}
	addr, err := netip.ParseAddr(client)
	if err != nil || !addr.IsGlobalUnicast() || addr.IsLoopback() || netns == "" || c.captureNS == "" || c.captureNS == netns {
		return ""
	}
	return dnsAnswerDomain(c.record[dnsRecordKey(c.captureNS, client, ip)], at)
}

func dnsAnswerDomain(v dnsAnswerEntry, at time.Time) string {
	domain := ""
	if len(v.domains) == 0 {
		if !at.Before(v.ts) && at.Sub(v.ts) <= dnsAnswerRecordTTL {
			return v.domain
		}
		return ""
	}
	for name, life := range v.domains {
		if at.UnixNano() < life.firstNS || at.UnixNano() >= life.expiresNS {
			continue
		}
		if domain != "" && domain != name {
			return ""
		}
		domain = name
	}
	return domain
}

func mergeDNSLifetime(old dnsAnswerLifetime, seen, expires time.Time) dnsAnswerLifetime {
	at, until := seen.UnixNano(), expires.UnixNano()
	if old.expiresNS == 0 {
		return dnsAnswerLifetime{at, at, until}
	}
	if at < old.latestNS {
		if at < old.firstNS && until >= old.firstNS {
			old.firstNS = at
		}
		return old // Delayed data cannot rewind a newer answer or bridge a gap.
	}
	first := at
	if at <= old.expiresNS {
		first = old.firstNS
	}
	return dnsAnswerLifetime{first, at, until}
}

func (c *DNSAnswerRecord) addRecord(packetInfo *DNSPacketInfo) {
	if c == nil || packetInfo == nil || packetInfo.RCODE != 0 {
		return
	}
	now := time.Now()
	seen := packetInfo.TS
	if seen.IsZero() {
		seen = now
	}
	if seen.After(now) {
		return
	}
	client := ""
	if packetInfo.Key.ClientIP != [4]uint32{} {
		client = dknetflow.U32BEToIP(packetInfo.Key.ClientIP, !packetInfo.Key.IsV4).String()
	}
	c.Lock()
	defer c.Unlock()
	if c.record == nil {
		c.record = map[string]dnsAnswerEntry{}
	}
	c.cleanupLocked(now, false)
	// Follow only the question's CNAME chain; unrelated answer records never
	// become facts about the queried host. The shortest chain TTL wins.
	domain := normalizeDNSDomain(packetInfo.QueryDomain)
	aliases := map[string]uint32{}
	if domain != "" {
		aliases[domain] = ^uint32(0)
	}
	for pass := 0; pass < 16; pass++ {
		changed := false
		for _, a := range packetInfo.Answers {
			if a.recordType != layers.DNSTypeCNAME {
				continue
			}
			ttl, ok := aliases[normalizeDNSDomain(a.name)]
			if !ok {
				continue
			}
			if a.ttl < ttl {
				ttl = a.ttl
			}
			if a.cname == "" {
				continue
			}
			if old, ok := aliases[a.cname]; !ok || ttl < old {
				aliases[a.cname] = ttl
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, a := range packetInfo.Answers {
		if a.recordType != layers.DNSTypeA && a.recordType != layers.DNSTypeAAAA {
			continue
		}
		if a.ip == "" || a.name == "" {
			continue
		}
		name := normalizeDNSDomain(a.name)
		ttl := a.ttl
		if domain != "" {
			chain, ok := aliases[name]
			if !ok {
				continue
			}
			name = domain
			if chain < ttl {
				ttl = chain
			}
		}
		key := dnsRecordKey(packetInfo.Key.NetNS, client, a.ip)
		if ttl == 0 {
			if v, ok := c.record[key]; ok {
				if life, found := v.domains[name]; found && seen.UnixNano() >= life.latestNS {
					life.expiresNS = min(life.expiresNS, seen.UnixNano())
					life.latestNS = seen.UnixNano()
					v.domains[name] = life
					c.record[key] = v
				}
			}
			continue
		}
		expires := seen.Add(time.Duration(ttl) * time.Second)
		if !now.Before(expires.Add(dnsAnswerRecordCleanupInterval)) {
			continue
		}

		if _, exists := c.record[key]; !exists && !c.allowInsertLocked(now) {
			exporter.IncBPFEventDrop("dnsflow", "answer_record", "limit")
			continue
		}
		v := c.record[key]
		if v.domains == nil {
			v.domains = map[string]dnsAnswerLifetime{}
		}
		for name, life := range v.domains {
			if now.UnixNano() >= life.expiresNS+int64(dnsAnswerRecordCleanupInterval) {
				delete(v.domains, name)
			}
		}
		if _, ok := v.domains[name]; !ok && len(v.domains) >= 16 {
			exporter.IncBPFEventDrop("dnsflow", "answer_record", "candidate_limit")
			continue
		}
		v.domains[name] = mergeDNSLifetime(v.domains[name], seen, expires)
		if seen.After(v.ts) {
			v.ts = seen
		}
		v.domain = name
		c.record[key] = v
	}
}

func (c *DNSAnswerRecord) allowInsertLocked(now time.Time) bool {
	limit := c.entryLimit()
	if limit <= 0 || len(c.record) < limit {
		return true
	}
	// A full cache must not turn every rejected answer into a full-table scan.
	if now.Sub(c.lastCleanup) < time.Second {
		return false
	}
	c.cleanupLocked(now, true)
	return len(c.record) < limit
}

func (c *DNSAnswerRecord) entryLimit() int {
	if c == nil {
		return defaultDNSAnswerRecordLimit
	}
	if c.limit <= 0 {
		c.limit = dnsAnswerRecordLimit()
	}
	return c.limit
}

func dnsAnswerRecordLimit() int {
	raw := strings.TrimSpace(os.Getenv(dnsAnswerRecordLimitEnv))
	if raw == "" {
		return defaultDNSAnswerRecordLimit
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit <= 0 {
		l.Warnf("invalid %s=%q, use default %d", dnsAnswerRecordLimitEnv, raw, defaultDNSAnswerRecordLimit)
		return defaultDNSAnswerRecordLimit
	}
	if limit > maxDNSAnswerRecordLimit {
		return maxDNSAnswerRecordLimit
	}
	return limit
}

func normalizeDNSDomain(domain string) string {
	domain = strings.TrimSpace(strings.ToLower(domain))
	domain = strings.TrimSuffix(domain, ".")
	return domain
}

func (c *DNSAnswerRecord) Cleanup() {
	if c == nil {
		return
	}
	c.Lock()
	defer c.Unlock()
	c.cleanupLocked(time.Now(), true)
}

func (c *DNSAnswerRecord) cleanupLocked(now time.Time, force bool) {
	if c == nil {
		return
	}
	if !force && !c.lastCleanup.IsZero() && now.Sub(c.lastCleanup) < dnsAnswerRecordCleanupInterval {
		return
	}
	c.lastCleanup = now
	grace := dnsAnswerRecordCleanupInterval
	if force && len(c.record) >= c.entryLimit() {
		grace = 0
	}

	for k, v := range c.record {
		if len(v.domains) == 0 {
			if now.Sub(v.ts) > dnsAnswerRecordTTL {
				delete(c.record, k)
			}
			continue
		}
		for name, life := range v.domains {
			if now.UnixNano() >= life.expiresNS+int64(grace) {
				delete(v.domains, name)
			}
		}
		if len(v.domains) == 0 {
			delete(c.record, k)
		} else {
			c.record[k] = v
		}
	}
}

func NewDNSRecord() *DNSAnswerRecord {
	return &DNSAnswerRecord{
		record:    map[string]dnsAnswerEntry{},
		limit:     dnsAnswerRecordLimit(),
		captureNS: captureNetNS(),
	}
}
