// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux

package l7flow

import (
	"os"
	"strings"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/testuitls/lifecycle"
)

func TestNativeTLSLibraryRollbackDetachAndReattach(t *testing.T) {
	lifecycle.Prepare(t)
	before := lifecycle.Snapshot(t)
	runtime, _, err := NewHTTPFlowRuntime(nil, nil, func(int, []byte, *bpfutil.PerfStream, *bpfutil.Runtime) {}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Shutdown(); err != nil {
			t.Error(err)
		}
	})
	if err := runtime.StartRuntime(); err != nil {
		t.Fatal(err)
	}
	active := lifecycle.Snapshot(t)
	ssl := procwatch.LibraryTarget{Path: os.Getenv("DK_EBPF_TEST_LIBSSL"), UID: "lifecycle_ssl"}
	crypto := procwatch.LibraryTarget{Path: os.Getenv("DK_EBPF_TEST_LIBCRYPTO"), UID: "lifecycle_crypto"}
	if ssl.Path == "" || crypto.Path == "" {
		t.Fatal("explicit OpenSSL library paths required")
	}
	// The symbol exists in the real ELF, but the second BPF program does not.
	// This forces failure after the first hook was actually registered.
	broken := procwatch.NewLibraryAttachFunc(runtime, []string{"uprobe__SSL_read", "missing__SSL_read"}, nil)
	if err := broken(ssl); err == nil {
		t.Fatal("partially attached library reported success")
	}
	lifecycle.AssertRestored(t, active)
	attachSSL := procwatch.NewLibraryAttachFunc(runtime, libSSLRequired, libSSLOptional)
	attachCrypto := procwatch.NewLibraryAttachFunc(runtime, libcryptoSection, nil)
	detachSSL := procwatch.NewDetachFunc(runtime, libSSLSection)
	detachCrypto := procwatch.NewDetachFunc(runtime, libcryptoSection)
	for range 2 {
		if err := attachSSL(ssl); err != nil {
			t.Fatal(err)
		}
		if err := attachCrypto(crypto); err != nil {
			t.Fatal(err)
		}
		attached := lifecycle.Snapshot(t)
		if !strings.Contains(attached.Events, "/SSL_read ") || !strings.Contains(attached.Events, "/BIO_new_socket ") {
			t.Fatal("real TLS entry/return hooks were not registered")
		}
		if err := attachSSL(ssl); err != nil {
			t.Fatal(err)
		}
		lifecycle.AssertRestored(t, attached) // Repeat discovery must reuse hooks.
		if err := detachSSL(ssl); err != nil {
			t.Fatal(err)
		}
		if err := detachCrypto(crypto); err != nil {
			t.Fatal(err)
		}
		lifecycle.AssertRestored(t, active)
	}
	if err := runtime.Shutdown(); err != nil {
		t.Fatal(err)
	}
	lifecycle.AssertRestored(t, before)
	t.Log("real HTTP/TLS runtime: partial attach rolled back; TLS groups reused, detached and reattached; all resources restored")
}
