// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package logging

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStateBoundsEvictionAndExpiry(t *testing.T) {
	s := State{}
	for i := 0; i < MaxSeenEntries+100; i++ {
		s.Remember(fmt.Sprint(i), int64(i))
		require.LessOrEqual(t, len(s.Seen), MaxSeenEntries)
		require.LessOrEqual(t, s.bytes, MaxSeenBytes)
	}
	require.Equal(t, uint64(100), s.Evicted)
	require.NotContains(t, s.Seen, "0")
	require.Contains(t, s.Seen, fmt.Sprint(MaxSeenEntries+99))
	s.Prune(time.Unix(MaxSeenEntries+100, 0), time.Second)
	require.Len(t, s.Seen, 2)
	require.Len(t, s.order, 2)
	s.Prune(time.Unix(MaxSeenEntries+200, 0), time.Second)
	require.Empty(t, s.Seen)
	require.Zero(t, s.bytes)
	for i := 0; i < 20; i++ {
		s.Remember(strings.Repeat("x", 1<<20)+fmt.Sprint(i), int64(i))
	}
	require.LessOrEqual(t, s.bytes, MaxSeenBytes)
	require.Less(t, len(s.Seen), 20)
}

func TestStateLegacyRoundTripAndInvalidFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	legacy := `{"watermark":"2026-11-03T05:00:00Z","seen":{"time\u0000id":7,"quote\"newline\n":9}}`
	require.NoError(t, os.WriteFile(p, []byte(legacy), 0o600))
	s, err := LoadState(p)
	require.NoError(t, err)
	require.Len(t, s.order, 2)
	s.Remember("next", 10)
	require.NoError(t, SaveState(p, s))
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	var decoded State
	require.NoError(t, json.Unmarshal(data, &decoded))
	assert.Equal(t, s.Seen, decoded.Seen)
	assert.Equal(t, s.Watermark, decoded.Watermark)
	loaded, err := LoadState(p)
	require.NoError(t, err)
	loaded.Prune(time.Unix(11, 0), time.Second)
	require.NotContains(t, loaded.Seen, "time\x00id")
	require.NoError(t, os.WriteFile(p, []byte(`{"watermark":"2026-11-03T05:00:00Z","seen":{"partial":1`), 0o600))
	failed, err := LoadState(p)
	require.Error(t, err)
	require.True(t, failed.Watermark.IsZero())
	require.Empty(t, failed.Seen)
}

func TestLoadStateRetainsOnlyBoundedLegacyKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	f, err := os.Create(p)
	require.NoError(t, err)
	_, err = f.WriteString(`{"seen":{`)
	require.NoError(t, err)
	for i := 0; i < MaxSeenEntries+10; i++ {
		if i > 0 {
			_, _ = f.WriteString(",")
		}
		_, err = fmt.Fprintf(f, `"%d":%d`, i, i)
		require.NoError(t, err)
	}
	_, err = f.WriteString(`}}`)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	s, err := LoadState(p)
	require.NoError(t, err)
	require.Len(t, s.Seen, MaxSeenEntries)
	require.Equal(t, uint64(10), s.Evicted)
	require.NotContains(t, s.Seen, "0")
	require.Contains(t, s.Seen, fmt.Sprint(MaxSeenEntries+9))
}
