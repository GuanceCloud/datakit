// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package downloader

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	T "testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnsignedResourceRejectsWindowsJunction(t *T.T) {
	dir, outside := t.TempDir(), t.TempDir()
	junction := filepath.Join(dir, "data")
	output, err := exec.Command("cmd", "/c", "mklink", "/J", junction, outside).CombinedOutput()
	require.NoError(t, err, "%s", output)
	t.Cleanup(func() { _ = os.Remove(junction) })
	target := filepath.Join(outside, "resource")
	require.NoError(t, os.WriteFile(target, []byte("preserve"), 0o644))
	payload := makeTarGz(t, "data/resource", 0o644, []byte("replacement")).Bytes()
	require.ErrorContains(t, ExtractResources(bytes.NewReader(payload), dir, "data"), "resource directory")
	content, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "preserve", string(content))
}

func TestWindowsReplaceLongPath(t *T.T) {
	file := filepath.Join(t.TempDir(), strings.Repeat("a", 100), strings.Repeat("b", 100), "datakit.exe")
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte("old"), 0o644))
	require.NoError(t, WriteFileAtomic(strings.NewReader("new"), file, 0o755))
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "new", string(data))
}
