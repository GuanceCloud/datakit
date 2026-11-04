// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	dk "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func TestCollectorConfigCreateUpdateDeleteWithRevisions(t *testing.T) {
	root, _, data, _ := setupDCAActionTestDirs(t)
	oldData := dk.DataDir
	dk.DataDir = data
	t.Cleanup(func() { dk.DataDir = oldData })
	p := ws.CollectorConfigRequest{Operation: "create", Input: "cpu", FileName: "automation.conf", Content: "[[inputs.cpu]]\n  percpu = true\n"}
	created, err := manageCollectorConfig(p)
	require.Nil(t, err)
	require.NotEmpty(t, created.Revision)
	_, err = manageCollectorConfig(p)
	require.Equal(t, 409, err.Code)
	read, err := manageCollectorConfig(ws.CollectorConfigRequest{Operation: "read", Input: p.Input, FileName: p.FileName})
	require.Nil(t, err)
	require.Equal(t, p.Content, read.Content)
	require.Equal(t, created.Revision, read.Revision)
	p.Operation = "update"
	p.Content = "[[inputs.cpu]]\n  percpu = false\n"
	p.Revision = created.Revision
	updated, err := manageCollectorConfig(p)
	require.Nil(t, err)
	require.NotEqual(t, created.Revision, updated.Revision)
	_, err = manageCollectorConfig(p)
	require.Equal(t, 409, err.Code)
	backups, fileErr := filepath.Glob(filepath.Join(data, "dca", "config-backups", "*.bak"))
	require.NoError(t, fileErr)
	require.Len(t, backups, 1)
	backup, fileErr := os.ReadFile(backups[0])
	require.NoError(t, fileErr)
	require.Equal(t, read.Content, string(backup))
	p.Operation = "delete"
	p.Content = ""
	p.Revision = updated.Revision
	_, err = manageCollectorConfig(p)
	require.Nil(t, err)
	_, fileErr = os.Stat(filepath.Join(root, "cpu", "automation.conf"))
	require.True(t, os.IsNotExist(fileErr))
	_, err = manageCollectorConfig(p)
	require.Equal(t, 404, err.Code)
	// An update cannot silently recreate a deleted configuration.
	p.Operation = "update"
	p.Content = "[[inputs.cpu]]"
	_, err = manageCollectorConfig(p)
	require.Equal(t, 404, err.Code)
}

func TestCollectorConfigRejectsInvalidScopeAndSymlinks(t *testing.T) {
	instance := setupDCAActionTestDatakit(t)
	root := instance.ConfdDir
	for _, p := range []ws.CollectorConfigRequest{
		{Operation: "create", Input: "../cpu", FileName: "x.conf", Content: "[[inputs.cpu]]"},
		{Operation: "create", Input: "cpu", FileName: "../datakit.conf", Content: "[[inputs.cpu]]"},
		{Operation: "create", Input: "cpu", FileName: `..\datakit.conf`, Content: "[[inputs.cpu]]"},
		{Operation: "create", Input: "cpu", FileName: "x.conf", Content: "[[inputs.mem]]"},
		{Operation: "create", Input: "cpu", FileName: "x.conf", Content: "[[inputs.cpu]]\n[[inputs.mem]]"},
		{Operation: "create", Input: "cpu", FileName: "x.conf", Content: "["},
		{Operation: "update", Input: "cpu", FileName: "x.conf", Content: "[[inputs.cpu]]"},
	} {
		_, err := manageCollectorConfig(p)
		require.NotNil(t, err)
		require.Equal(t, 400, err.Code)
	}
	out := t.TempDir()
	if err := os.Symlink(out, filepath.Join(root, "cpu")); err != nil {
		t.Skipf("symlinks unavailable: %s", err)
	}
	_, err := manageCollectorConfig(ws.CollectorConfigRequest{Operation: "create", Input: "cpu", FileName: "x.conf", Content: "[[inputs.cpu]]"})
	require.NotNil(t, err)
	require.Equal(t, 400, err.Code)
	entries, fileErr := os.ReadDir(out)
	require.NoError(t, fileErr)
	require.Empty(t, entries)
}

func TestCollectorConfigConcurrentCreateNeverOverwrites(t *testing.T) {
	setupDCAActionTestDirs(t)
	var group sync.WaitGroup
	results := make(chan *ws.ResponseError, 2)
	for i := 0; i < 2; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			_, err := manageCollectorConfig(ws.CollectorConfigRequest{Operation: "create", Input: "cpu", FileName: "x.conf", Content: "[[inputs.cpu]]"})
			results <- err
		}()
	}
	group.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		if err == nil {
			successes++
		} else if err.Code == 409 {
			conflicts++
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, conflicts)
}
