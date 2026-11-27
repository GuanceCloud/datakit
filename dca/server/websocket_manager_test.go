// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

// Call after replacing global state and before registering peer cleanups.
// Cleanup runs in reverse order: close peers, stop the manager, restore globals/DB.
func startTestManager(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Manager.run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func replaceManagerState(t *testing.T, register chan *Client, unregister chan *Client, clients map[string]*Client, websocketConns map[string]*pendingWebsocketConn) {
	t.Helper()

	oldRegister := Manager.Register
	oldUnregister := Manager.Unregister
	oldClients := Manager.Clients
	oldWebsocketConns := Manager.WebsocketConns

	Manager.Register = register
	Manager.Unregister = unregister
	Manager.Clients = clients
	Manager.WebsocketConns = websocketConns

	t.Cleanup(func() {
		Manager.Register = oldRegister
		Manager.Unregister = oldUnregister
		Manager.Clients = oldClients
		Manager.WebsocketConns = oldWebsocketConns
	})
}

func TestClientManagerWebsocketConnChannels(t *testing.T) {
	parent := &Client{ID: "parent"}
	manager := &ClientManager{Clients: map[string]*Client{parent.ID: parent}, WebsocketConns: map[string]*pendingWebsocketConn{}}
	ch := manager.initWebsocketConnChan("conn-chan", parent)

	serverConn, clientConn := newTestWebsocketPair(t)
	defer serverConn.Close() //nolint:errcheck
	defer clientConn.Close() //nolint:errcheck

	require.NoError(t, manager.addWebsocketConnChan("conn-chan", serverConn, agentIdentity{}))
	require.Same(t, serverConn, <-ch)

	manager.deleteWebsocketConnChan("conn-chan")
	_, ok := manager.WebsocketConns["conn-chan"]
	require.False(t, ok)

	require.Error(t, manager.addWebsocketConnChan("missing", serverConn, agentIdentity{}))
	manager.deleteWebsocketConnChan("missing")
}

func TestClientManagerRejectsReusedWebsocketTicket(t *testing.T) {
	parent := &Client{ID: "parent"}
	manager := &ClientManager{Clients: map[string]*Client{parent.ID: parent}, WebsocketConns: map[string]*pendingWebsocketConn{}}
	ch := manager.initWebsocketConnChan("conn-chan", parent)

	firstServerConn, firstClientConn := newTestWebsocketPair(t)
	defer firstServerConn.Close() //nolint:errcheck
	defer firstClientConn.Close() //nolint:errcheck
	secondServerConn, secondClientConn := newTestWebsocketPair(t)
	defer secondServerConn.Close() //nolint:errcheck
	defer secondClientConn.Close() //nolint:errcheck

	require.NoError(t, manager.addWebsocketConnChan("conn-chan", firstServerConn, agentIdentity{}))
	require.Same(t, firstServerConn, <-ch)
	require.Error(t, manager.addWebsocketConnChan("conn-chan", secondServerConn, agentIdentity{}))
}

func TestClientManagerAction(t *testing.T) {
	manager := &ClientManager{Clients: map[string]*Client{}}
	dk := newTestDataKit("manager-action")

	_, err := manager.Action("action", nil, nil)
	require.Error(t, err)

	_, err = manager.Action("action", dk, nil)
	require.Error(t, err)

	client := newTestClientForRequest()
	client.DataKit = dk
	manager.Clients[dk.ConnID] = client
	ActionHandlerMap["manager-test-action"] = func(*Client, *ws.DataKit, *gin.Context) (any, error) {
		return &ws.DCAResponse{Success: true, Code: 200}, nil
	}
	t.Cleanup(func() { delete(ActionHandlerMap, "manager-test-action") })

	ctx, _ := newGinTestContext(http.MethodGet, "/api/datakit/test", nil)
	resp, err := manager.Action("manager-test-action", dk, ctx)
	require.NoError(t, err)
	require.True(t, resp.Success)

	ActionHandlerMap["manager-test-action"] = getActionHandler("manager-test-action")
	close(client.Close)
	resp, err = manager.Action("manager-test-action", dk, ctx)
	require.ErrorIs(t, err, ErrDatakitOffline)
	require.Nil(t, resp)
}

func TestClosingPendingWebsocketTicketClosesUnusedConnection(t *testing.T) {
	parent := &Client{ID: "parent"}
	manager := &ClientManager{Clients: map[string]*Client{parent.ID: parent}, WebsocketConns: map[string]*pendingWebsocketConn{}}
	manager.initWebsocketConnChan("new-conn", parent)
	serverConn, clientConn := newTestWebsocketPair(t)
	defer clientConn.Close() //nolint:errcheck
	require.NoError(t, manager.addWebsocketConnChan("new-conn", serverConn, agentIdentity{}))
	manager.deleteWebsocketConnChan("new-conn")
	require.Error(t, serverConn.WriteMessage(websocket.TextMessage, []byte("closed")))
}

func TestGetNewWebsocketConn(t *testing.T) {
	replaceManagerState(t, Manager.Register, Manager.Unregister, map[string]*Client{}, map[string]*pendingWebsocketConn{})

	dk := newTestDataKit("new-ws")
	client := newTestClientForRequest()
	client.ID = dk.ConnID
	client.DataKit = dk
	Manager.Clients[dk.ConnID] = client

	var clientSideConn *websocket.Conn
	go func() {
		raw := <-client.Send
		msg := ws.WebsocketMessage{Data: &ActionData{}}
		require.NoError(t, json.Unmarshal(raw, &msg))
		data := msg.Data.(*ActionData)
		require.Equal(t, ws.NewWebsocketConnectionAction, msg.Action)
		require.Equal(t, ws.GetDatakitLogTailAction, data.Query.Get(ws.HeaderWebsocketAction))

		serverConn, clientConn := newTestWebsocketPair(t)
		clientSideConn = clientConn
		require.NoError(t, Manager.addWebsocketConnChan(data.Query.Get(ws.HeaderNewWebSocketConnectionID), serverConn, agentIdentity{}))
	}()

	conn, err := getNewWebsocketConn(context.Background(), dk, ws.GetDatakitLogTailAction, nil)
	require.NoError(t, err)
	require.NotNil(t, conn)
	require.NoError(t, conn.Close())
	if clientSideConn != nil {
		require.NoError(t, clientSideConn.Close())
	}

	_, err = getNewWebsocketConn(context.Background(), newTestDataKit("missing-client"), ws.GetDatakitLogTailAction, nil)
	require.Error(t, err)
}

func TestActiveLogConnectionsCloseWhenParentRetires(t *testing.T) {
	for _, replace := range []bool{false, true} {
		name := "exit"
		if replace {
			name = "replacement"
		}
		t.Run(name, func(t *testing.T) {
			withTestDatakitDB(t)
			main, _ := newTestWebsocketPair(t)
			dk := newTestDataKit("host")
			owner := &Client{ID: dk.ConnID, DataKit: dk, Socket: main, Close: make(chan interface{})}
			replaceManagerState(t, make(chan *Client, 1), make(chan *Client, 1),
				map[string]*Client{owner.ID: owner}, map[string]*pendingWebsocketConn{})

			front, browser := newTestWebsocketPair(t)
			upstreamTail, agentTail := newTestWebsocketPair(t)
			upstreamDownload, agentDownload := newTestWebsocketPair(t)
			_, err := owner.takeLogConnection(upstreamTail, front)
			require.NoError(t, err)
			_, err = owner.takeLogConnection(upstreamDownload, nil)
			require.NoError(t, err)

			if replace {
				otherWorkspace := *dk
				otherWorkspace.WorkspaceUUID = "new-workspace"
				require.True(t, Manager.registerClient(&Client{
					ID: owner.ID, DataKit: &otherWorkspace, replacementFor: owner,
				}))
			} else {
				owner.Exit()
			}

			for _, conn := range []*websocket.Conn{browser, agentTail, agentDownload} {
				require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
				_, _, err := conn.ReadMessage()
				require.Error(t, err)
				var netErr net.Error
				if errors.As(err, &netErr) {
					require.False(t, netErr.Timeout(), "connection was not closed")
				}
			}
		})
	}
}

func TestClientReadAndWrite(t *testing.T) {
	replaceManagerState(t, Manager.Register, make(chan *Client, 3), Manager.Clients, Manager.WebsocketConns)

	serverConn, clientConn := newTestWebsocketPair(t)
	client := &Client{
		ID:      "read-client",
		Socket:  serverConn,
		Send:    make(chan []byte, 1),
		Receive: map[int64]chan []byte{1: make(chan []byte, 1)},
		Close:   make(chan interface{}),
		DataKit: newTestDataKit("read-client"),
		Timeout: time.Second,
	}

	go client.Read()
	msg := ws.WebsocketMessage{
		ID:     1,
		Action: ws.GetDatakitStatsAction,
		Data:   &ws.DCAResponse{Success: true, Code: 200},
	}
	require.NoError(t, clientConn.WriteMessage(websocket.TextMessage, msg.Bytes()))
	require.JSONEq(t, string(msg.Bytes()), string(<-client.Receive[1]))
	require.NoError(t, clientConn.Close())
	select {
	case <-client.Close:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for client read exit")
	}

	serverConn, clientConn = newTestWebsocketPair(t)
	writeClient := &Client{
		ID:      "write-client",
		Socket:  serverConn,
		Send:    make(chan []byte, 1),
		Close:   make(chan interface{}),
		DataKit: newTestDataKit("write-client"),
		Timeout: time.Second,
	}
	writeDone := make(chan struct{})
	go func() {
		defer close(writeDone)
		writeClient.Write()
	}()
	writeClient.Send <- []byte("hello")
	_, body, err := clientConn.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, []byte("hello"), body)
	close(writeClient.Close)
	select {
	case <-writeDone:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for client write exit")
	}
	require.NoError(t, clientConn.Close())
	require.NoError(t, serverConn.Close())

	serverConn, clientConn = newTestWebsocketPair(t)
	closeSendClient := &Client{
		ID:      "close-send-client",
		Socket:  serverConn,
		Send:    make(chan []byte),
		Close:   make(chan interface{}),
		DataKit: newTestDataKit("close-send-client"),
		Timeout: time.Second,
	}
	closeSendDone := make(chan struct{})
	go func() {
		defer close(closeSendDone)
		closeSendClient.Write()
	}()
	close(closeSendClient.Send)
	messageType, _, err := clientConn.ReadMessage()
	if err == nil {
		require.Equal(t, websocket.CloseMessage, messageType)
	} else {
		require.True(t, websocket.IsCloseError(err, websocket.CloseNoStatusReceived))
	}
	select {
	case <-closeSendClient.Close:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for closed send client exit")
	}
	select {
	case <-closeSendDone:
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for closed send client write exit")
	}
	require.NoError(t, clientConn.Close())
}

