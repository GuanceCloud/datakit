// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package service

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	T "testing"
	"time"

	"github.com/kardianos/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

type scmTestProgram struct{}

func (*scmTestProgram) Start(service.Service) error { return nil }
func (*scmTestProgram) Stop(service.Service) error  { return nil }

// The copied test binary acts as an actual Windows service when started by SCM.
func TestWindowsServiceHelper(t *T.T) {
	if service.Interactive() {
		t.Skip("SCM helper only")
	}
	name := ""
	for _, arg := range os.Args {
		if strings.HasPrefix(arg, "-test.run=TestWindowsServiceHelper/") {
			name = strings.TrimPrefix(arg, "-test.run=TestWindowsServiceHelper/")
		}
	}
	require.True(t, strings.HasPrefix(name, "datakit-installer-test-"))
	s, err := service.New(&scmTestProgram{}, &service.Config{Name: name})
	require.NoError(t, err)
	require.NoError(t, s.Run())
}

func copySCMFixture(t *T.T, target string) {
	t.Helper()
	executable, err := os.Executable()
	require.NoError(t, err)
	from, err := os.Open(executable)
	require.NoError(t, err)
	defer from.Close() //nolint:errcheck
	require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o755))
	to, err := os.Create(target)
	require.NoError(t, err)
	_, copyErr := io.Copy(to, from)
	closeErr := to.Close()
	require.NoError(t, copyErr)
	require.NoError(t, closeErr)
}

func newSCMFixture(t *T.T) (service.Service, string, string) {
	t.Helper()
	if os.Getenv("DK_WINDOWS_SERVICE_TESTS") != "1" {
		t.Skip("set DK_WINDOWS_SERVICE_TESTS=1 to create isolated SCM test services")
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("real SCM lifecycle test requires an elevated administrator process")
	}
	name := fmt.Sprintf("datakit-installer-test-%d-%d", os.Getpid(), time.Now().UnixNano())
	path := filepath.Join(t.TempDir(), "测试服务 with spaces", "fixture.exe")
	copySCMFixture(t, path)
	s, err := service.New(&scmTestProgram{}, &service.Config{
		Name: name, DisplayName: name, Executable: path,
		Arguments: []string{"-test.run=TestWindowsServiceHelper/" + name},
		Option:    service.KeyValue{"StartType": "manual", "OnFailure": "noaction"},
	})
	require.NoError(t, err)
	s = WithPlatformLifecycle(s, name)
	t.Cleanup(func() { assert.NoError(t, DefaultLifecycle().Uninstall(s)) })
	return s, name, path
}

func TestWindowsSCMRepeatedLifecycle(t *T.T) {
	s, _, binary := newSCMFixture(t)
	for round := 1; round <= 4; round++ {
		require.NoError(t, DefaultLifecycle().Stop(s))
		// Replacing a real executable image succeeds only after its process exits.
		copySCMFixture(t, binary)
		require.NoError(t, DefaultLifecycle().Replace(s), "SCM install/reinstall round %d", round)
		require.NoError(t, s.Start(), "SCM start round %d", round)
		status, err := s.Status()
		require.NoError(t, err)
		assert.Equal(t, service.StatusRunning, status)
		t.Logf("actual SCM lifecycle round %d passed", round)
	}
	require.NoError(t, DefaultLifecycle().Uninstall(s))
	require.NoError(t, DefaultLifecycle().Uninstall(s), "repeated uninstall")
	require.NoError(t, DefaultLifecycle().Replace(s), "install after uninstall")
	require.NoError(t, s.Start())
}

func TestWindowsSCMHeldHandleRetry(t *T.T) {
	s, name, _ := newSCMFixture(t)
	require.NoError(t, DefaultLifecycle().Replace(s))
	m, err := mgr.Connect()
	require.NoError(t, err)
	defer m.Disconnect()
	held, err := m.OpenService(name)
	require.NoError(t, err)
	closed := false
	t.Cleanup(func() {
		if !closed {
			assert.NoError(t, held.Close())
		}
	})
	lc := Lifecycle{Timeout: 100 * time.Millisecond, PollInterval: 10 * time.Millisecond}
	require.ErrorContains(t, lc.Uninstall(s), "timed out waiting", "held handle delays DeleteService")
	require.NoError(t, held.Close())
	closed = true
	require.NoError(t, DefaultLifecycle().Replace(s), "retry after releasing service handle")
	require.NoError(t, s.Start())
}
