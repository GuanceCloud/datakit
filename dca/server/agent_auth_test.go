// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestAgentCredentialsRequireRegisteredWorkspace(t *testing.T) {
	token := strings.Repeat("12", 32)
	identity := agentIdentity{WorkspaceUUID: "workspace-a", ConnID: strings.Repeat("ab", 32)}
	path := writeAgentCredentialFixture(t, token, identity)
	router := gin.New()
	require.NoError(t, setupRouter(router, &ServerOptions{AgentCredentialsFile: path}))
	for _, tc := range []struct {
		name      string
		token     string
		workspace string
		want      int
	}{
		{"absent", "", identity.WorkspaceUUID, http.StatusUnauthorized},
		{"unknown", strings.Repeat("34", 32), identity.WorkspaceUUID, http.StatusUnauthorized},
		{"wrong workspace", token, "workspace-b", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dk := newTestDataKit("auth-node")
			dk.WorkspaceUUID = tc.workspace
			req := httptest.NewRequest(http.MethodGet, "/ws", nil)
			req.Header.Set(ws.HeaderDatakit, string(dk.Bytes()))
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			require.Equal(t, tc.want, response.Code)
		})
	}
}

func TestAuthenticatedAgentRegistersWithAssignedIDAndOpensLogConnection(t *testing.T) {
	withTestDatakitDB(t)
	replaceManagerState(t, make(chan *Client, 8), make(chan *Client, 8), map[string]*Client{}, map[string]*pendingWebsocketConn{})
	startTestManager(t)
	token := strings.Repeat("ab", 32)
	identity := agentIdentity{WorkspaceUUID: "workspace-a", ConnID: strings.Repeat("45", 32)}
	router := gin.New()
	require.NoError(t, setupRouter(router, &ServerOptions{AgentCredentialsFile: writeAgentCredentialFixture(t, token, identity)}))
	server := httptest.NewTLSServer(router)
	t.Cleanup(server.Close)
	tokenFile := filepath.Join(t.TempDir(), "token")
	require.NoError(t, os.WriteFile(tokenFile, []byte(token+"\n"), 0o600))
	t.Setenv("DK_DCA_AGENT_TOKEN_FILE", tokenFile)
	dk := newTestDataKit("locally-derived-id")
	dk.WorkspaceUUID = identity.WorkspaceUUID
	client, err := ws.NewAgentClient(ws.WithDataKit(dk),
		ws.WithWebsocketAddress("wss"+strings.TrimPrefix(server.URL, "https")+"/ws"),
		ws.WithTLSConfig(server.Client().Transport.(*http.Transport).TLSClientConfig))
	require.NoError(t, err)
	client.Start()
	t.Cleanup(func() {
		client.Stop()
		require.Eventually(t, func() bool {
			_, online := Manager.getClient(identity.ConnID)
			return !online
		}, time.Second, 10*time.Millisecond)
	})
	require.Eventually(t, func() bool {
		_, ok := Manager.getClient(identity.ConnID)
		return ok
	}, 3*time.Second, 10*time.Millisecond)
	registration, ok := Manager.getClient(identity.ConnID)
	require.True(t, ok)
	require.Equal(t, identity, registration.agent)
	require.Equal(t, identity.ConnID, registration.DataKit.ConnID)

	const ticket = "log-ticket-for-existing-session"
	received := Manager.initWebsocketConnChan(ticket, registration)
	t.Cleanup(func() { Manager.deleteWebsocketConnChan(ticket) })
	header := make(http.Header)
	header.Set(ws.HeaderNewWebSocketConnectionID, ticket)
	logConn, response, err := client.Dial(header)
	if response != nil {
		defer response.Body.Close() //nolint:errcheck
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = logConn.Close() })
	select {
	case conn := <-received:
		require.NoError(t, logConn.SetWriteDeadline(time.Now().Add(time.Second)))
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
		written := make(chan error, 1)
		go func() {
			written <- logConn.WriteMessage(websocket.BinaryMessage, make([]byte, maxLogMessageBytes+1))
		}()
		_, _, err := conn.ReadMessage()
		require.NoError(t, conn.Close())
		<-written
		require.ErrorIs(t, err, websocket.ErrReadLimit)
	case <-time.After(time.Second):
		t.Fatal("authenticated log connection did not reach its parent session")
	}
	current, ok := Manager.getClient(identity.ConnID)
	require.True(t, ok)
	require.Same(t, registration, current)
}

