// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
)

// Empty uses the same brand and static host as ordinary DataKit.
var datakitAIXBaseURL string

// The route group determines the type; query parameters cannot switch it.
func requestAgentType(c *gin.Context) string {
	if c.GetString("dcaAgentType") == "datakitaix" {
		return "datakitaix"
	}
	return "datakit"
}

func aixAPIScope(c *gin.Context) {
	c.Set("dcaAgentType", "datakitaix")
	c.Next()
}

// Only fixed SQL predicates are returned; no request value is interpolated.
func agentTypeCondition(agentType string) (string, error) {
	switch agentType {
	case "", "datakit":
		return "os <> 'aix'", nil
	case "datakitaix":
		return "os = 'aix'", nil
	default:
		return "", fmt.Errorf("invalid agentType %q", agentType)
	}
}

func getLastDatakitAIXVersionHandler(c *gin.Context) {
	h := newHandler(c)
	baseURL := datakitAIXBaseURL
	if baseURL == "" {
		baseURL = strings.TrimRight(staticBaseURL, "/") + "/datakitaix"
	}
	v, err := fetchVersionURL(strings.TrimRight(baseURL, "/") + "/version")
	if err != nil {
		h.fatal(500, err.Error())
		return
	}
	h.success(v)
}
