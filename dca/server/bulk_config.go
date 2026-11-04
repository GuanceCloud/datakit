// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

// Browser and deployment-token clients share one persisted queue and worker limit.
// Browser credentials are verified by the console and never stored in a task.
func (a *openAPI) setupBrowser(router *gin.Engine) {
	r := router.Group("/api/bulk-config", collectRequestMetricsHandler(), auth, browserTaskIdentity)
	r.GET("/hosts/:id/collector-config", a.readConfig)
	r.GET("/hosts/:id/collector-catalog", a.collectorCatalog)
	r.GET("/hosts/:id/snmp-profile", a.readProfile)
	r.GET("/hosts/:id/snmp-profiles", a.profileCatalog)
	r.POST("/hosts/:id/snmp-profile/validate", a.validateProfile)
	r.GET("/tasks", a.listBrowserTasks)
	r.POST("/tasks", a.createTask)
	r.GET("/tasks/:id", a.getTask)
	r.GET("/tasks/:id/targets", a.taskTargets)
	r.POST("/tasks/:id/pause", a.pauseTask)
	r.POST("/tasks/:id/resume", a.resumeTask)
}

type collectorCatalogItem struct {
	Name   string   `json:"name"`
	Files  []string `json:"files"`
	Sample string   `json:"sample_config"`
}

