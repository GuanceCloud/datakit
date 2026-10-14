//go:build linux
// +build linux

package protodec

import (
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/internal/l7flow/comm"
)

func TestNormalizeHTTPHost(t *testing.T) {
	tcases := []struct {
		name string
		in   string
		want string
	}{
		{name: "domain", in: "API.Example.COM", want: "api.example.com"},
		{name: "domain with port", in: "api.example.com:8443", want: "api.example.com"},
		{name: "domain with trailing dot", in: "api.example.com.", want: "api.example.com"},
		{name: "service domain", in: "api-service.default.svc.cluster.local", want: "api-service.default.svc.cluster.local"},
		{name: "truncated label", in: "openapi.excp-", want: ""},
		{name: "label starts with hyphen", in: "openapi.-excp.example", want: ""},
		{name: "empty label", in: "openapi..example", want: ""},
		{name: "invalid port", in: "api.example.com:http", want: ""},
		{name: "ipv4", in: "10.0.0.1:8080", want: ""},
		{name: "ipv6", in: "[2001:db8::1]:443", want: ""},
	}

	for _, tc := range tcases {
		t.Run(tc.name, func(t *testing.T) {
			if got := normalizeHTTPHost(tc.in); got != tc.want {
				t.Fatalf("normalizeHTTPHost(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDecodedHTTPRequestHost(t *testing.T) {
	cases := []struct{ name, payload, want string }{
		{"absolute form", "GET http://api.example.com:8080/demo?q=1 HTTP/1.1\r\nUser-Agent: curl/8.0\r\n\r\n", "api.example.com"},
		{"incomplete line", "GET http://openapi.excp-can-dao.epay/api HTTP/1.", ""},
		{"truncated absolute form", "GET http://openapi.excp-", ""},
		{"valid absolute authority without path", "GET http://api.example HTTP/1.1\r\n\r\n", "api.example"},
		{"absolute authority overrides Host", "GET http://api.example.com HTTP/1.1\r\nHost: other.example.com\r\n\r\n", "api.example.com"},
		{"relative target uses Host", "GET /api HTTP/1.1\r\nhost: openapi.excp-can-dao.epay\r\n\r\n", "openapi.excp-can-dao.epay"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := &httpDecPipe{}
			protocolEvent(dec, comm.NICDEgress, []byte(tc.payload), 1)
			var got string
			if dec.inf != nil {
				got = dec.inf.host
			}
			if got != tc.want {
				t.Fatalf("decoded Host=%q want %q", got, tc.want)
			}
		})
	}
}

func TestNormalizedHTTPHostOwnsItsBacking(t *testing.T) {
	header := strings.Repeat("x", 32<<10) + "example.test"
	input := header[len(header)-len("example.test"):]
	host := normalizeHTTPHost(input)
	if host != "example.test" {
		t.Fatal(host)
	}
	begin := uintptr(unsafe.Pointer(unsafe.StringData(header)))
	pointer := uintptr(unsafe.Pointer(unsafe.StringData(host)))
	if pointer >= begin && pointer < begin+uintptr(len(header)) {
		t.Fatal("short hostname retained the full header backing")
	}
	runtime.KeepAlive(header)
}
