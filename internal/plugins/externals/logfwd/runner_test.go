// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package logfwd

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/tailer"
)

func TestSidecarSkipsFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	require.NoError(t, syscall.Mkfifo(path, 0o600))
	opts := buildTailerOptions(context.Background(), &logConfig{Type: "file", Source: "test"}, nil)
	done := make(chan error, 1)
	go func() {
		_, err := tailer.NewTailerSingle(path, opts...)
		done <- err
	}()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "not a regular log file")
	case <-time.After(2 * time.Second):
		f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
		require.NoError(t, err)
		<-done
		require.NoError(t, f.Close())
		t.Fatal("opening a FIFO waited for a writer")
	}
}
