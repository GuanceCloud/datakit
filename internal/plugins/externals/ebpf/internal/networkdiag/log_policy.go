// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkdiag

import "time"

const (
	clueReportInterval = 5 * time.Minute
	clueWindow         = time.Minute
	cluePersistence    = 30 * time.Second
	clueSampleGap      = 90 * time.Second
)

// Raw observations remain in the counters. Application cancellation and an
// unknown outcome alone do not establish a network problem worth a log.
func countOnlyClue(typ string) bool {
	return typ == "connect_canceled" || typ == "connect_unknown"
}

func clueThreshold(typ string) uint64 {
	switch typ {
	case "tcp_retransmit", "tcp_rto", "tcp_zero_window_probe":
		return 5
	case "tcp_active_reset", "tcp_received_reset":
		return 10
	case "listener_queue_full":
		return 3
	default:
		return 0
	}
}

func (g *problemGroup) logInterval() time.Duration {
	if g.Key.Type == ConnectionIssue {
		return clueReportInterval
	}
	if g.Level == "warn" {
		return reportInterval
	}
	switch g.Key.Type {
	case "connect_pending", "connect_slow", "tcp_ack_stall", "tcp_close_wait",
		"tcp_receive_backlog", "tcp_srtt_elevated", "listener_queue_full",
		"tcp_retransmit", "tcp_rto", "tcp_zero_window_probe", "tcp_active_reset", "tcp_received_reset":
		return clueReportInterval
	default:
		return reportInterval
	}
}

func freshSnapshot(s Sample) bool {
	return s.SampleAtNS > 0 && s.AtNS >= s.SampleAtNS && s.AtNS-s.SampleAtNS <= int64(10*time.Second)
}

func persistentSample(typ string, s Sample) bool {
	if !freshSnapshot(s) {
		return false
	}
	switch typ {
	case "tcp_receive_backlog":
		return s.QueueValuesAvailable && (s.State == "ESTABLISHED" || s.State == "CLOSE_WAIT") && s.UnreadBytes >= 65536
	case "tcp_srtt_elevated":
		return s.SRTTUS >= 200000
	default:
		return false
	}
}

func stalledSample(s Sample) bool {
	if !freshSnapshot(s) || !s.QueueValuesAvailable || s.UnackedBytes == 0 {
		return false
	}
	if s.State == "SYN_SENT" || s.State == "SYN_RECV" {
		return s.AgeMS >= 10000 && s.RTOFires >= 3
	}
	return (s.State == "ESTABLISHED" || s.State == "CLOSE_WAIT") &&
		s.ACKProgressAtNS > 0 && s.AtNS >= s.ACKProgressAtNS && s.AtNS-s.ACKProgressAtNS >= int64(10*time.Second)
}

// Called before replacing the retained sample. Eligibility uses a recent count
// window or repeated fresh snapshots of the same connection, not lifetime
// totals. A qualified event stays pending through output budget exhaustion.
func (g *problemGroup) qualifyLog(o Observation, now time.Time, index int) {
	if g.Level == "warn" || g.logInterval() == reportInterval {
		g.LogReady = true
		return
	}
	if g.LogWindowStart.IsZero() || now.Sub(g.LogWindowStart) >= clueWindow {
		g.LogWindowStart, g.LogWindowCount = now, 0
	}
	if now.Before(g.LogWindowStart) {
		return
	}
	g.LogWindowCount += o.Count
	typ := g.Key.Type
	if threshold := clueThreshold(typ); threshold > 0 {
		g.LogReady = g.LogReady || g.LogWindowCount >= threshold
		if typ == "tcp_retransmit" || typ == "tcp_rto" || typ == "tcp_zero_window_probe" {
			g.LogReady = g.LogReady || stalledSample(o.Sample)
		}
		return
	}
	switch typ {
	case "connect_pending":
		g.LogReady = g.LogReady || o.Sample.AgeMS >= 10000
	case "tcp_receive_backlog", "tcp_srtt_elevated":
		since := o.Sample.AtNS
		if o.Sample.ID != "" && persistentSample(typ, o.Sample) {
			if index < g.SampleCount {
				previous := g.Samples[index]
				gap := o.Sample.AtNS - previous.AtNS
				if previous.ID == o.Sample.ID && gap >= 0 && gap <= int64(clueSampleGap) && persistentSample(typ, previous) {
					since = g.ClueSinceNS[index]
					if since == 0 {
						since = previous.AtNS
					}
				}
			}
			g.LogReady = g.LogReady || o.Sample.AtNS-since >= int64(cluePersistence)
		}
		g.ClueSinceNS[index] = since
	default:
		g.LogReady = true
	}
}
