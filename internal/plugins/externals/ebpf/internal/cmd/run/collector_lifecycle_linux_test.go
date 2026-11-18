// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package run

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestCollectorLifecycleCancelsBeforeJoiningStartupRollback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	life := &collectorLifecycle{cancel: cancel}
	workerDone := make(chan struct{})
	go func() { <-ctx.Done(); close(workerDone) }()
	life.addFunc("partially started worker", func() {
		select {
		case <-workerDone:
		case <-time.After(time.Second):
			t.Fatal("cleanup waited for a worker before canceling its context")
		}
	})
	if err := life.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestCollectorLifecycleReverseOrderRetainsEveryError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	life := &collectorLifecycle{cancel: cancel}
	first, second := errors.New("receiver failure"), errors.New("producer failure")
	var order []string
	life.add("receiver", func() error { order = append(order, "receiver"); return first })
	life.add("producer", func() error {
		if ctx.Err() == nil {
			t.Error("producer context is still active during cleanup")
		}
		order = append(order, "producer")
		return second
	})
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := life.Close(); !errors.Is(err, first) || !errors.Is(err, second) {
				t.Errorf("cleanup errors lost: %v", err)
			}
		}()
	}
	wg.Wait()
	if !reflect.DeepEqual(order, []string{"producer", "receiver"}) {
		t.Fatalf("cleanup order or repeated calls: %v", order)
	}
}
