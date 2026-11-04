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

func TestMissingSessionCookiesRejectProtectedRoutes(t *testing.T) {
	requests := 0
	withConsoleServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		_, _ = w.Write([]byte(`{"success":true,"code":200}`))
	})
	router := gin.New()
	require.NoError(t, setupRouter(router))
	for _, route := range []string{"/api/datakitaix/list", "/api/datakit/list", "/api/console/currentWorkspace", "/api/console/accountPermissions"} {
		for _, cookies := range [][]*http.Cookie{
			nil,
			{{Name: cookieFrontToken, Value: "token"}},
			{{Name: cookieWorkspaceUUID, Value: "workspace"}},
			{{Name: cookieFrontToken, Value: ""}, {Name: cookieWorkspaceUUID, Value: "workspace"}},
		} {
			req := httptest.NewRequest(http.MethodGet, route, nil)
			for _, cookie := range cookies {
				req.AddCookie(cookie)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			response := decodeDCAResponse(t, rec.Body.String())
			require.False(t, response.Success)
			require.EqualValues(t, http.StatusUnauthorized, response.Code)
			require.Equal(t, "session.expired", response.ErrorCode)
		}
	}
	require.Zero(t, requests, "missing browser credentials must not reach the upstream API")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/console/logout", nil))
	require.True(t, decodeDCAResponse(t, rec.Body.String()).Success)
}

func TestAuthSeparatesExpiredSessionsFromForbiddenAndServiceErrors(t *testing.T) {
	for _, test := range []struct {
		name, body, errorCode string
		code                  int
	}{
		{"expired", `{"success":false,"code":401,"errorCode":"auth.failed"}`, "session.expired", 401},
		{"expired-console-token", `{"success":false,"code":400,"errorCode":"ft.AuthTokenFailed"}`, "session.expired", 401},
		{"forbidden", `{"success":false,"code":403,"errorCode":"ft.Forbidden"}`, "ft.Forbidden", 403},
		{"service-error", `{"success":false,"code":503,"errorCode":"service.unavailable"}`, "service.unavailable", 503},
	} {
		t.Run(test.name, func(t *testing.T) {
			withConsoleServer(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(test.body))
			})
			router := gin.New()
			router.GET("/protected", auth, func(c *gin.Context) { t.Error("failed authentication reached handler") })
			req := httptest.NewRequest(http.MethodGet, "/protected", nil)
			req.AddCookie(&http.Cookie{Name: cookieFrontToken, Value: "token"})
			req.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: "workspace"})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			response := decodeDCAResponse(t, rec.Body.String())
			require.EqualValues(t, test.code, response.Code)
			require.Equal(t, test.errorCode, response.ErrorCode)
			require.Empty(t, rec.Result().Cookies(), "failed validation must not renew credentials")
		})
	}
}

func requireSessionCookies(t *testing.T, rec *httptest.ResponseRecorder, token, workspace string) {
	t.Helper()
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 2)
	want := map[string]string{cookieFrontToken: token, cookieWorkspaceUUID: workspace}
	for _, cookie := range cookies {
		require.Equal(t, want[cookie.Name], cookie.Value)
		require.Equal(t, sessionCookieMaxAge, cookie.MaxAge)
		require.Equal(t, "/", cookie.Path)
		require.True(t, cookie.HttpOnly)
		delete(want, cookie.Name)
	}
	require.Empty(t, want)
}

func TestVerifiedSessionRenewsBrowserCookies(t *testing.T) {
	withConsoleServer(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "token", r.Header.Get("X-FT-Auth-Token"))
		require.Equal(t, "workspace", r.Header.Get("X-Workspace-Uuid"))
		_, _ = w.Write([]byte(`{"success":true,"code":200,"content":{"permissions":[]}}`))
	})
	router := gin.New()
	router.GET("/protected", auth, func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	router.GET("/permissions", sessionCookieHandler, consoleHandler(accountPermissionsPath))
	for _, route := range []string{"/protected", "/permissions"} {
		for attempt := 0; attempt < 2; attempt++ {
			req := httptest.NewRequest(http.MethodGet, route, nil)
			req.AddCookie(&http.Cookie{Name: cookieFrontToken, Value: "token"})
			req.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: "workspace"})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code)
			requireSessionCookies(t, rec, "token", "workspace")
		}
	}
}

func TestConsolePermissionsDoesNotRenewUnverifiedCookies(t *testing.T) {
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"expired", `{"success":false,"code":401}`, http.StatusOK},
		{"service-error", `{"success":false,"code":503}`, http.StatusOK},
		{"invalid-json", `{broken`, http.StatusOK},
		{"invalid-code", `{"success":true,"code":503}`, http.StatusOK},
		{"http-error", `{"success":true,"code":200}`, http.StatusServiceUnavailable},
	} {
		t.Run(test.name, func(t *testing.T) {
			withConsoleServer(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			})
			ctx, rec := newGinTestContext(http.MethodGet, "/api/console/accountPermissions", nil)
			ctx.Request.AddCookie(&http.Cookie{Name: cookieFrontToken, Value: "token"})
			ctx.Request.AddCookie(&http.Cookie{Name: cookieWorkspaceUUID, Value: "workspace"})
			consoleHandler(accountPermissionsPath)(ctx)
			require.Equal(t, test.body, rec.Body.String())
			require.Empty(t, rec.Result().Cookies())
		})
	}
}