func TestClientReceiveMessageBranches(t *testing.T) {
	db := withTestDatakitDB(t)
	dk := newTestDataKit("receive-branches")
	require.NoError(t, db.Insert(dk))

	client := newTestClientForRequest()
	client.DataKit = dk
	client.ID = dk.ConnID
	replaceManagerState(t, Manager.Register, Manager.Unregister,
		map[string]*Client{client.ID: client}, Manager.WebsocketConns)
	client.receiveMessage([]byte("{bad-json"))

	client.receiveMessage((&ws.WebsocketMessage{
		ID:     99,
		Action: ws.GetDatakitStatsAction,
		Data:   &ws.DCAResponse{},
	}).Bytes())

	client.receiveMessage((&ws.WebsocketMessage{
		ID:     0,
		Action: ws.UpdateDatakitStatus,
		Data:   &ws.ActionData{Query: mapValues("status", ws.StatusStopped.String())},
	}).Bytes())
	found, err := db.Find(dk)
	require.NoError(t, err)
	require.Equal(t, ws.StatusStopped, found.Status)
}

func TestClientManagerStartRegisterAndUnregister(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, make(chan *Client, 10), make(chan *Client, 10), map[string]*Client{}, map[string]*pendingWebsocketConn{})

	startTestManager(t)

	serverConn, clientConn := newTestWebsocketPair(t)
	defer clientConn.Close() //nolint:errcheck
	dk := newTestDataKit("manager-start")
	client := &Client{ID: dk.ConnID, Socket: serverConn, DataKit: dk}
	Manager.Register <- client
	require.Eventually(t, func() bool {
		_, ok := Manager.getClient(dk.ConnID)
		return ok
	}, time.Second, 10*time.Millisecond)
	found, err := db.Find(dk)
	require.NoError(t, err)
	require.NotNil(t, found)

	duplicateServerConn, duplicateClientConn := newTestWebsocketPair(t)
	defer duplicateClientConn.Close() //nolint:errcheck
	Manager.Register <- &Client{ID: dk.ConnID, Socket: duplicateServerConn, DataKit: dk}
	require.Eventually(t, func() bool {
		return duplicateServerConn.WriteMessage(websocket.TextMessage, []byte("closed")) != nil
	}, time.Second, 10*time.Millisecond)

	Manager.Unregister <- client
	require.Eventually(t, func() bool {
		_, ok := Manager.getClient(dk.ConnID)
		return !ok
	}, time.Second, 10*time.Millisecond)
}

