// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package run

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// A run owns its successful acquisitions. Register during startup only; Close
// first stops admission/work, then joins resources in reverse dependency order.
type collectorLifecycle struct {
	cancel context.CancelFunc
	steps  []collectorCleanup
	once   sync.Once
	err    error
}

type collectorCleanup struct {
	name string
	stop func() error
}

func (c *collectorLifecycle) add(name string, stop func() error) {
	c.steps = append(c.steps, collectorCleanup{name, stop})
}

func (c *collectorLifecycle) addFunc(name string, stop func()) {
	c.add(name, func() error { stop(); return nil })
}

func (c *collectorLifecycle) Close() error {
	c.once.Do(func() {
		c.cancel()
		for i := len(c.steps) - 1; i >= 0; i-- {
			step := c.steps[i]
			if err := step.stop(); err != nil {
				c.err = errors.Join(c.err, fmt.Errorf("stop %s: %w", step.name, err))
			}
		}
	})
	return c.err
}
