// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	T "testing"

	"github.com/stretchr/testify/require"
)

func TestOfflineArchiveValidationLimit(t *T.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range []string{"one", "two"} {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: 512}))
		_, err := tw.Write(make([]byte, 512))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	archive := buf.Bytes()
	t.Run("exact limit", func(t *T.T) {
		require.NoError(t, inspectOfflineArchive("data.tar.gz", bytes.NewReader(archive), map[string]bool{}, int64(len(archive))))
	})
	t.Run("oversized entry", func(t *T.T) {
		err := inspectOfflineArchive("data.tar.gz", bytes.NewReader(archive), map[string]bool{}, 600)
		require.ErrorContains(t, err, "exceeds 600 bytes")
	})
	t.Run("total archive limit", func(t *T.T) {
		err := inspectOfflineArchive("data.tar.gz", bytes.NewReader(archive), map[string]bool{}, 1600)
		require.ErrorContains(t, err, "exceeds 1600 bytes")
	})
	t.Run("padding after tar EOF", func(t *T.T) {
		padded := append(append([]byte(nil), archive...), make([]byte, 128)...)
		err := inspectOfflineArchive("data.tar.gz", bytes.NewReader(padded), map[string]bool{}, int64(len(archive)))
		require.ErrorContains(t, err, "exceeds")
	})
}

func TestOfflineArchiveValidatesGzipFooter(t *T.T) {
	for _, corruption := range []string{"checksum", "truncated footer"} {
		t.Run(corruption, func(t *T.T) {
			path := writeOfflineArchive(t, filepath.Join(t.TempDir(), "data.tar.gz"), "resource", "data")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			if corruption == "checksum" {
				data[len(data)-8] ^= 0xff
			} else {
				data = data[:len(data)-4]
			}
			require.NoError(t, os.WriteFile(path, data, 0o644))
			require.Error(t, inspectOfflineFile(path, map[string]bool{}))
		})
	}
}
