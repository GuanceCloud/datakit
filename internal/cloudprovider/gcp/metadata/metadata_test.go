// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package metadata

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMetadataRejectsOversizeAndHidesErrorBody(t *testing.T) {
	for _, code := range []int{200, 503} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			_, _ = io.WriteString(w, strings.Repeat("secret", 12000))
		}))
		client := NewClientWithHTTP(srv.URL, srv.Client())
		value, err := client.get(context.Background(), projectIDPath)
		srv.Close()
		require.Error(t, err)
		require.Empty(t, value)
		require.NotContains(t, err.Error(), "secret")
	}
}
