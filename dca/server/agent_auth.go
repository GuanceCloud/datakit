// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

type agentIdentity struct {
	WorkspaceUUID  string `json:"workspace_uuid"`
	ConnID         string `json:"conn_id"`
	PreviousConnID string `json:"previous_conn_id,omitempty"`
}

type agentCredential struct {
	agentIdentity
	TokenSHA256 string `json:"token_sha256"`
}

type agentCredentials map[[sha256.Size]byte]agentIdentity

func loadAgentCredentials(path string) (agentCredentials, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read DCA_AGENT_CREDENTIALS_FILE: %w", err)
	}
	var entries []agentCredential
	if json.Unmarshal(data, &entries) != nil || len(entries) == 0 {
		return nil, fmt.Errorf("DCA_AGENT_CREDENTIALS_FILE must contain a nonempty JSON array of credentials")
	}

	credentials := make(agentCredentials, len(entries))
	assignedIDs := make(map[string]agentIdentity, len(entries))
	for i, entry := range entries {
		digest, digestErr := hex.DecodeString(entry.TokenSHA256)
		workspace := strings.Fields(entry.WorkspaceUUID)
		if !validAgentConnID(entry.ConnID) ||
			digestErr != nil || len(digest) != sha256.Size || len(workspace) != 1 || workspace[0] != entry.WorkspaceUUID {
			return nil, fmt.Errorf("invalid DCA Agent credential at index %d", i)
		}
		if entry.PreviousConnID != "" && (!validAgentConnID(entry.PreviousConnID) || entry.PreviousConnID == entry.ConnID) {
			return nil, fmt.Errorf("invalid previous_conn_id in DCA Agent credential at index %d", i)
		}
		for _, id := range []string{entry.ConnID, entry.PreviousConnID} {
			if id == "" {
				continue
			}
			if registered, exists := assignedIDs[id]; exists && registered != entry.agentIdentity {
				return nil, fmt.Errorf("conflicting DCA Agent node assignment at index %d", i)
			}
			assignedIDs[id] = entry.agentIdentity
		}
		key := [sha256.Size]byte(digest)
		if _, exists := credentials[key]; exists {
			return nil, fmt.Errorf("duplicate DCA Agent credential at index %d", i)
		}
		credentials[key] = entry.agentIdentity
	}
	return credentials, nil
}

func validAgentConnID(id string) bool {
	return ws.ValidAgentToken(id) && id == strings.ToLower(id)
}

func (credentials agentCredentials) authenticate(r *http.Request) (agentIdentity, bool) {
	if credentials == nil {
		return agentIdentity{}, true
	}
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return agentIdentity{}, false
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || !ws.ValidAgentToken(token) {
		return agentIdentity{}, false
	}
	identity, ok := credentials[sha256.Sum256([]byte(token))]
	return identity, ok
}
