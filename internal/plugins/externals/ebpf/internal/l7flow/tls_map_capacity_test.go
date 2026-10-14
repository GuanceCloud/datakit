//go:build linux

package l7flow

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestDisabledTLSKeepsPlaintextStateCapacity(t *testing.T) {
	t.Setenv(apiflowArgMapMaxEntriesEnv, "4096")
	t.Setenv(apiflowSKMapMaxEntriesEnv, "8192")
	t.Setenv(apiflowProtocolFilterMapMaxEntriesEnv, "16384")
	enabled, disabled := apiflowMapMaxEntries(true), apiflowMapMaxEntries(false)
	for _, name := range []string{mapAPIFlowSSLReadArgs, mapAPIFlowSSLSetFDArgs, mapAPIFlowBIONewSocketArgs, mapAPIFlowSSLContextSockFD, mapAPIFlowSSLBIOFD} {
		if disabled[name] != 1 || enabled[name] <= 1 {
			t.Fatal("TLS capacity not conditional", name, enabled[name], disabled[name])
		}
	}
	for _, name := range []string{mapAPIFlowSKInfo, mapAPIFlowSyscallRWArg, mapAPIFlowSyscallRWVArg, mapAPIFlowSyscallSendfileArg, mapAPIFlowProtocolFilter, "mp_connect_sk", "mp_socket_io_order"} {
		if disabled[name] != enabled[name] {
			t.Fatal("plaintext capacity reduced", name)
		}
	}
	if enabled[mapAPIFlowSSLSetFDArgs] != 4096 {
		t.Fatal("set-fd arguments ignored configured budget")
	}
}

func TestNativeDisabledTLSMapAllocation(t *testing.T) {
	if os.Getenv("DK_EBPF_NATIVE_TEST") != "1" {
		t.Skip("isolated native VM only")
	}
	var totals [2]uint64
	for index, tls := range []bool{true, false} {
		runtime, tracker, err := NewHTTPFlowRuntime(nil, nil, nil, tls)
		if err != nil {
			t.Fatal("load runtime", tls, err)
		}
		if (tracker != nil) != tls {
			t.Fatal("unexpected TLS tracker")
		}
		for _, name := range []string{mapAPIFlowSSLReadArgs, mapAPIFlowSSLSetFDArgs, mapAPIFlowBIONewSocketArgs, mapAPIFlowSSLContextSockFD, mapAPIFlowSSLBIOFD} {
			m, err := runtime.LookupMap(name)
			if err != nil {
				runtime.Shutdown()
				t.Fatal(err)
			}
			info, err := m.Info()
			if err != nil {
				runtime.Shutdown()
				t.Fatal(err)
			}
			if !tls && info.MaxEntries != 1 || tls && info.MaxEntries <= 1 {
				runtime.Shutdown()
				t.Fatal("actual map capacity", name, info.MaxEntries)
			}
			raw, err := os.ReadFile(fmt.Sprintf("/proc/self/fdinfo/%d", m.FD()))
			if err != nil {
				runtime.Shutdown()
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(raw), "\n") {
				if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "memlock:" {
					value, err := strconv.ParseUint(fields[1], 10, 64)
					if err != nil {
						runtime.Shutdown()
						t.Fatal(err)
					}
					totals[index] += value
				}
			}
		}
		if err := runtime.Shutdown(); err != nil {
			t.Fatal(err)
		}
	}
	if totals[0] > 0 && totals[1] >= totals[0] {
		t.Fatal("kernel map memory did not fall", totals)
	}
	t.Logf("TLS map memlock bytes: enabled=%d disabled=%d; not collector RSS", totals[0], totals[1])
}
