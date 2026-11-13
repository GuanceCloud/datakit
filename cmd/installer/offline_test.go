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

	"github.com/kardianos/service"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact/artifacttest"
)

func TestOfflineArchiveValidationLimit(t *T.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range []string{"data/one", "data/two"} {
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
	artifacttest.Trust(t)
	for _, corruption := range []string{"checksum", "truncated footer"} {
		t.Run(corruption, func(t *T.T) {
			path := writeOfflineArchive(t, filepath.Join(t.TempDir(), "data.tar.gz"), "data/resource", "data")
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

func TestOfflineTamperingDoesNotStopService(t *T.T) {
	dir := setupOfflineInstall(t)
	file := writeOfflineArchive(t, filepath.Join(dir, "datakit.tar.gz"), "datakit", "new")
	args.FlagSrc = file
	require.NoError(t, os.WriteFile(file, []byte("tampered package"), 0o600))
	svc := &offlineInstallService{status: service.StatusRunning}
	require.Error(t, prepareInstall(svc))
	require.Zero(t, svc.stopCalls)
}

func TestUnsignedOfflineResources(t *T.T) {
	dir := setupOfflineInstall(t)
	for _, name := range []string{"data.tar.gz", "datakit-apm-inject-linux-arm64.tar.gz"} {
		source := writeOfflineArchive(t, filepath.Join(dir, name), "data/resource.txt", "resource")
		require.NoError(t, inspectOfflineFile(source, map[string]bool{}))
		require.NoError(t, extractOfflineFile(source))
	}
	// Renaming a program archive to data.tar.gz must not bypass verification.
	source := writeOfflineArchive(t, filepath.Join(dir, "data.tar.gz"), "datakit", "unsigned program")
	args.FlagSrc = source
	svc := &offlineInstallService{status: service.StatusRunning}
	require.ErrorContains(t, prepareInstall(svc), "resource path")
	require.Zero(t, svc.stopCalls)
	require.ErrorContains(t, extractOfflineFile(source), "resource path")
	// Only APM archives routed to their dedicated directory may be unsigned.
	source = writeOfflineArchive(t, source, "externals/datakit-ebpf", "unsigned program")
	renamed := filepath.Join(dir, "datakit-apm-inject-other.tar.gz")
	require.NoError(t, os.Rename(source, renamed))
	require.Error(t, inspectOfflineFile(renamed, map[string]bool{}))
	require.Error(t, extractOfflineFile(renamed))
}
