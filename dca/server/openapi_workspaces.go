// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import "github.com/gin-gonic/gin"

// Discovery is limited to workspaces represented in this DCA's own inventory.
// The deployment credential does not enumerate a Guance account's workspaces.
func (a *openAPI) workspaces(c *gin.Context) {
	limit, offset, err := openAPIPagination(c)
	if err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	rows := []struct {
		UUID      string `json:"workspace_uuid" db:"workspace_uuid"`
		HostCount int    `json:"host_count" db:"host_count"`
	}{}
	if err := a.db.Select(`SELECT workspace_uuid,COUNT(DISTINCT conn_id) AS host_count FROM datakit
 WHERE workspace_uuid<>'' GROUP BY workspace_uuid ORDER BY workspace_uuid LIMIT ? OFFSET ?`, &rows, limit, offset); err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to query workspaces")
		return
	}
	openAPIReply(c, 200, rows, "", "")
}

func (a *openAPI) workspace(c *gin.Context) {
	values := c.Request.Header.Values("X-Workspace-Uuid")
	var selected string
	if len(values) == 0 {
		var candidates []string
		if err := a.db.Select(`SELECT DISTINCT workspace_uuid FROM datakit WHERE workspace_uuid<>'' ORDER BY workspace_uuid LIMIT 2`, &candidates); err != nil {
			openAPIReply(c, 500, nil, "storage.failed", "failed to resolve workspace")
			c.Abort()
			return
		}
		if len(candidates) != 1 {
			openAPIReply(c, 400, nil, "workspace.required", "select a workspace from GET /openapi/v1/workspaces using X-Workspace-Uuid")
			c.Abort()
			return
		}
		selected = candidates[0]
	} else if len(values) == 1 {
		selected = values[0]
	}
	if !validWorkspaceSelector(selected) {
		openAPIReply(c, 400, nil, "workspace.required", "one valid X-Workspace-Uuid header is required")
		c.Abort()
		return
	}
	identity := openAPIIdentity(c)
	identity.WorkspaceUUID = selected
	c.Set("dca.openapi.principal", identity)
	c.Next()
}
