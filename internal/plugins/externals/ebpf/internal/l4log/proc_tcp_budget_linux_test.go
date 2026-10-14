//go:build linux

package l4log

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/bpfutil"
)

const testTCPHeader = "sl local_address rem_address st tx_queue rx_queue\n"
const testTCPListener = "0: 00000000:0050 00000000:0000 0A 00000000:00000000\n"
const testTCPEstablished = "1: 0100007F:1F90 00000000:0000 01 00000000:00000000\n"

func TestProcTCPRejectsMalformedAndIncompleteRows(t *testing.T) {
	for _, row := range []string{"0: 00000000:0 00000000:0000 0A", "0: ZZ000000:0050 00000000:0000 0A", "0: 00000000:0050", "0: 00000000:0050 00000000:0000 XX"} {
		if _, err := parseTCPStFromReader(strings.NewReader(testTCPHeader+row), false, true); err == nil {
			t.Fatalf("malformed row accepted: %q", row)
		}
	}
	if _, err := parseTCPStFromReader(strings.NewReader(""), false, true); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("empty snapshot accepted", err)
	}
	for _, endpoint := range []string{"1", "1:", "0100007F:1", "00000000000000000000000000000000:0050"} {
		if _, ok := parseTCPSt("0: "+endpoint+" 00000000:0000 0A", false, false); ok {
			t.Fatalf("bad IPv4 endpoint accepted: %q", endpoint)
		}
	}
}

func TestProcTCPLimitsAndCompleteFamilyPublication(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("tcp", testTCPHeader+testTCPListener)
	write("tcp6", testTCPHeader+"malformed\n")
	info := newNsInf("1")
	if info.portListenAt(root) {
		t.Fatal("partial address families accepted as complete")
	}
	write("tcp6", testTCPHeader)
	if !info.portListenAt(root) || len(info.portInf) != 1 {
		t.Fatal("prior failed attempt hid a valid listener", info.err, info.portInf)
	}
	if err := os.Remove(filepath.Join(root, "tcp6")); err != nil {
		t.Fatal(err)
	}
	if !info.portListenAt(root) || len(info.portInf) != 1 {
		t.Fatal("IPv6-disabled kernel rejected", info.err)
	}
	write("tcp", testTCPHeader+strings.Repeat(testTCPEstablished, procTCPReadBudget/len(testTCPEstablished)+1))
	if ports, err := parseTCPStFromFile(filepath.Join(root, "tcp"), false, true); !errors.Is(err, bpfutil.ErrFileReadBudget) || ports != nil {
		t.Fatal("oversized table accepted", len(ports), err)
	}
}

func TestPortListenSnapshotExpiresAndSameContentRefreshes(t *testing.T) {
	ports := &portListen{}
	entries := []*tcpPortInf{{IP: "0.0.0.0", Port: 80, St: string(TCPListen)}}
	ports.Update("1", entries)
	ports.portListen["1"].updatedAt = time.Now().Add(-time.Minute)
	if got := ports.Query("1", &PMeta{SrcPort: 80}, false, true); got != directionUnknown {
		t.Fatal("expired listener used", got)
	}
	if ports.Update("1", entries) {
		t.Fatal("same content rebuilt listener index")
	}
	if got := ports.Query("1", &PMeta{SrcPort: 80}, false, true); got != directionIncoming {
		t.Fatal("same content did not refresh", got)
	}
}

func BenchmarkProcTCPListenFiltering(b *testing.B) {
	data := testTCPHeader + strings.Repeat(testTCPEstablished, 10000) + testTCPListener
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		rows, err := parseTCPStFromReader(strings.NewReader(data), false, true)
		if err != nil || len(rows) != 1 {
			b.Fatal(len(rows), err)
		}
	}
}
