// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"fmt"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

// Execute accepts immutable action parameters, independent of a browser request.
func (manager *ClientManager) Execute(ctx context.Context, action string, dk *ws.DataKit, data ws.ActionData) (*ws.DCAResponse, error) {
	if dk == nil {
		return nil, fmt.Errorf("datakit is required")
	}
	manager.RLock()
	client, ok := manager.Clients[dk.ConnID]
	valid := ok && client.DataKit != nil && client.DataKit.WorkspaceUUID == dk.WorkspaceUUID
	manager.RUnlock()
	if !valid {
		return nil, ErrDatakitOffline
	}
	if action == ws.RestartDatakitAction {
		if response := preOperation(dk, ws.StatusRestarting); !response.Success {
			return response, nil
		}
	}
	out := ws.WebsocketMessage{Data: &ws.DCAResponse{}}
	if err := client.requestContext(ctx, &ws.WebsocketMessage{Action: action, Data: data}, &out); err != nil {
		return nil, err
	}
	response, ok := out.Data.(*ws.DCAResponse)
	if !ok || response == nil {
		return nil, fmt.Errorf("invalid action response")
	}
	return response, nil
}
