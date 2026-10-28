// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package networkdiag

import (
	"context"
	"errors"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

// Start has its own output lifetime: network/DNS producers stop before Close,
// so shutdown facts can still be flushed after the application's cancellation.
func (m *Monitor) Start() {
	if m == nil {
		return
	}
	if !m.config.Enabled {
		close(m.done)
		return
	}
	m.sendCtx, m.sendCancel = context.WithCancel(context.Background())
	m.post = func(parent context.Context, b batch) error {
		ctx, cancel := context.WithTimeout(parent, 3*time.Second)
		defer cancel()
		return exporter.PostEncoded(ctx, InputName, b.Category, b.Payload, b.Points)
	}
	go m.run()
}
func (m *Monitor) wake() {
	select {
	case m.notify <- struct{}{}:
	default:
	}
}
func (m *Monitor) enqueue(category point.Category, points []*point.Point, now time.Time) bool {
	encoded, err := exporter.EncodePoints(points)
	if err != nil {
		m.droppedPoints += uint64(len(points))
		return false
	}
	return m.enqueueEncoded(category, encoded, len(points), now)
}
func (m *Monitor) enqueueEncoded(category point.Category, encoded []exporter.EncodedPoints, points int, now time.Time) bool {
	bytes := 0
	for _, b := range encoded {
		bytes += len(b.Payload)
	}
	if bytes > queueBudget-m.queueBytes || len(encoded) > maxQueueBatches-len(m.queue) {
		m.droppedBatches += uint64(len(encoded))
		m.droppedPoints += uint64(points)
		return false
	}
	for _, b := range encoded {
		m.queue = append(m.queue, batch{category, b.Payload, b.Points, now})
		m.queueBytes += len(b.Payload)
	}
	m.wake()
	return true
}
func (m *Monitor) flush(now time.Time, final bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	elapsed := now.Sub(m.tokenAt).Seconds()
	if elapsed > 0 {
		m.tokens = min(float64(m.config.LogBytesPerMinute*4), m.tokens+elapsed*float64(m.config.LogBytesPerMinute)/60)
		m.pointTokens = min(float64(m.config.LogPointsPerMinute*4), m.pointTokens+elapsed*float64(m.config.LogPointsPerMinute)/60)
		m.tokenAt = now
	}
	remaining := len(m.groups)
	for el := m.order.Front(); el != nil && remaining > 0; remaining-- {
		next := el.Next()
		g := el.Value.(*problemGroup)
		recovered := g.GoodWindows >= 2
		if g.Recoverable && now.Sub(g.Last) >= reportInterval && !g.GoodAt.IsZero() &&
			g.GoodAt.After(g.Last) && g.GoodAt.After(g.QuietAt) &&
			(g.QuietAt.IsZero() || now.Sub(g.QuietAt) >= reportInterval) {
			g.GoodWindows++
			g.QuietAt = now
			g.GoodAt = time.Time{}
			recovered = g.GoodWindows >= 2
		}
		closedConnection := g.Key.Type == ConnectionIssue && g.SampleCount > 0 && g.Samples[g.SampleCount-1].Phase == "closed"
		due := closedConnection || g.LastReported.IsZero() || now.Sub(g.LastReported) >= g.logInterval() || final
		pending := g.Total > g.Reported
		expired := now.Sub(g.Last) > retention
		if due && ((pending && g.LogReady) || recovered) {
			status := "ongoing"
			if g.LastReported.IsZero() {
				status = "observed"
			}
			if recovered {
				status = "recovered"
			}
			if closedConnection {
				status = "closed"
			}
			if m.queueEvent(g, now, status) {
				if closedConnection {
					delete(m.groups, g.Key.lookupKey())
					m.order.Remove(el)
					m.stateBytes -= g.Bytes
					el = next
					continue
				}
				g.Reported = g.Total
				g.LastReported = now
				g.LogReady = false
				m.order.MoveToBack(el)
			} else {
				recovered = false
			}
		}
		if recovered || (expired && (!pending || !g.LogReady || final)) {
			delete(m.groups, g.Key.lookupKey())
			m.order.Remove(el)
			m.stateBytes -= g.Bytes
		} else if expired && pending {
			// A budget-exhausted old group cannot pin the entire incident table.
			m.limitedLogs++
			delete(m.groups, g.Key.lookupKey())
			m.order.Remove(el)
			m.stateBytes -= g.Bytes
		}
		el = next
	}
	if final || m.lastMetric.IsZero() || now.Sub(m.lastMetric) >= reportInterval {
		if m.enqueue(point.Metric, m.metricPoints(now), now) {
			for key, value := range m.counters {
				value.Delta = 0
				m.counters[key] = value
			}
			m.lastMetric = now
		}
	}
}

// Called under m.mu. Tokens are spent only when a new log enters the queue;
// retrying queued bytes never spends them again.
func (m *Monitor) queueEvent(g *problemGroup, now time.Time, status string) bool {
	if g.RejectedTotal == g.Total {
		return false
	}
	if m.pointTokens < 1 {
		m.limitedLogs++
		return false
	}
	m.nextID++
	pt, err := m.eventPoint(g, now, status)
	if err != nil {
		m.droppedPoints++
		return false
	}
	encoded, err := exporter.EncodePoints([]*point.Point{pt})
	if err != nil {
		m.droppedPoints++
		return false
	}
	bytes := 0
	for _, b := range encoded {
		bytes += len(b.Payload)
	}
	if bytes > maxLogBytes {
		// Permanently reject this oversized observation once. Retain its facts and
		// counts; a new observation can try again without claiming prior delivery.
		m.rejectedPoints++
		g.RejectedTotal = g.Total
		return false
	}
	if float64(bytes) > m.tokens {
		m.limitedLogs++
		return false
	}
	if !m.enqueueEncoded(point.Logging, encoded, 1, now) {
		return false
	}
	m.tokens -= float64(bytes)
	m.pointTokens--
	return true
}

func (m *Monitor) peek(now time.Time) (batch, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(m.queue) > 0 && now.Sub(m.queue[0].At) > retention {
		m.droppedBatches++
		m.droppedPoints += uint64(m.queue[0].Points)
		m.queueBytes -= len(m.queue[0].Payload)
		m.queue[0] = batch{}
		m.queue = m.queue[1:]
	}
	if len(m.queue) == 0 {
		return batch{}, false
	}
	return m.queue[0], true
}
func (m *Monitor) ack(rejected bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.queue) == 0 {
		return
	}
	if rejected {
		m.rejectedPoints += uint64(m.queue[0].Points)
	}
	m.queueBytes -= len(m.queue[0].Payload)
	m.queue[0] = batch{}
	m.queue = m.queue[1:]
}
func (m *Monitor) run() {
	defer close(m.done)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	backoff := time.Second
	retryAt := time.Time{}
	for {
		select {
		case <-m.stop:
			m.flush(time.Now(), true)
			finalCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			for finalCtx.Err() == nil {
				b, ok := m.peek(time.Now())
				if !ok {
					return
				}
				err := m.post(finalCtx, b)
				if err != nil && !errors.Is(err, exporter.ErrBadPayload) {
					break
				}
				m.ack(err != nil)
			}
			m.mu.Lock()
			for _, b := range m.queue {
				m.droppedPoints += uint64(b.Points)
				m.droppedBatches++
			}
			m.queue = nil
			m.queueBytes = 0
			m.mu.Unlock()
			return
		case now := <-ticker.C:
			m.flush(now, false)
		case <-m.notify:
		}
		now := time.Now()
		if now.Before(retryAt) {
			continue
		}
		b, ok := m.peek(now)
		if !ok {
			continue
		}
		err := m.post(m.sendCtx, b)
		if err == nil || errors.Is(err, exporter.ErrBadPayload) {
			m.ack(err != nil)
			backoff = time.Second
			retryAt = time.Time{}
			m.wake()
		} else {
			retryAt = time.Now().Add(backoff)
			backoff = min(backoff*2, 30*time.Second)
		}
	}
}
func (m *Monitor) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.stopping = true
		m.mu.Unlock()
		if m.config.Enabled {
			m.sendCancel()
			close(m.stop)
		}
		<-m.done
	})
}
