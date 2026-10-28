//go:build linux

package conntrack

import (
	"context"
	"errors"
	"testing"
)

func TestCanceledTopologyReadPreservesSharedSnapshot(t *testing.T) {
	sharedPeers.Lock()
	before, version, checked := sharedPeers.snapshot, sharedPeers.version, sharedPeers.checked
	sharedPeers.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if snapshot, err := readPeerTopology(ctx); snapshot != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("snapshot=%v err=%v", snapshot, err)
	}
	sharedPeers.Lock()
	defer sharedPeers.Unlock()
	if before != sharedPeers.snapshot || version != sharedPeers.version || checked != sharedPeers.checked {
		t.Fatal("stopping one consumer modified the shared topology")
	}
}