func TestAuthenticatedRegistrationDoesNotMergeDistinctNodesWithSameRuntimeID(t *testing.T) {
	db := withTestDatakitDB(t)
	first := newTestDataKit("first")
	first.Config = `{"dataway_url":"https://example.invalid"}`
	second := newTestDataKit("second")
	second.WorkspaceUUID = first.WorkspaceUUID
	second.RunTimeID = first.RunTimeID
	second.Config = ""
	require.NoError(t, db.registerAuthenticatedAgent(first, ""))
	require.NoError(t, db.registerAuthenticatedAgent(second, ""))
	storedFirst, err := db.Find(first)
	require.NoError(t, err)
	require.NotNil(t, storedFirst)
	require.Equal(t, first.Config, storedFirst.Config)
	storedSecond, err := db.Find(second)
	require.NoError(t, err)
	require.NotNil(t, storedSecond)
	require.Empty(t, storedSecond.Config)
}

func TestAuthenticatedRegistrationMigratesPreviousConnIDInSameWorkspace(t *testing.T) {
	db := withTestDatakitDB(t)
	previous := newTestDataKit("compatibility-id")
	previous.Config = `{"dataway_url":"https://example.invalid"}`
	require.NoError(t, db.Insert(previous))
	other := newTestDataKit(previous.ConnID)
	other.RunTimeID = "other-runtime"
	other.WorkspaceUUID = "other-workspace"
	require.NoError(t, db.Insert(other))

	current := newTestDataKit("assigned-id")
	current.RunTimeID = previous.RunTimeID
	current.WorkspaceUUID = previous.WorkspaceUUID
	current.Config = ""
	require.NoError(t, db.registerAuthenticatedAgent(current, previous.ConnID))
	require.NoError(t, db.registerAuthenticatedAgent(current, previous.ConnID))

	rows := []ws.DataKit{}
	require.NoError(t, db.Select("select * from datakit where workspace_uuid=?", &rows, current.WorkspaceUUID))
	require.Len(t, rows, 1)
	require.Equal(t, current.ConnID, rows[0].ConnID)
	require.Equal(t, previous.Config, rows[0].Config)
	var otherRows []ws.DataKit
	require.NoError(t, db.Select("select * from datakit where workspace_uuid=?", &otherRows, other.WorkspaceUUID))
	require.Len(t, otherRows, 1)
	require.Equal(t, other.ConnID, otherRows[0].ConnID)
}

func TestAgentCredentialsRejectConflictingPreviousConnID(t *testing.T) {
	first := agentCredential{
		agentIdentity: agentIdentity{
			WorkspaceUUID: "workspace-a", ConnID: strings.Repeat("a", 64), PreviousConnID: strings.Repeat("b", 64),
		},
		TokenSHA256: strings.Repeat("1", 64),
	}
	second := first
	second.TokenSHA256 = strings.Repeat("2", 64)
	path := filepath.Join(t.TempDir(), "credentials.json")
	write := func(entries ...agentCredential) {
		data, err := json.Marshal(entries)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0o600))
	}
	write(first, second)
	_, err := loadAgentCredentials(path)
	require.NoError(t, err)

	second.ConnID, second.PreviousConnID = second.PreviousConnID, ""
	second.WorkspaceUUID = "workspace-b"
	write(first, second)
	_, err = loadAgentCredentials(path)
	require.ErrorContains(t, err, "conflicting")
}

func TestAuthenticatedAgentUnregistersAfterOversizedControlMessage(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, make(chan *Client, 8), make(chan *Client, 8), map[string]*Client{}, map[string]*pendingWebsocketConn{})
	startTestManager(t)
	token := strings.Repeat("ab", 32)
	dk := newTestDataKit(strings.Repeat("45", 32))
	identity := agentIdentity{WorkspaceUUID: dk.WorkspaceUUID, ConnID: dk.ConnID}
	router := gin.New()
	require.NoError(t, setupRouter(router, &ServerOptions{AgentCredentialsFile: writeAgentCredentialFixture(t, token, identity)}))
	server := httptest.NewTLSServer(router)
	t.Cleanup(server.Close)

	header := make(http.Header)
	header.Set("Authorization", "Bearer "+token)
	header.Set(ws.HeaderDatakit, string(dk.Bytes()))
	dialer := websocket.Dialer{TLSClientConfig: server.Client().Transport.(*http.Transport).TLSClientConfig}
	conn, response, err := dialer.Dial("wss"+strings.TrimPrefix(server.URL, "https")+"/ws", header)
	if response != nil {
		defer response.Body.Close() //nolint:errcheck
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.Eventually(t, func() bool {
		_, connected := Manager.getWorkspaceClient(dk)
		return connected
	}, time.Second, 10*time.Millisecond)

	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
	require.NoError(t, conn.SetWriteDeadline(time.Now().Add(10*time.Second)))
	written := make(chan error, 1)
	go func() { written <- conn.WriteMessage(websocket.BinaryMessage, make([]byte, maxControlMessageBytes+1)) }()
	_, _, err = conn.ReadMessage()
	require.True(t, websocket.IsCloseError(err, websocket.CloseMessageTooBig), "unexpected close: %v", err)
	require.NoError(t, conn.Close())
	<-written

	require.Eventually(t, func() bool {
		row, err := db.Find(dk)
		_, connected := Manager.getClient(dk.ConnID)
		return err == nil && row != nil && row.Status == ws.StatusOffline && !connected
	}, time.Second, 10*time.Millisecond)
}

