// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpcli

import (
	"net/http/httptrace"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTraceConcurrentAndLateHooks(t *testing.T) {
	s := newHTTPClientTraceStat("test", "localhost", "/write")
	hooks := s.Trace()
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			for range 100 {
				hooks.WroteHeaders()
				hooks.WroteRequest(httptrace.WroteRequestInfo{})
				hooks.GotFirstResponseByte()
			}
		})
	}
	s.Metrics()
	wg.Wait()
	// A callback from the completed request must not modify the recycled state.
	hooks.WroteRequest(httptrace.WroteRequestInfo{})
	s.mu.Lock()
	assert.Zero(t, s.wroteRequest)
	assert.Zero(t, s.ttfb)
	s.mu.Unlock()
}
