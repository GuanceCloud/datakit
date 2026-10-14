//go:build linux

package netflow

import "testing"

func TestHandshakeAcrossCollectionIntervals(t *testing.T) {
	for _, completed := range []bool{false, true} {
		c := &flowCore{state: newCoreState(), maxFlows: 16}
		key, info := testFlow(1, 1, 40000, 80)
		raw := flowSnapshot{TCP: ConnectionTCPStatsC{state_transitions: 1 << TCP_SYN_SENT, connect_attempts: 1}}
		if err := c.observe(&c.state, key, raw, info, false); err != nil {
			t.Fatal(err)
		}
		for _, frame := range c.state.Frames {
			if frame.Stats.TotalEstablished != 0 {
				t.Fatal("pending handshake counted as established")
			}
		}
		c.state.Frames = map[frameKey]flowFrame{}
		c.state.Period++
		raw.Lifecycle = 3
		if completed {
			raw.TCP.state_transitions |= 1 << TCP_ESTABLISHED
		} else {
			raw.TCP.connect_failures = 1
		}
		if err := c.observe(&c.state, key, raw, info, true); err != nil {
			t.Fatal(err)
		}
		if err := c.observe(&c.state, key, raw, info, true); err != nil {
			t.Fatal(err)
		}
		want := int64(0)
		if completed {
			want = 1
		}
		for _, frame := range c.state.Frames {
			if frame.Stats.TotalEstablished != want || frame.Stats.TotalClosed != 1 || frame.Stats.TCPStats.ConnectFailures != raw.TCP.connect_failures {
				t.Fatalf("completed=%t: %+v", completed, frame)
			}
		}
	}
}
