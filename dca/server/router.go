// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	tollbooth "github.com/didip/tollbooth/v6"
	"github.com/didip/tollbooth/v6/limiter"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

var (
	authLogoutPath         = "authLogout"
	workspaceListPath      = "workspaceList"
	currentAccountPath     = "currentAccount"
	accountPermissionsPath = "accountPermissions"
	changeWorkspacePath    = "changeWorkspace"
	currentWorkspacePath   = "currentWorkspace"
	datakitListPath        = "datakitList"
	getTokenByCodePath     = "getTokenByCode"
	frontTokenPath         = "frontToken"

	cookieWorkspaceUUID = "workspace_uuid"
	cookieFrontToken    = "front_token"
)

var (
	consoleWebURL = fmt.Sprintf("https://console.%s", datakit.BrandDomain)
	consoleAPIURL = fmt.Sprintf("https://console-api.%s", datakit.BrandDomain)
	staticBaseURL = fmt.Sprintf("https://static.%s", datakit.BrandDomain)
	dcaHTTPPort   = "80"
	ignoreAuthURI = []string{
		"/ws",
		"/console/dca",
		"/sso/login",
		"/login",
		"/metrics",
		"/api/console/logout",
	}

	consoleAPIInfo = map[string][2]string{
		authLogoutPath:         {http.MethodGet, "/auth-token/logout"},
		workspaceListPath:      {http.MethodGet, "/workspace/query_list"},
		currentAccountPath:     {http.MethodGet, "/account/current"},
		accountPermissionsPath: {http.MethodGet, "/workspace/account/permissions"},
		changeWorkspacePath:    {http.MethodPost, "/workspace/change"},
		currentWorkspacePath:   {http.MethodGet, "/workspace/current"},
		datakitListPath:        {http.MethodGet, "/datakit/list"},
		getTokenByCodePath:     {http.MethodGet, "/auth-token/get"},
		frontTokenPath:         {http.MethodGet, "/workspace/token/get"},
	}
)

var nlimiter = tollbooth.NewLimiter(1000, &limiter.ExpirableOptions{
	DefaultExpirationTTL: time.Second,
})

func limiterHandler(lmt *limiter.Limiter) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		h := newHandler(ctx)
		httpError := tollbooth.LimitByRequest(lmt, ctx.Writer, ctx.Request)
		if httpError != nil {
			h.fail(http.StatusTooManyRequests, "too.many.requests", "too many requests")
			ctx.Abort()
			return
		}

		ctx.Next()
	}
}

func collectRequestMetricsHandler() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		start := time.Now()
		api := ctx.FullPath()
		if api == "" {
			api = ctx.Request.URL.Path
		}
		method := ctx.Request.Method
		status := "unknown"
		defer func() {
			elapsed := time.Since(start).Seconds()

			apiElapsedVec.WithLabelValues(api, method, status).Observe(elapsed)
		}()

		ctx.Next()
		status = http.StatusText(ctx.Writer.Status())
	}
}

