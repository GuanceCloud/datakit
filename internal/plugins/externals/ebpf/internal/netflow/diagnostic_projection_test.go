//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package netflow

import (
	"testing"
	"unsafe"

	"github.com/stretchr/testify/require"
)

func TestDiagnosticProjectionPreservesEvidenceWithoutOutputState(t *testing.T) {
	_, info := testFlow(1, 100, 20000, 80)
	flow := flowLedger{Info: info, Birth: 100, AppClose: 200, Destroy: 300,
		LastActor: 42, LastError: -32, SendErrors: 3, RecvErrors: 4,
		LifecycleIncomplete: true, Final: true, Closed: true,
		Contribution: &flowContribution{}, Outcome: 2, EvidencePeriod: 5, EvidenceMask: 6, Period: 7, Frame: 8,
		Last:        ConnFullStats{Extra: &networkSummary{}, Stats: ConnectionStats{SentBytes: 91, RecvBytes: 92, Timestamp: 99, Direction: ConnDirectionOutgoing}, TCPStats: ConnectionTCPStats{Retransmits: 3}, TotalEstablished: 1, TotalClosed: 1},
		Faults:      flowFaults{Errors: [8]uint64{1, 2, 3, 4, 5, 6, 7, 8}, SampledAt: 101, Flags: 13, SendWindow: 4096},
		Diagnostics: flowTCPDiagnostics{State: TCP_CLOSE, StateChanged: 200, Established: 150, LastReset: 300, ReceivedResets: 1},
	}
	projection := newDiagnosticFlow(flow)
	require.NotNil(t, flow.Last.Extra, "publishing must not mutate the collector ledger")
	expected := flow
	expected.Last.Extra, expected.Contribution = nil, nil
	expected.Outcome, expected.EvidencePeriod, expected.EvidenceMask = 0, 0, 0
	expected.Period, expected.Frame, expected.Closed = 0, 0, false
	require.Equal(t, expected, projection.ledger())
	require.Less(t, unsafe.Sizeof(diagnosticEntry{}), unsafe.Sizeof(struct {
		Flow    flowLedger
		Offset  int64
		Retired bool
	}{}))
	t.Logf("diagnostic snapshot: %d -> %d bytes, without retaining aggregation Extra", unsafe.Sizeof(flowLedger{}), unsafe.Sizeof(diagnosticFlow{}))
}
