// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"strings"
	"unicode"

	"github.com/gin-gonic/gin"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

type openAPIPrincipal struct {
	CredentialID  string   `json:"uuid"`
	WorkspaceUUID string   `json:"workspaceUUID"`
	SubjectID     string   `json:"effectiveAccountUUID"`
	Permissions   []string `json:"permissions"`
}

type openAPI struct {
	db        *DB
	tokenHash [sha256.Size]byte
	execute   func(context.Context, string, *ws.DataKit, ws.ActionData) (*ws.DCAResponse, error)
}

func newOpenAPI(db *DB, token string) (*openAPI, error) {
	if len(token) < 32 || len(token) > 512 || strings.IndexFunc(token, unicode.IsSpace) >= 0 || strings.IndexFunc(token, unicode.IsControl) >= 0 {
		return nil, fmt.Errorf("DCA_OPENAPI_TOKEN must contain 32..512 non-whitespace characters; use a cryptographically random token")
	}
	return &openAPI{db: db, tokenHash: sha256.Sum256([]byte(token)), execute: Manager.Execute}, nil
}

func openAPIReply(c *gin.Context, status int, content any, code, message string) {
	c.JSON(status, ws.DCAResponse{Success: status < 400, Code: status, Content: content, ErrorCode: code, Message: message})
}

// A deployment token grants management of this DCA instance only. Guance API
// keys and browser sessions cannot substitute for it. The workspace header is
// a routing selector for this administrator, not a claimed Guance identity.
func (a *openAPI) auth(c *gin.Context) {
	values := c.Request.Header.Values("Authorization")
	// Strip credentials before downstream panic/request logging. In particular,
	// an accidentally supplied Guance API Key must never enter a task or a log.
	c.Request.Header.Del("Authorization")
	c.Request.Header.Del("DF-API-KEY")
	valid := false
	if len(values) == 1 && len(values[0]) <= 1024 {
		parts := strings.Fields(values[0])
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			digest := sha256.Sum256([]byte(parts[1]))
			valid = subtle.ConstantTimeCompare(digest[:], a.tokenHash[:]) == 1
		}
	}
	if !valid {
		openAPIReply(c, 401, nil, "auth.invalid", "a valid DCA deployment Bearer token is required")
		c.Abort()
		return
	}
	c.Set("dca.openapi.principal", openAPIPrincipal{CredentialID: "deployment", SubjectID: "deployment",
		Permissions: []string{"dca.*"}})
	c.Next()
}

func validWorkspaceSelector(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-') {
			return false
		}
	}
	return true
}

func openAPIIdentity(c *gin.Context) openAPIPrincipal {
	return c.MustGet("dca.openapi.principal").(openAPIPrincipal)
}
