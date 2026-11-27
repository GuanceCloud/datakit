// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"

	"github.com/gin-gonic/gin"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/dcaconfig"
)

type ActionHandler func(client *Client, datakit *ws.DataKit, ctx *gin.Context) (any, error)

var ActionHandlerMap map[string]ActionHandler

// doCommonAction is a handler for not-request-reply action.
// Only support UpdateDatakitStatus, UpdateDatakit action now.
func doCommonAction(client *Client, msg *ws.WebsocketMessage) {
	data, _ := msg.Data.(*ws.ActionData)
	if data == nil {
		data = &ws.ActionData{}
	}

	switch msg.Action {
	case ws.UpdateDatakitStatus:
		dkStatus := ws.StatusStopped
		if status := data.Query.Get("status"); status != "" {
			dkStatus = ws.DataKitStatus(status)
		}
		if err := datakitDB.UpdateStatus(client.DataKit, dkStatus); err != nil {
			l.Errorf("failed to update datakit status: %s", err.Error())
		}
	case ws.DeleteDatakit:
		if err := datakitDB.Delete(client.DataKit, true); err != nil {
			l.Errorf("failed to delete datakit: %s", err.Error())
		}
	case ws.UpdateDatakit:
		dk := &ws.DataKit{}
		if err := json.Unmarshal([]byte(data.Body), &dk); err != nil {
			l.Errorf("failed to unmarshal datakit: %s", err.Error())
		} else if dk == nil {
			l.Warn("ignore null datakit update")
		} else {
			// A workspace change must establish a new session so in-flight
			// requests keep the workspace that authorized their connection.
			if dk.WorkspaceUUID != client.DataKit.WorkspaceUUID {
				l.Warnf("reject DCA Agent update for a different workspace: %s", client.logContext)
				return
			}
			if client.agent != (agentIdentity{}) {
				dk.ConnID = client.agent.ConnID
			}
			// The reported conn id may have changed (IP/websocket address/workspace
			// changed). The DB row belongs to this websocket session, so keep the
			// session's conn id: otherwise the row of this session is never updated
			// and stays "running" after the connection is gone (管理 then fails with
			// "datakit not available"), and a stale row may even be resurrected and
			// reject the next registration with the same conn id.
			if client.ID != "" && dk.ConnID != client.ID {
				l.Warnf("datakit %s conn id changed(%s -> %s), keep session conn id",
					dk.HostName, client.ID, dk.ConnID)
				dk.ConnID = client.ID
				if dk.RunTimeID != client.DataKit.RunTimeID {
					// The other runtime's registration belongs to its own connection.
					dk.RunTimeID = client.DataKit.RunTimeID
					dk.Config = ""
				}
			}
			if err := datakitDB.Update(dk); err != nil {
				l.Errorf("failed to update datakit: %s", err.Error())
			}

			// An unparsable push must not wipe the in-memory state of a live
			// session: the status and delete actions are routed with it.
			client.DataKit = dk
		}

	default:
		l.Warnf("action %s not found for common handler", msg.Action)
	}
}

func upgradeDatakitAction(client *Client, datakit *ws.DataKit, ctx *gin.Context) (any, error) {
	response := preOperation(datakit, ws.StatusUpgrading)
	if !response.Success {
		return response, nil
	}
	return getActionHandler(ws.UpgradeDatakitAction)(client, datakit, ctx)
}

func isOperationAllowed(status ws.DataKitStatus) bool {
	return (status != ws.StatusOffline) && (status != ws.StatusRestarting) && (status != ws.StatusUpgrading)
}

func preOperation(datakit *ws.DataKit, status ws.DataKitStatus) (response *ws.DCAResponse) {
	response = &ws.DCAResponse{Success: true}
	if datakit == nil {
		response.SetError(&ws.ResponseError{Code: 400, ErrorMsg: "datakit is not available"})
		return
	}

	switch dk, err := datakitDB.Find(datakit); {
	case err != nil:
		l.Errorf("failed to find datakit: %s", err.Error())
		response.SetError(&ws.ResponseError{Code: 500, ErrorMsg: "failed to find datakit"})
		return
	case dk == nil || dk.WorkspaceUUID != datakit.WorkspaceUUID:
		response.SetError(&ws.ResponseError{Code: 400, ErrorMsg: "datakit is not available"})
		return
	case !isOperationAllowed(dk.Status):
		response.SetError(&ws.ResponseError{Code: 400, ErrorMsg: fmt.Sprintf("Operation is not allowed, current status is %s", dk.Status.String())})
		return
	}

	if err := datakitDB.UpdateStatus(datakit, status); err != nil {
		l.Errorf("failed to update datakit status: %s", err.Error())
		response.SetError(&ws.ResponseError{Code: 500, ErrorMsg: "failed to update datakit status"})
	}

	return
}

func restartDatakitAction(client *Client, datakit *ws.DataKit, ctx *gin.Context) (any, error) {
	response := preOperation(datakit, ws.StatusRestarting)
	if !response.Success {
		return response, nil
	}

	return getActionHandler(ws.RestartDatakitAction)(client, datakit, ctx)
}

