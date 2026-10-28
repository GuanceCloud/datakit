// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package filter

import (
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/logger"
	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func newRefreshTestFilter(t *testing.T) *filter {
	t.Helper()
	f := newFilter(nil)
	t.Cleanup(f.tick.Stop)
	f.dumpDir = t.TempDir()
	f.source = sourceRemote
	return f
}

func refreshTestBody(t *testing.T, rules map[string]FilterConditions, interval time.Duration) []byte {
	t.Helper()
	body, err := json.Marshal(Filters{Filters: rules, PullInterval: interval})
	require.NoError(t, err)
	return body
}

func TestRefreshInvalidRulesPreserveState(t *testing.T) {
	f := newRefreshTestFilter(t)
	require.NoError(t, f.refresh(refreshTestBody(t, map[string]FilterConditions{
		"logging": {`{ source = 'old' }`},
		"metric":  {`{ host = 'old' }`},
	}, time.Hour)))
	oldMD5 := f.md5
	body := refreshTestBody(t, map[string]FilterConditions{
		"logging": {`{ source = 'new' }`, `{ source = }`},
		"metric":  {`{ host = 'new' }`},
	}, time.Minute)

	// The identical invalid response must be parsed again on the next pull.
	for attempt := 0; attempt < 2; attempt++ {
		assert.Error(t, f.refresh(body))
		assert.Equal(t, oldMD5, f.md5)
		assert.Equal(t, map[string]string{
			"logging": `{ source = 'old' }`,
			"metric":  `{ host = 'old' }`,
		}, f.rawConditions)
		assert.Equal(t, time.Hour, f.pullInterval)
		after, _ := f.doFilter(point.Logging, []*point.Point{point.NewPoint("old", nil)})
		assert.Empty(t, after, "the last valid rule must remain active")
		datakit.PutbackPoints(after...)
	}
}

func TestRefreshReplaceAndDeleteRules(t *testing.T) {
	f := newRefreshTestFilter(t)
	require.NoError(t, f.refresh(refreshTestBody(t, map[string]FilterConditions{
		"logging": {`{ source = 'old' }`},
		"metric":  {`{ host = 'old' }`},
	}, time.Hour)))

	rule := `{ source = 'new' }`
	body := refreshTestBody(t, map[string]FilterConditions{"logging": {rule}}, time.Minute)
	require.NoError(t, f.refresh(body))
	assert.Len(t, f.conditions, 1)
	assert.Equal(t, map[string]string{"logging": rule}, f.rawConditions)
	assert.Equal(t, time.Minute, f.pullInterval)
	after, _ := f.doFilter(point.Logging, []*point.Point{point.NewPoint("new", nil)})
	assert.Empty(t, after)
	datakit.PutbackPoints(after...)
	after, _ = f.doFilter(point.Logging, []*point.Point{point.NewPoint("old", nil)})
	assert.Len(t, after, 1)
	datakit.PutbackPoints(after...)

	require.NoError(t, f.refresh(refreshTestBody(t, map[string]FilterConditions{}, 0)))
	assert.Empty(t, f.conditions)
	assert.Empty(t, f.rawConditions)
	assert.Equal(t, time.Minute, f.pullInterval)
	after, _ = f.doFilter(point.Logging, []*point.Point{point.NewPoint("new", nil)})
	assert.Len(t, after, 1, "deleted rules must no longer filter points")
	datakit.PutbackPoints(after...)
}

func TestRefreshConcurrentFiltering(t *testing.T) {
	// Exercise debug formatting too, without changing the global logger registry.
	oldLogger := l
	l = &logger.Logger{}
	l.SetSugar(zap.New(zapcore.NewCore(
		zapcore.NewJSONEncoder(zap.NewProductionEncoderConfig()),
		zapcore.AddSync(io.Discard), zap.DebugLevel,
	)).Sugar())
	t.Cleanup(func() { l = oldLogger })

	f := newRefreshTestFilter(t)
	bodies := [][]byte{
		refreshTestBody(t, map[string]FilterConditions{
			"logging": {`{ source = 'drop' }`},
		}, time.Hour),
		refreshTestBody(t, map[string]FilterConditions{
			"logging": {`{ source in ['drop', 'other'] }`},
		}, time.Minute),
	}
	require.NoError(t, f.refresh(bodies[0]))

	const rounds = 200
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		<-start
		for i := 0; i < rounds; i++ {
			if !assert.NoError(t, f.refresh(bodies[i%len(bodies)])) {
				return
			}
		}
	})
	for reader := 0; reader < 2; reader++ {
		wg.Go(func() {
			<-start
			for i := 0; i < rounds; i++ {
				after, count := f.doFilter(point.Logging, []*point.Point{
					point.NewPoint("drop", nil), point.NewPoint("keep", nil),
				})
				assert.Equal(t, 1, count)
				if assert.Len(t, after, 1) {
					assert.Equal(t, "keep", after[0].Name())
				}
				datakit.PutbackPoints(after...)
			}
		})
	}
	close(start)
	wg.Wait()
}