// A connection rejected as duplicated exits with the same conn id as the live
// session it collided with: its unregistration must not take that session (and
// its row) down, otherwise a live datakit loses its management session.
func TestUnregisterKeepsLiveSessionOfRejectedDuplicate(t *testing.T) {
	db := withTestDatakitDB(t)

	dk := newTestDataKit("owned-session")
	require.NoError(t, db.Insert(dk))

	owner := newTestClientForRequest()
	owner.ID = dk.ConnID
	owner.DataKit = dk

	duplicate := newTestClientForRequest()
	duplicate.ID = dk.ConnID // a rejected duplicate shares the conn id
	duplicate.DataKit = dk

	manager := &ClientManager{Clients: map[string]*Client{dk.ConnID: owner}}

	require.False(t, manager.unregisterClient(duplicate),
		"a rejected duplicate does not own the session")
	_, ok := manager.Clients[dk.ConnID]
	require.True(t, ok, "the live session must survive the rejected duplicate")

	found, err := db.Find(dk)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, ws.StatusRunning, found.Status,
		"the row of the live session must stay running")

	// the owner still ends its own session
	require.True(t, manager.unregisterClient(owner))
	_, ok = manager.Clients[dk.ConnID]
	require.False(t, ok)

	found, err = db.Find(dk)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, ws.StatusOffline, found.Status)
}

