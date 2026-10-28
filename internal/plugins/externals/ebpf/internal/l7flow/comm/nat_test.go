//go:build linux

package comm

import "testing"

func TestSocketNATProofLifetime(t *testing.T) {
	proof := ConnectionInfo{NATDaddr: [4]uint32{0, 0, 0, 3}, NATDport: 8080, NATState: NATProven}
	var conn ConnectionInfo
	conn.ObserveNAT(proof)
	conn.ObserveNAT(ConnectionInfo{})
	if conn.NATState != NATProven || conn.NATDaddr != proof.NATDaddr || conn.NATDport != proof.NATDport {
		t.Fatalf("unknown delayed event lost socket proof: %+v", conn)
	}
	other := proof
	other.NATDport++
	conn.ObserveNAT(other)
	conn.ObserveNAT(proof)
	if conn.NATState != NATConflict || conn.NATDport != 0 || conn.NATDaddr != [4]uint32{} {
		t.Fatalf("conflicting proof revived: %+v", conn)
	}
	fresh := ConnectionInfo{}
	fresh.ObserveNAT(proof)
	if fresh.NATState != NATProven {
		t.Fatal("conflict leaked to another lifetime")
	}
}

func TestSocketNATConflictBeforeProof(t *testing.T) {
	var conn ConnectionInfo
	conn.ObserveNAT(ConnectionInfo{NATState: NATConflict})
	conn.ObserveNAT(ConnectionInfo{NATDaddr: [4]uint32{0, 0, 0, 3}, NATDport: 8080, NATState: NATProven})
	if conn.NATState != NATConflict || conn.NATDport != 0 {
		t.Fatalf("late proof replaced conflict: %+v", conn)
	}
}

func TestSocketNATRejectsIncompleteProof(t *testing.T) {
	for _, event := range []ConnectionInfo{
		{NATState: NATProven, NATDport: 8080},
		{NATState: NATProven, NATDaddr: [4]uint32{0, 0, 0, 3}},
		{NATDaddr: [4]uint32{0, 0, 0, 3}, NATDport: 8080},
	} {
		var conn ConnectionInfo
		conn.ObserveNAT(event)
		if conn.NATState != NATUnknown || conn.NATDport != 0 {
			t.Fatalf("incomplete proof: %+v", conn)
		}
	}
}
