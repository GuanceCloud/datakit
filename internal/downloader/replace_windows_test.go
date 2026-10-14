// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package downloader

import (
	"os"
	"path/filepath"
	"strings"
	T "testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsReplaceLongPath(t *T.T) {
	file := filepath.Join(t.TempDir(), strings.Repeat("a", 100), strings.Repeat("b", 100), "datakit.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte("old"), 0o644))
	require.NoError(t, WriteFileAtomic(strings.NewReader("new"), file, 0o755))
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "new", string(data))
}
