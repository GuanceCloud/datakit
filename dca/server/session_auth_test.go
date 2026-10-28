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
	for _, route := range []string{"/api/datakit/list", "/api/console/currentWorkspace", "/api/console/accountPermissions"} {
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
		})
	}
}