func TestPendingLogRequestBoundToItsLiveAgent(t *testing.T) {
	identity := agentIdentity{WorkspaceUUID: "workspace-a", ConnID: "node-a"}
	parent := &Client{ID: identity.ConnID, agent: identity}
	manager := &ClientManager{Clients: map[string]*Client{parent.ID: parent}, WebsocketConns: map[string]*pendingWebsocketConn{}}
	manager.initWebsocketConnChan("ticket", parent)
	manager.Lock()
	defer manager.Unlock()
	require.NotNil(t, manager.authorizedWebsocketConn("ticket", identity))
	require.Nil(t, manager.authorizedWebsocketConn("ticket", agentIdentity{WorkspaceUUID: identity.WorkspaceUUID, ConnID: "node-b"}))
	manager.Clients[parent.ID] = &Client{ID: parent.ID, agent: identity}
	require.Nil(t, manager.authorizedWebsocketConn("ticket", identity))
}

func TestWorkspaceRebindingRejectsStaleManagementAndLogRequests(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{}, map[string]*pendingWebsocketConn{})
	old := newTestDataKit("rebound-node")
	oldClient := &Client{ID: old.ConnID, DataKit: old, agent: agentIdentity{WorkspaceUUID: old.WorkspaceUUID, ConnID: old.ConnID}}
	require.True(t, Manager.registerClient(oldClient))
	staleRow, err := db.Find(old)
	require.NoError(t, err)
	require.NotNil(t, staleRow)

	rebound := newTestDataKit(old.ConnID)
	rebound.WorkspaceUUID = "new-workspace"
	client := newTestClientForRequest()
	client.ID, client.DataKit = rebound.ConnID, rebound
	client.agent = agentIdentity{WorkspaceUUID: rebound.WorkspaceUUID, ConnID: rebound.ConnID}
	oldClient.exited.Store(true)
	require.True(t, Manager.registerClient(client))
	t.Cleanup(func() { Manager.unregisterClient(client) })

	current, ok := Manager.getWorkspaceClient(rebound)
	require.True(t, ok)
	require.Same(t, client, current)
	ctx, _ := newGinTestContext(http.MethodGet, "/api/datakit/stats", nil)
	_, err = Manager.Action(ws.GetDatakitStatsAction, staleRow, ctx)
	require.ErrorIs(t, err, ErrDatakitOffline)
	_, err = Manager.Execute(ctx.Request.Context(), ws.GetDatakitStatsAction, staleRow, ws.ActionData{})
	require.ErrorIs(t, err, ErrDatakitOffline)
	logCtx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, action := range []string{ws.GetDatakitLogTailAction, ws.GetDatakitLogDownloadAction} {
		conn, err := getNewWebsocketConn(logCtx, staleRow, action, nil)
		require.ErrorIs(t, err, ErrDatakitOffline)
		require.Nil(t, conn)
	}
	require.Empty(t, client.Send)
	require.Empty(t, Manager.WebsocketConns)
	require.Error(t, db.UpdateStatus(staleRow, ws.StatusRestarting))
	currentRow, err := db.Find(rebound)
	require.NoError(t, err)
	require.Equal(t, ws.StatusRunning, currentRow.Status)
}

func TestLegacyAgentWorkspaceChangeRequiresNewSession(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("legacy-workspace")
	require.NoError(t, db.Insert(dk))
	client := &Client{ID: dk.ConnID, DataKit: dk}
	reported := *dk
	reported.WorkspaceUUID = "other-workspace"
	doCommonAction(client, &ws.WebsocketMessage{Action: ws.UpdateDatakit, Data: &ws.ActionData{Body: string(reported.Bytes())}})
	require.Same(t, dk, client.DataKit)
	row, err := db.Find(dk)
	require.NoError(t, err)
	require.Equal(t, dk.WorkspaceUUID, row.WorkspaceUUID)
}

func writeAgentCredentialFixture(t *testing.T, token string, identity agentIdentity) string {
	t.Helper()
	digest := sha256.Sum256([]byte(token))
	data, err := json.Marshal([]agentCredential{{agentIdentity: identity, TokenSHA256: hex.EncodeToString(digest[:])}})
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "credentials.json")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}