func setupRouter(router *gin.Engine, options ...*ServerOptions) error {
	var login, docs string
	var credentials agentCredentials
	if len(options) > 0 && options[0] != nil {
		login, docs = options[0].LoginURL, options[0].DocURL
		var err error
		credentials, err = loadAgentCredentials(options[0].AgentCredentialsFile)
		if err != nil {
			return err
		}
	}
	agentHandler := websocketHandler
	if credentials != nil {
		agentHandler = func(c *gin.Context) { handleAgentWebsocket(c, credentials) }
	}
	router.Use(gin.Recovery())
	router.GET("/ws", collectRequestMetricsHandler(), limiterHandler(nlimiter), agentHandler)

	apiRouter := router.Group("/api")
	apiRouter.Use(collectRequestMetricsHandler())
	apiRouter.GET("/lastDatakitVersion", getLastDatakitVersionHandler)
	apiRouter.GET("/lastDatakitVersions", getLastDatakitVersionsHandler)
	apiRouter.GET("/lastDatakitAIXVersion", getLastDatakitAIXVersionHandler)
	consoleRouter := apiRouter.Group("/console")
	datakitRouter := apiRouter.Group("/datakit")
	consoleRouter.POST("/logout", logoutHandler)
	consoleRouter.Use(sessionCookieHandler)

	consoleRouter.GET("/workspaceList", consoleHandler(workspaceListPath))
	consoleRouter.GET("/currentWorkspace", consoleHandler(currentWorkspacePath))
	consoleRouter.GET("/currentAccount", consoleHandler(currentAccountPath))
	consoleRouter.GET("/accountPermissions", consoleHandler(accountPermissionsPath))
	consoleRouter.POST("/changeWorkspace", consoleChangeWorkspaceHandler)

	datakitRouter.Use(auth)
	datakitRouter.GET("/ws/log", websocketLogHandler)
	datakitRouter.GET("/stats", datakitHandler(ws.GetDatakitStatsAction))
	datakitRouter.GET("/list", datakitListHandler)
	datakitRouter.GET("/listByID", datakitByIDHandler)
	datakitRouter.GET("/searchValue", datakitSearchValueHandler)
	datakitRouter.GET("/facets", datakitFacetsHandler)
	datakitRouter.GET("/selection", datakitSelectionHandler)
	datakitRouter.PUT("/reload", datakitHandler(ws.ReloadDatakitAction))
	datakitRouter.PUT("/restart", datakitHandler(ws.RestartDatakitAction))
	datakitRouter.POST("/upgrade", datakitHandler(ws.UpgradeDatakitAction))
	datakitRouter.POST("/operation/:type", datakitOperationHandler)

	// AIX shares the transport and handlers, but has a fixed, separate API scope.
	aixRouter := apiRouter.Group("/datakitaix")
	aixRouter.Use(aixAPIScope, auth)
	aixRouter.GET("/list", datakitListHandler)
	aixRouter.GET("/listByID", datakitByIDHandler)
	aixRouter.GET("/searchValue", datakitSearchValueHandler)
	aixRouter.GET("/facets", datakitFacetsHandler)
	aixRouter.POST("/operation/:type", datakitOperationHandler)
	aixRouter.PUT("/restart", datakitHandler(ws.RestartDatakitAction))
	aixRouter.POST("/upgrade", datakitHandler(ws.UpgradeDatakitAction))
	aixRouter.GET("/getConfig", datakitHandler(ws.GetDatakitConfigAction))
	aixRouter.POST("/saveConfig", datakitHandler(ws.SaveDatakitConfigAction))

	// config
	datakitRouter.GET("/getConfig", datakitHandler(ws.GetDatakitConfigAction))
	datakitRouter.POST("/saveConfig", datakitHandler(ws.SaveDatakitConfigAction))
	datakitRouter.DELETE("/deleteConfig", datakitHandler(ws.DeleteDatakitConfigAction))

	// Native SNMP profiles use dedicated YAML validation and restricted paths.
	datakitRouter.GET("/snmp/profiles", datakitHandler(ws.ListSNMPProfilesAction))
	datakitRouter.GET("/snmp/profiles/detail", datakitHandler(ws.GetSNMPProfileAction))
	datakitRouter.POST("/snmp/profiles", datakitHandler(ws.SaveSNMPProfileAction))
	datakitRouter.POST("/snmp/profiles/validate", datakitHandler(ws.ValidateSNMPProfileAction))
	datakitRouter.DELETE("/snmp/profiles", datakitHandler(ws.DeleteSNMPProfileAction))

	// pipeline
	datakitRouter.GET("/pipelines", datakitHandler(ws.GetDatakitPipelineAction))
	datakitRouter.GET("/pipelines/detail", datakitHandler(ws.GetDatakitPipelineDetailAction))
	datakitRouter.PATCH("/pipelines", datakitHandler(ws.PatchDatakitPipelineAction))
	datakitRouter.POST("/pipelines", datakitHandler(ws.CreateDatakitPipelineAction))
	datakitRouter.DELETE("/pipelines", datakitHandler(ws.DeleteDatakitPipelineAction))
	datakitRouter.POST("/pipelines/test", datakitHandler(ws.TestDatakitPipelineAction))

	// filter
	datakitRouter.GET("/filter", datakitHandler(ws.GetDatakitFilterAction))

	// log
	datakitRouter.GET("/log/page", datakitHandler(ws.GetDatakitLogPageAction))
	datakitRouter.GET("/log/download", datakitLogDownladHandler)

	router.GET("/sso/login", ssoLoginHandler)
	router.GET("/console/dca", browserLoginHandler(login))
	router.GET("/docs/:brand/*path", documentRedirectHandler(docs))

	router.StaticFile("/", "./public/index.html")
	router.Static("/public", "./public")
	router.NoRoute(func(ctx *gin.Context) {
		ctx.File("./public/index.html")
	})

	return nil
}

type accountPermissionsContent struct {
	Permissions []string `json:"permissions"`
	Role        string   `json:"role"`
	Roles       []string `json:"roles"`
}