func getDatakitStatsAction(client *Client, datakit *ws.DataKit, _ *gin.Context) (any, error) {
	msg := &ws.WebsocketMessage{
		Action: ws.GetDatakitStatsAction,
	}

	response := &ws.DCAResponse{}
	out := ws.WebsocketMessage{Data: response}
	if err := client.request(msg, &out); err != nil {
		return nil, fmt.Errorf("failed to get datakit stats: %w", err)
	}

	// Older agents include their reporting credential in the usage statistics.
	if stats, ok := response.Content.(map[string]any); ok {
		if raw, present := stats["usage_trace"]; present && raw != nil {
			usage, _ := raw.(map[string]any)
			display := make(map[string]any)
			for _, key := range []string{
				"hostname", "runtime_id", "ip", "pod_name", "run_mode", "datakit_version",
				"arch", "os", "cpu_cores", "cpu_limites", "usage_cores", "uptime",
				"run_in_container", "server_listens", "inputs", "upgrader_server",
			} {
				if value, ok := usage[key]; ok {
					display[key] = value
				}
			}
			stats["usage_trace"] = display
		}
	}
	return response, nil
}

func getActionHandler(action string) ActionHandler {
	return func(client *Client, datakit *ws.DataKit, ctx *gin.Context) (any, error) {
		body, err := io.ReadAll(ctx.Request.Body)
		defer ctx.Request.Body.Close() //nolint:errcheck

		if err != nil {
			return nil, fmt.Errorf("failed to read request body: %w", err)
		}

		data := ActionData{Body: string(body), Query: ctx.Request.URL.Query()}
		if datakit.OS != "aix" {
			switch action {
			case ws.GetDatakitConfigAction:
				if data.Query.Get("path") != "" {
					return readBrowserConfig(client, data)
				}
			case ws.SaveDatakitConfigAction:
				return saveBrowserConfig(client, data)
			}
		}
		return client.requestAction(action, data)
	}
}

func (c *Client) requestAction(action string, data ActionData) (*ws.DCAResponse, error) {
	response := &ws.DCAResponse{}
	out := ws.WebsocketMessage{Data: response}
	if err := c.request(&ws.WebsocketMessage{Action: action, Data: data}, &out); err != nil {
		return nil, fmt.Errorf("failed to get datakit config: %w", err)
	}
	return response, nil
}

func readBrowserConfig(client *Client, data ActionData) (*ws.DCAResponse, error) {
	withRevision := data.Query.Get("with_revision") == "1"
	data.Query.Set("with_revision", "1")
	res, err := client.requestAction(ws.GetDatakitConfigAction, data)
	if err != nil || !res.Success {
		return res, err
	}

	var view dcaconfig.View
	switch content := res.Content.(type) {
	case string: // Older agents send the file verbatim.
		view, err = dcaconfig.Read(content)
	case map[string]any:
		var ok bool
		view.Content, ok = content["content"].(string)
		view.Revision, _ = content["revision"].(string)
		if !ok || view.Revision == "" {
			err = dcaconfig.ErrInvalid
		}
	default:
		err = dcaconfig.ErrInvalid
	}
	if err != nil {
		res.Content = nil
		res.SetError(&ws.ResponseError{Code: 400, ErrorCode: "config.mask.invalid", ErrorMsg: dcaconfig.ErrInvalid.Error()})
	} else if withRevision {
		res.Content = view
	} else {
		res.Content = view.Content
	}
	return res, nil
}

func saveBrowserConfig(client *Client, data ActionData) (*ws.DCAResponse, error) {
	var edit dcaconfig.Edit
	if err := json.Unmarshal([]byte(data.Body), &edit); err != nil {
		return nil, fmt.Errorf("invalid configuration edit")
	}
	client.configEditMu.Lock()
	defer client.configEditMu.Unlock()
	if edit.NeedsMerge() {
		query := url.Values{"path": {edit.Path}, "with_revision": {"1"}}
		res, err := client.requestAction(ws.GetDatakitConfigAction, ActionData{Query: query})
		if err != nil {
			return nil, err
		}
		if !res.Success && (!edit.IsNew || edit.Revision != "") {
			return res, nil
		}
		// Updated agents compare and merge under their file lock. For an older
		// agent the DCA server owns that step and only sends the result upstream.
		current, legacy := res.Content.(string)
		if legacy || !res.Success {
			edit.Config, err = dcaconfig.Merge(edit.Config, current, edit.Revision)
			if err != nil {
				res.Content = nil
				res.SetError(&ws.ResponseError{Code: 409, ErrorCode: "config.edit.conflict", ErrorMsg: err.Error()})
				return res, nil
			}
			body, err := json.Marshal(edit)
			if err != nil {
				return nil, err
			}
			data.Body = string(body)
		}
	}
	return client.requestAction(ws.SaveDatakitConfigAction, data)
}

//nolint:gochecknoinits
func init() {
	// default handler
	ActionHandlerMap = map[string]ActionHandler{
		ws.GetDatakitStatsAction: getDatakitStatsAction,
		ws.UpgradeDatakitAction:  upgradeDatakitAction,
		ws.RestartDatakitAction:  restartDatakitAction,
	}
}
