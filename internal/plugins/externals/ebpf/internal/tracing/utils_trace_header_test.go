package tracing

import (
	"net/http"
	"reflect"
	"testing"
)

func TestCanonicalHTTPTraceHeadersPreserveLegacyParsing(t *testing.T) {
	for _, fields := range []map[string]string{
		{}, {"x-datadog-trace-id": "123", "x-datadog-parent-id": "456"},
		{"x-datadog-trace-id": "123", "x-datadog-sampling-priority": ""},
		{"x-datadog-trace-id": "123", "x-datadog-sampling-priority": "0"},
		{"x-datadog-trace-id": "123", "x-datadog-sampling-priority": "1"},
		{"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		{"x-datadog-trace-id": "123", "traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
	} {
		header := http.Header{}
		for key, value := range fields {
			header.Set(key, value)
		}
		s1, h1, t1, p1 := GetTraceInfo(fields)
		s2, h2, t2, p2 := GetHTTPTraceInfo(header)
		if s1 != s2 || h1 != h2 || !reflect.DeepEqual(t1, t2) || p1 != p2 {
			t.Fatalf("canonical headers changed legacy result: %v", fields)
		}
	}
}
