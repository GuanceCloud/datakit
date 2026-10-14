//go:build linux

package conntrack

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/procwatch"
)

func TestDisappearedNamespaceDoesNotDiscardVerifiedPeers(t *testing.T) {
	root := t.TempDir()
	var handles []*os.File
	open := func(path string) (namespaceFile, error) {
		if path == "gone" {
			return namespaceFile{}, os.ErrNotExist
		}
		f, err := os.Open(root)
		if err != nil {
			return namespaceFile{}, err
		}
		handles = append(handles, f)
		id := uint32(1)
		if path == "live" {
			id = 2
		}
		if path == "changed" {
			id = 4
		}
		return namespaceFile{id: id, file: f}, nil
	}
	candidates := []procwatch.NetworkNamespace{{ID: 3, Path: "gone"}, {ID: 3, Path: "changed"}, {ID: 2, Path: "live"}}
	files, err := discoveredNamespaceFiles(context.Background(), root, candidates, open)
	if err != nil || len(files) != 2 || files[0].id != 1 || files[1].id != 2 {
		t.Fatal("unrelated namespace discarded", files, err)
	}
	closeNamespaces(files)
	for _, f := range handles {
		if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
			t.Fatal("namespace descriptor leaked", err)
		}
	}
	_, err = discoveredNamespaceFiles(context.Background(), root, nil, func(string) (namespaceFile, error) { return namespaceFile{}, os.ErrNotExist })
	if err == nil || !strings.Contains(err.Error(), "host network namespace unavailable") {
		t.Fatal("missing host namespace accepted", err)
	}
}