// Register and unregister are two independent channels, so the unregistration
// may be processed first: a client that already exited must not be published as
// a live session.
func TestRegisterSkipsExitedClient(t *testing.T) {
	db := withTestDatakitDB(t)

	dk := newTestDataKit("exited-client")
	client := newTestClientForRequest()
	client.ID = dk.ConnID
	client.DataKit = dk
	// Exit() marks the session before it queues the unregistration
	client.exited.Store(true)

	manager := &ClientManager{Clients: map[string]*Client{}}

	require.False(t, manager.registerClient(client), "an exited client must not be registered")
	_, ok := manager.Clients[dk.ConnID]
	require.False(t, ok)

	found, err := db.Find(dk)
	require.NoError(t, err)
	require.Nil(t, found, "no row may be published for an exited client")

	// a client without a datakit cannot become a session either
	noDatakit := newTestClientForRequest()
	noDatakit.DataKit = nil
	require.False(t, manager.registerClient(noDatakit))
}

// Exit has to mark the session as exited (registerClient relies on it, the
// unregistration may be processed first) and still queue the unregistration.
func TestExitMarksSessionExited(t *testing.T) {
	unregister := make(chan *Client, 1)
	replaceManagerState(t, make(chan *Client, 4), unregister,
		map[string]*Client{}, map[string]*pendingWebsocketConn{})

	serverConn, clientConn := newTestWebsocketPair(t)
	defer clientConn.Close() //nolint:errcheck

	client := &Client{
		ID:      "exited-session",
		Socket:  serverConn,
		Close:   make(chan interface{}),
		DataKit: newTestDataKit("exited-session"),
	}
	client.Exit()

	require.True(t, client.exited.Load(), "Exit must mark the session as exited")

	select {
	case queued := <-unregister:
		require.Same(t, client, queued)
	default:
		t.Fatal("the unregistration was not queued")
	}
}

func TestWebsocketHandlerRejectsBadDatakitHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/ws", websocketHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set(ws.HeaderDatakit, "{bad-json")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set(ws.HeaderDatakit, "{}")
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestWebsocketHandlerRejectsWhenRegisterQueueIsFull(t *testing.T) {
	replaceManagerState(t, make(chan *Client, 1), make(chan *Client, 1), map[string]*Client{}, map[string]*pendingWebsocketConn{})
	Manager.Register <- &Client{}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/ws", websocketHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	router.ServeHTTP(w, req)
	resp := decodeDCAResponse(t, w.Body.String())
	require.False(t, resp.Success)
	require.EqualValues(t, http.StatusTooManyRequests, resp.Code)
}

func TestWebsocketHandlerUpgradeFailureAfterValidHeader(t *testing.T) {
	replaceManagerState(t, make(chan *Client, 1), make(chan *Client, 1), map[string]*Client{}, map[string]*pendingWebsocketConn{})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/ws", websocketHandler)

	dk := newTestDataKit("upgrade-failure")
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	req.Header.Set(ws.HeaderDatakit, string(dk.Bytes()))
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestWebsocketHandlerAcceptsDatakitAndNewConnection(t *testing.T) {
	db := withTestDatakitDB(t)
	replaceManagerState(t, make(chan *Client, 1), make(chan *Client, 1), map[string]*Client{}, map[string]*pendingWebsocketConn{})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/ws", websocketHandler)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	dk := newTestDataKit("handler-main")
	header := http.Header{}
	header.Set(ws.HeaderDatakit, string(dk.Bytes()))
	clientConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", header)
	require.NoError(t, err)

	registered := <-Manager.Register
	require.Equal(t, dk.ConnID, registered.ID)
	require.Equal(t, ws.StatusRunning, registered.DataKit.Status)
	require.NoError(t, db.Insert(registered.DataKit))
	defer clientConn.Close() //nolint:errcheck
	Manager.Lock()
	Manager.Clients[registered.ID] = registered
	Manager.Unlock()
	ch := Manager.initWebsocketConnChan("extra-conn", registered)
	defer Manager.deleteWebsocketConnChan("extra-conn")

	header = http.Header{}
	header.Set(ws.HeaderNewWebSocketConnectionID, "extra-conn")
	extraConn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", header)
	require.NoError(t, err)
	serverExtraConn := <-ch
	require.NoError(t, serverExtraConn.Close())
	require.NoError(t, extraConn.Close())
}
