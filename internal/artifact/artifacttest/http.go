// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package artifacttest

import (
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"testing"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
)

// SignedHandler adds signed sidecars to existing static HTTP test fixtures.
// Metadata requests invoke next with X-Test-Artifact-Metadata set to 1 so that
// fixture request counters can distinguish them from artifact downloads.
func SignedHandler(tb testing.TB, next http.Handler, identity func(string, []byte) artifact.Identity) http.Handler {
	tb.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		suffix := ""
		for _, candidate := range []string{artifact.SignatureSuffix, artifact.ManifestSuffix} {
			if strings.HasSuffix(r.URL.Path, candidate) {
				suffix = candidate
				break
			}
		}
		if suffix == "" {
			next.ServeHTTP(w, r)
			return
		}
		request := r.Clone(r.Context())
		request.URL.Path = strings.TrimSuffix(request.URL.Path, suffix)
		request.Header.Set("X-Test-Artifact-Metadata", "1")
		recorder := httptest.NewRecorder()
		next.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			w.WriteHeader(recorder.Code)
			return
		}
		name := path.Base(request.URL.Path)
		want := identity(name, recorder.Body.Bytes())
		if want.Kind == "" {
			http.NotFound(w, r)
			return
		}
		want.Name = name
		data, signature := Sign(tb, recorder.Body.Bytes(), want)
		if suffix == artifact.SignatureSuffix {
			data = signature
		}
		_, _ = w.Write(data)
	})
}
