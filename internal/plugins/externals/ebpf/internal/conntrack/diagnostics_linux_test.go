//go:build linux
// +build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package conntrack

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNATDiagnosticsRequestBounds(t *testing.T) {
	for _, item := range []struct {
		method, path string
		status       int
	}{
		{http.MethodGet, "/debug/conntrack?limit=0", http.StatusBadRequest},
		{http.MethodGet, "/debug/conntrack?limit=129", http.StatusBadRequest},
		{http.MethodGet, "/debug/conntrack?port=65536", http.StatusBadRequest},
		{http.MethodPost, "/debug/conntrack", http.StatusMethodNotAllowed},
	} {
		writer := httptest.NewRecorder()
		ServeDiagnostics(writer, httptest.NewRequest(item.method, item.path, nil))
		if writer.Code != item.status {
			t.Fatalf("%s: status=%d", item.path, writer.Code)
		}
	}
}
