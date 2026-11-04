// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestBrowserURLsKeepInternalAPISeparateFromPublicLogin(t *testing.T) {
	oldAPI, oldWeb := consoleAPIURL, consoleWebURL
	t.Cleanup(func() { consoleAPIURL, consoleWebURL = oldAPI, oldWeb })
	consoleAPIURL = "http://console-api.namespace.svc:5000"
	for _, web := range []string{"https://console.guance.com", "https://console.truewatch.com"} {
		consoleWebURL = web
		require.NoError(t, validateBrowserURLs(&ServerOptions{}))
		ctx, rec := newGinTestContext(http.MethodGet, "/console/dca", nil)
		browserLoginHandler("")(ctx)
		require.Equal(t, web+"/integration/dca", rec.Header().Get("Location"))
		publicLogin := "https://public.customer.example/observability/integration/dca?w=wksp_test"
		require.NoError(t, validateBrowserURLs(&ServerOptions{LoginURL: publicLogin}))
		ctx, rec = newGinTestContext(http.MethodGet, "/console/dca", nil)
		browserLoginHandler(publicLogin)(ctx)
		require.Equal(t, publicLogin, rec.Header().Get("Location"))
		require.Equal(t, "http://console-api.namespace.svc:5000/api/v1/account/current", getConsoleAPIURL("/account/current"))
	}
}

func TestDocumentationRedirectForBothBrandsAndPrivateRoot(t *testing.T) {
	for _, custom := range []string{"", "https://docs.private.example/observability/"} {
		require.NoError(t, validateBrowserURLs(&ServerOptions{DocURL: custom}))
		router := gin.New()
		router.GET("/docs/:brand/*path", documentRedirectHandler(custom))
		for _, brand := range []string{"guance", "truewatch"} {
			for _, path := range []string{"datakit/dca", "integrations/cpu/", "management/overall-blacklist/"} {
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/docs/"+brand+"/"+path, nil))
				require.Equal(t, http.StatusTemporaryRedirect, rec.Code)
				base := "https://docs." + brand + ".com/"
				if custom != "" {
					base = custom
				}
				require.Equal(t, base+path, rec.Header().Get("Location"))
			}
		}
	}
}

func TestBrowserURLValidation(t *testing.T) {
	for _, value := range []string{"javascript:alert(1)", "//evil.example", "https://user:secret@example.com", "://invalid"} {
		require.Error(t, validateBrowserURLs(&ServerOptions{LoginURL: value}))
		require.Error(t, validateBrowserURLs(&ServerOptions{DocURL: value}))
	}
	require.Error(t, validateBrowserURLs(&ServerOptions{DocURL: "https://docs.example/?secret=key"}))
}
