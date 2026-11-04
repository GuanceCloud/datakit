// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gopkg.in/yaml.v2"
)

const snmpProfileResource = "snmp_profile"

func (p openAPITaskRequest) kind() string {
	if p.Resource == snmpProfileResource {
		return snmpProfileResource
	}
	return "collector_config"
}

func (p openAPITaskRequest) validateProfile() error {
	if p.Input != "snmp" || len(p.FileName) > 128 || !regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*\.yaml$`).MatchString(p.FileName) {
		return fmt.Errorf("SNMP profiles require input snmp and a .yaml filename without directories")
	}
	if len(p.Content) > ws.MaxCollectorConfigSize {
		return fmt.Errorf("profile exceeds 1 MiB")
	}
	switch p.Operation {
	case "read":
		return nil
	case "delete":
		if p.Content != "" {
			return fmt.Errorf("delete does not accept content")
		}
	case "create", "update":
		var document map[string]any
		if strings.TrimSpace(p.Content) == "" || yaml.UnmarshalStrict([]byte(p.Content), &document) != nil || len(document) == 0 {
			return fmt.Errorf("provide valid nonempty profile YAML")
		}
	default:
		return fmt.Errorf("profile operation must be read, create, update or delete")
	}
	return nil
}

// Reuse the native agent handlers so each host checks its own inheritance graph,
// revision and dependencies while holding the same lock as single-host edits.
func (a *openAPI) profileAction(ctx context.Context, dk *ws.DataKit, p openAPITaskRequest, revision string, validate bool) (*ws.DCAResponse, error) {
	if p.Operation == "read" {
		return a.execute(ctx, ws.GetSNMPProfileAction, dk, ws.ActionData{Query: url.Values{"category": {"custom"}, "fileName": {p.FileName}}})
	}
	if response, err := a.profileBatchCapability(ctx, dk); response != nil || err != nil {
		return response, err
	}
	action := ws.SaveSNMPProfileAction
	if p.Operation == "delete" {
		action = ws.DeleteSNMPProfileAction
	}
	if validate {
		action = ws.ValidateSNMPProfileAction
	}
	body, err := json.Marshal(gin.H{"category": "custom", "fileName": p.FileName, "content": p.Content,
		"revision": revision, "isNew": p.Operation == "create", "delete": validate && p.Operation == "delete"})
	if err != nil {
		return nil, err
	}
	return a.execute(ctx, action, dk, ws.ActionData{Body: string(body)})
}

func (a *openAPI) profileBatchCapability(ctx context.Context, dk *ws.DataKit) (*ws.DCAResponse, error) {
	response, err := a.execute(ctx, ws.GetDatakitStatsAction, dk, ws.ActionData{})
	if err != nil {
		return nil, err
	}
	var capability struct {
		Supported bool `json:"snmp_profile_batch_supported"`
	}
	if response != nil && response.Success {
		body, err := json.Marshal(response.Content)
		if err == nil && json.Unmarshal(body, &capability) == nil && capability.Supported {
			return nil, nil
		}
	}
	return &ws.DCAResponse{Code: 400, ErrorCode: "snmp.profile.batch.unsupported"}, nil
}

func profileReply(c *gin.Context, response *ws.DCAResponse, err error) {
	if err != nil || response == nil {
		openAPIReply(c, 502, nil, "datakit.unavailable", "SNMP profile request did not complete")
		return
	}
	if !response.Success {
		code := response.Code
		if code < 400 || code > 599 {
			code = 502
		}
		openAPIReply(c, code, nil, safeActionError(response), "SNMP profile request failed")
		return
	}
	openAPIReply(c, 200, response.Content, "", "")
}

func (a *openAPI) readProfile(c *gin.Context) {
	p := openAPITaskRequest{Resource: snmpProfileResource, Operation: "read", Input: "snmp", FileName: c.Query("file_name")}
	category := c.DefaultQuery("category", "custom")
	if category != "custom" && category != "builtin" {
		openAPIReply(c, 400, nil, "params.invalid", "profile category must be custom or builtin")
		return
	}
	if err := p.validateProfile(); err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	dk, err := a.findHost(openAPIIdentity(c).WorkspaceUUID, c.Param("id"))
	if err != nil {
		openAPIReply(c, 404, nil, "host.not_found", "host not found")
		return
	}
	response, err := a.execute(c.Request.Context(), ws.GetSNMPProfileAction, dk, ws.ActionData{Query: url.Values{"category": {category}, "fileName": {p.FileName}}})
	profileReply(c, response, err)
}

func (a *openAPI) validateProfile(c *gin.Context) {
	var p openAPITaskRequest
	if err := decodeOpenAPIJSON(c, &p); err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	p.Resource, p.Input = snmpProfileResource, "snmp"
	if p.Operation == "read" || p.validateProfile() != nil {
		openAPIReply(c, 400, nil, "params.invalid", "invalid profile validation request")
		return
	}
	dk, err := a.findHost(openAPIIdentity(c).WorkspaceUUID, c.Param("id"))
	if err != nil {
		openAPIReply(c, 404, nil, "host.not_found", "host not found")
		return
	}
	response, err := a.profileAction(c.Request.Context(), dk, p, "", true)
	profileReply(c, response, err)
}

func (a *openAPI) profileCatalog(c *gin.Context) {
	dk, err := a.findHost(openAPIIdentity(c).WorkspaceUUID, c.Param("id"))
	if err != nil {
		openAPIReply(c, 404, nil, "host.not_found", "host not found")
		return
	}
	if response, err := a.profileBatchCapability(c.Request.Context(), dk); response != nil || err != nil {
		profileReply(c, response, err)
		return
	}
	response, err := a.execute(c.Request.Context(), ws.ListSNMPProfilesAction, dk, ws.ActionData{})
	if err != nil || response == nil || !response.Success {
		profileReply(c, response, err)
		return
	}
	var profiles []struct {
		FileName string `json:"fileName"`
		Category string `json:"category"`
	}
	body, err := json.Marshal(response.Content)
	if err != nil || json.Unmarshal(body, &profiles) != nil {
		openAPIReply(c, 502, nil, "catalog.invalid", "invalid profile catalog")
		return
	}
	files := []string{}
	templates := []string{}
	for _, profile := range profiles {
		p := openAPITaskRequest{Input: "snmp", FileName: profile.FileName, Operation: "read"}
		if p.validateProfile() != nil {
			continue
		}
		if profile.Category == "custom" {
			files = append(files, profile.FileName)
		} else if profile.Category == "builtin" {
			templates = append(templates, profile.FileName)
		}
	}
	openAPIReply(c, 200, gin.H{"host_id": dk.ConnID, "host_name": dk.HostName, "files": files, "templates": templates}, "", "")
}