const sessionCookieMaxAge = 60 * 60

func setSessionCookies(ctx *gin.Context, token, workspaceUUID string) {
	if strings.TrimSpace(token) == "" || strings.TrimSpace(workspaceUUID) == "" {
		return
	}
	ctx.SetCookie(cookieFrontToken, token, sessionCookieMaxAge, "/", "", false, true)
	ctx.SetCookie(cookieWorkspaceUUID, workspaceUUID, sessionCookieMaxAge, "/", "", false, true)
}

// Expired browser cookies are an authentication failure, not a permission denial.
func hasSessionCookies(ctx *gin.Context) bool {
	for _, name := range []string{cookieFrontToken, cookieWorkspaceUUID} {
		value, err := ctx.Cookie(name)
		if err != nil || strings.TrimSpace(value) == "" {
			newHandler(ctx).fail(http.StatusUnauthorized, "session.expired", "")
			ctx.Abort()
			return false
		}
	}
	return true
}

func sessionCookieHandler(ctx *gin.Context) {
	if hasSessionCookies(ctx) {
		ctx.Next()
	}
}

func auth(ctx *gin.Context) {
	if ctx.Request.Method == "OPTIONS" {
		ctx.AbortWithStatus(http.StatusNoContent)
		return
	}

	fullPath := ctx.Request.URL.Path
	// public static files
	if strings.HasPrefix(fullPath, "/public") {
		ctx.Next()
		return
	}
	for _, uri := range ignoreAuthURI {
		if uri == fullPath {
			ctx.Next()
			return
		}
	}
	if !hasSessionCookies(ctx) {
		return
	}
	h := newHandler(ctx)
	api := consoleAPIInfo[accountPermissionsPath]

	req, err := http.NewRequest(api[0], getConsoleAPIURL(api[1]), nil)
	if err != nil {
		l.Errorf("failed to new request: %s", err.Error())
		h.fail(500, "auth.failed", "auth failed")
		ctx.Abort()
		return
	}

	fontToken, _ := ctx.Cookie(cookieFrontToken)
	workspaceUUID, _ := ctx.Cookie(cookieWorkspaceUUID)

	req.Header.Set("X-FT-Auth-Token", fontToken)
	req.Header.Set("X-Workspace-Uuid", workspaceUUID)

	respbody, err := h.doRequest(req)
	if err != nil {
		l.Errorf("failed to do request: %s", err.Error())
		h.fail(500, "auth.failed", err.Error())
		ctx.Abort()
		return
	}

	content := accountPermissionsContent{}
	resp := Response{
		DCAResponse: ws.DCAResponse{
			Content: &content,
		},
	}

	if err := json.Unmarshal(respbody, &resp); err != nil {
		l.Errorf("failed to decode response from console: %s", err.Error())
		h.fail(500, "auth.failed", err.Error())
		ctx.Abort()
		return
	}

	if !resp.Success {
		if resp.Code == http.StatusUnauthorized || resp.ErrorCode == "ft.AuthTokenFailed" {
			h.fail(http.StatusUnauthorized, "session.expired", "")
			ctx.Abort()
			return
		}
		code := http.StatusUnauthorized
		if resp.Code >= http.StatusBadRequest {
			code = resp.Code
		}
		h.send(&ws.DCAResponse{
			Success:   false,
			Message:   resp.Message,
			ErrorCode: resp.ErrorCode,
			Code:      code,
		})
		ctx.Abort()
		return
	}

	// Renew browser retention only after the console validates the token.
	// This does not extend the token's upstream lifetime or cache permissions.
	setSessionCookies(ctx, fontToken, workspaceUUID)
	ctx.Set("dca.session.permissions", content.Permissions)
	if ctx.Request.Method == http.MethodGet {
		ctx.Next()
		return
	}

	// check container mode, only readonly operation is allowed
	if dk := h.getDatakit(); dk != nil && dk.RunInContainer {
		h.send(&ws.DCAResponse{
			Success:   false,
			Message:   "no permission in container mode",
			ErrorCode: "permission.denied.container",
			Code:      403,
		})
		ctx.Abort()
		return
	}

	// check dca permission
	for _, p := range content.Permissions {
		if p == "dca.*" {
			ctx.Next()
			return
		}
	}

	h.send(&ws.DCAResponse{
		Success:   false,
		Message:   "no permission",
		ErrorCode: "permission.denied",
		Code:      403,
	})
	ctx.Abort()
}