// Return only selectable collector metadata, never the raw stats document,
// which also includes the main configuration and unrelated runtime information.
func (a *openAPI) collectorCatalog(c *gin.Context) {
	dk, err := a.findHost(openAPIIdentity(c).WorkspaceUUID, c.Param("id"))
	if err != nil {
		openAPIReply(c, 404, nil, "host.not_found", "host not found")
		return
	}
	response, err := a.execute(c.Request.Context(), ws.GetDatakitStatsAction, dk, ws.ActionData{})
	if err != nil || response == nil || !response.Success {
		openAPIReply(c, 502, nil, "datakit.unavailable", "failed to read collector catalog")
		return
	}
	var stats struct {
		ConfigInfo struct {
			Inputs map[string]struct {
				Sample string `json:"sample_config"`
				Paths  []struct {
					Path    string `json:"path"`
					Missing bool   `json:"missing"`
				} `json:"config_paths"`
			} `json:"inputs"`
		} `json:"config_info"`
	}
	encoded, err := json.Marshal(response.Content)
	if err != nil || json.Unmarshal(encoded, &stats) != nil || stats.ConfigInfo.Inputs == nil {
		openAPIReply(c, 502, nil, "catalog.invalid", "collector catalog is unavailable on this host")
		return
	}
	items := make([]collectorCatalogItem, 0, len(stats.ConfigInfo.Inputs))
	for name, config := range stats.ConfigInfo.Inputs {
		if ws.ValidateCollectorConfigRequest(ws.CollectorConfigRequest{Operation: "read", Input: name, FileName: "catalog.conf"}) != nil {
			continue
		}
		item := collectorCatalogItem{Name: name, Files: []string{}}
		if len(config.Sample) <= ws.MaxCollectorConfigSize {
			item.Sample = config.Sample
		}
		seen := map[string]bool{}
		for _, file := range config.Paths {
			filename := path.Base(strings.ReplaceAll(file.Path, `\`, "/"))
			if file.Missing || seen[filename] || ws.ValidateCollectorConfigRequest(ws.CollectorConfigRequest{Operation: "read", Input: name, FileName: filename}) != nil {
				continue
			}
			seen[filename] = true
			item.Files = append(item.Files, filename)
		}
		sort.Strings(item.Files)
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	openAPIReply(c, 200, gin.H{"host_id": dk.ConnID, "host_name": dk.HostName, "collectors": items}, "", "")
}

func browserTaskIdentity(c *gin.Context) {
	permissions, _ := c.Get("dca.session.permissions")
	allowed := false
	if values, ok := permissions.([]string); ok {
		for _, permission := range values {
			allowed = allowed || permission == "dca.*"
		}
	}
	if !allowed {
		openAPIReply(c, 403, nil, "permission.denied", "DCA management permission is required")
		c.Abort()
		return
	}
	if c.Request.Method != http.MethodGet {
		origin, err := url.Parse(c.GetHeader("Origin"))
		if err != nil || origin.User != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Host != c.Request.Host {
			openAPIReply(c, 403, nil, "origin.invalid", "same-origin browser request required")
			c.Abort()
			return
		}
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, getConsoleAPIURL(consoleAPIInfo[currentAccountPath][1]), nil)
	if err != nil {
		openAPIReply(c, 503, nil, "auth.unavailable", "account verification is unavailable")
		c.Abort()
		return
	}
	token, _ := c.Cookie(cookieFrontToken)
	workspace, _ := c.Cookie(cookieWorkspaceUUID)
	req.Header.Set("X-FT-Auth-Token", token)
	req.Header.Set("X-Workspace-Uuid", workspace)
	response, err := consoleClient.Do(req)
	if err != nil {
		openAPIReply(c, 503, nil, "auth.unavailable", "account verification is unavailable")
		c.Abort()
		return
	}
	defer response.Body.Close() //nolint:errcheck
	var account struct {
		Success bool `json:"success"`
		Code    int  `json:"code"`
		Content struct {
			UUID string `json:"uuid"`
		} `json:"content"`
	}
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 1024*1024)).Decode(&account) != nil || !account.Success || account.Code != 200 || account.Content.UUID == "" {
		openAPIReply(c, 401, nil, "session.expired", "account verification failed")
		c.Abort()
		return
	}
	c.Set("dca.openapi.principal", openAPIPrincipal{CredentialID: "browser:" + account.Content.UUID,
		SubjectID: account.Content.UUID, WorkspaceUUID: workspace, Permissions: []string{"dca.*"}})
	c.Next()
}

func (a *openAPI) listBrowserTasks(c *gin.Context) {
	limit, offset, err := openAPIPagination(c)
	if err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	rows := []openAPITask{}
	where := "workspace=?"
	args := []any{openAPIIdentity(c).WorkspaceUUID}
	if state := c.Query("state"); state != "" {
		if state != "active" && state != "paused" && state != "completed" {
			openAPIReply(c, 400, nil, "params.invalid", "invalid task state")
			return
		}
		where += " AND state=?"
		args = append(args, state)
	}
	args = append(args, limit, offset)
	if err := a.db.Select("SELECT * FROM openapi_tasks WHERE "+where+" ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?", &rows, args...); err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to list tasks")
		return
	}
	counts := make(map[string][]gin.H, len(rows))
	if len(rows) > 0 {
		ids := make([]any, 0, len(rows))
		for _, task := range rows {
			ids = append(ids, task.ID)
		}
		var grouped []struct {
			TaskID string `db:"task_id"`
			State  string `db:"state"`
			Count  int    `db:"count"`
		}
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		if err := a.db.Select("SELECT task_id,state,COUNT(*) AS count FROM openapi_task_targets WHERE task_id IN ("+placeholders+") GROUP BY task_id,state", &grouped, ids...); err != nil {
			openAPIReply(c, 500, nil, "storage.failed", "failed to read task progress")
			return
		}
		for _, item := range grouped {
			counts[item.TaskID] = append(counts[item.TaskID], gin.H{"state": item.State, "count": item.Count})
		}
	}
	// Return metadata only: configuration content may contain credentials.
	result := make([]gin.H, 0, len(rows))
	for _, task := range rows {
		var request openAPITaskRequest
		if err := json.Unmarshal([]byte(task.Request), &request); err != nil {
			openAPIReply(c, 500, nil, "task.invalid", "failed to read task metadata")
			return
		}
		taskCounts := counts[task.ID]
		if taskCounts == nil {
			taskCounts = []gin.H{}
		}
		result = append(result, gin.H{"task": task, "operation": request.Operation, "input": request.Input,
			"file_name": request.FileName, "apply": request.Apply, "resource": request.kind(), "counts": taskCounts})
	}
	openAPIReply(c, 200, result, "", "")
}
