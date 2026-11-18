// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package resourcelimit

import (
	"bytes"
	"math"
	"runtime"
	"sync"
	T "testing"
	"time"

	bstoml "github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMyCPUPercentNonblocking(t *T.T) {
	previous := cpuSelf
	cpuSelf = nil
	t.Cleanup(func() { cpuSelf = previous })

	// A blocking sample must not initialize the nonblocking baseline.
	_, err := MyCPUPercent(10 * time.Millisecond)
	require.NoError(t, err)
	usage, err := MyCPUPercent(0)
	require.NoError(t, err)
	assert.Zero(t, usage)

	// Wait for measurable process CPU time rather than relying on wall time.
	before, err := cpuSelf.Times()
	require.NoError(t, err)
	deadline := time.Now().Add(5 * time.Second)
	for {
		now, err := cpuSelf.Times()
		require.NoError(t, err)
		if now.Total()-before.Total() >= 0.02 {
			break
		}
		require.True(t, time.Now().Before(deadline), "process CPU time did not advance")
	}

	usage, err = MyCPUPercent(0)
	require.NoError(t, err)
	assert.Greater(t, usage, float64(0))
}

func TestMyCPUPercentConcurrent(t *T.T) {
	previous := cpuSelf
	cpuSelf = nil
	t.Cleanup(func() { cpuSelf = previous })

	const (
		callers  = 40
		samples  = 3
		interval = 100 * time.Millisecond
	)

	for _, mode := range []string{"blocking", "nonblocking", "mixed"} {
		t.Run(mode, func(t *T.T) {
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := 0; i < callers; i++ {
				du := interval
				if mode == "nonblocking" || (mode == "mixed" && i%2 == 0) {
					du = 0
				}
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					for j := 0; j < samples; j++ {
						usage, err := MyCPUPercent(du)
						if !assert.NoError(t, err) {
							return
						}
						assert.False(t, math.IsNaN(usage) || math.IsInf(usage, 0))
						assert.GreaterOrEqual(t, usage, float64(0))
						if du > 0 {
							assert.LessOrEqual(t, usage, float64(runtime.NumCPU())*200)
						}
					}
				}()
			}
			started := time.Now()
			close(start)
			wg.Wait()
			// Allow scheduling overhead while rejecting serialized sampling windows.
			assert.Less(t, time.Since(started), callers*samples*interval/2)
		})
	}
}

func TestMyCtxSwitchConcurrent(t *T.T) {
	if runtime.GOOS != "linux" {
		t.Skip("context switch collection is only supported on Linux")
	}

	require.NotNil(t, MyCtxSwitch())

	const callers, samples = 8, 20
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for j := 0; j < samples; j++ {
				stat := MyCtxSwitch()
				if !assert.NotNil(t, stat) {
					return
				}
				snapshot := *stat
				assert.GreaterOrEqual(t, snapshot.Voluntary, int64(0))
				assert.GreaterOrEqual(t, snapshot.Involuntary, int64(0))
				// A returned sample must remain stable while other callers collect.
				runtime.Gosched()
				assert.Equal(t, snapshot, *stat)
			}
		}()
	}
	close(start)
	wg.Wait()
}

func TestProcessInfo(t *T.T) {
	t.Skip()
	t.Run("ctx-switch", func(t *T.T) {
		for i := 0; i < 10; i++ {
			ctxswitch := MyCtxSwitch()
			if ctxswitch == nil {
				return
			}

			t.Logf("switch: %+#v", ctxswitch)
			t.Logf("switch: %+#v", ctxswitch)
			t.Logf("switch: %+#v", ctxswitch)
			t.Logf("switch: %+#v", ctxswitch)

			time.Sleep(time.Second)
		}
	})
}

func TestCPUUsage(t *T.T) {
	t.Skip()
	t.Run("cpu-100", func(t *T.T) {
		for i := 0; i < 4; i++ {
			go func() {
				n := 0
				for {
					if n%10000000000 == 0 {
						time.Sleep(time.Second * 3)
						t.Logf("sleep once...")
					}
					n++
				}
			}()
		}

		for {
			cpu, _ := MyCPUPercent(time.Second)
			mem, _ := MyMemPercent()
			t.Logf("cpu perc: %f, mem perc: %f", cpu, mem)
			time.Sleep(time.Second)
		}
	})
}

func TestSetup(t *T.T) {
	t.Run("cpumax-to-cpucores", func(t *T.T) {
		c := ResourceLimitOptions{
			CPUMaxDeprecated: 10.0,
		}

		cores := float64(runtime.NumCPU())
		c.Setup()
		assert.Equal(t, cores*c.cpuMax/100.0, c.CPUCores)
	})

	t.Run("cpucores-to-cpumax", func(t *T.T) {
		c := ResourceLimitOptions{
			CPUCores: 1.0,
		}

		cores := float64(runtime.NumCPU())
		c.Setup()
		assert.Equal(t, c.CPUCores/cores*100.0, c.cpuMax)
	})

	t.Run("100%-cpumax", func(t *T.T) {
		c := ResourceLimitOptions{
			CPUMaxDeprecated: 101.0,
		}

		cores := float64(runtime.NumCPU())
		c.Setup()
		assert.Equal(t, 100.0, c.cpuMax)
		assert.Equal(t, cores, c.CPUCores)
	})

	t.Run("cpucores-plus-1", func(t *T.T) {
		c := ResourceLimitOptions{
			CPUCores: float64(runtime.NumCPU() + 1),
		}

		cores := float64(runtime.NumCPU())
		c.Setup()
		assert.Equal(t, 100.0, c.cpuMax)
		assert.Equal(t, cores, c.CPUCores)
	})

	t.Run("marshal", func(t *T.T) {
		c := ResourceLimitOptions{
			CPUMaxDeprecated: 0.0,
			CPUCores:         0.5,
			MemMax:           1024,
		}

		buf := new(bytes.Buffer)
		assert.NoError(t, bstoml.NewEncoder(buf).Encode(c))

		t.Logf("buf: %s", buf.String())
	})
}
