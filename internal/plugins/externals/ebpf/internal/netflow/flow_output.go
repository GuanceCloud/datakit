//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"context"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/exporter"
)

// The collector remains the only queue owner. During a large reporting burst it
// also services worker acknowledgements, so delivered bytes release admission
// credit before the whole report has been encoded.
type flowOutputPump struct {
	ctx       context.Context
	work      chan<- encodedOutput
	delivered <-chan outputDelivery
	inFlight  uint64
}

func (p *flowOutputPump) ready(core *flowCore) (chan<- encodedOutput, encodedOutput) {
	if p.inFlight == 0 && len(core.state.Outbox) > 0 {
		return p.work, core.state.Outbox[0]
	}
	return nil, encodedOutput{}
}

func (p *flowOutputPump) complete(core *flowCore, result outputDelivery) {
	if core.completeOutput(result) {
		p.inFlight = 0
	}
}

func (p *flowOutputPump) poll(core *flowCore) {
	for {
		send, head := p.ready(core)
		select {
		case result := <-p.delivered:
			p.complete(core, result)
		case send <- head:
			p.inFlight = head.ID
		default:
			return
		}
	}
}

type flowOutputWriter struct {
	core     *flowCore
	pump     *flowOutputPump
	deadline time.Time
}

func (w *flowOutputWriter) enqueue(batch exporter.EncodedPoints) {
	core, pump := w.core, w.pump
	if pump == nil {
		core.enqueue(&core.state, batch.Payload, batch.Points)
		return
	}
	pump.poll(core)
	// A single report shares one bounded wait, rather than waiting a second
	// per rejected batch and stalling kernel recovery for an entire outage.
	if len(batch.Payload) <= core.maxOutboxBytes && !core.canEnqueue(&core.state, len(batch.Payload)) {
		if w.deadline.IsZero() {
			w.deadline = time.Now().Add(time.Second)
		}
		w.waitForSpace(len(batch.Payload))
	}
	core.enqueue(&core.state, batch.Payload, batch.Points)
	pump.poll(core)
}

func (w *flowOutputWriter) waitForSpace(bytes int) {
	remaining := time.Until(w.deadline)
	if remaining <= 0 {
		return
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	for !w.core.canEnqueue(&w.core.state, bytes) {
		send, head := w.pump.ready(w.core)
		select {
		case result := <-w.pump.delivered:
			w.pump.complete(w.core, result)
		case send <- head:
			w.pump.inFlight = head.ID
		case <-w.pump.ctx.Done():
			return
		case <-timer.C:
			return
		}
	}
}
