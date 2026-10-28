// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

func TestLogLineFramer(t *testing.T) {
	f := &logLineFramer{}
	raw := []byte("INFO 中文 token=secret GET /v1/check/token/path-secret\n\nERROR next\n")
	var got string
	// Every UTF-8 code point and sensitive value crosses a transport boundary.
	for _, b := range raw {
		text, err := f.push([]byte{b})
		require.NoError(t, err)
		got += text
	}
	require.Contains(t, got, "中文")
	require.NotContains(t, got, "secret")
	require.Contains(t, got, "\n\nERROR next\n")
	require.Empty(t, f.pending)
}
func TestLogLineFramerBoundsIncompleteLines(t *testing.T) {
	f := &logLineFramer{}
	_, err := f.push([]byte(strings.Repeat("x", maxLogLineBytes+1)))
	require.Error(t, err)
	require.Empty(t, f.pending)
}

func TestForwardLogFramesPreservesSplitUTF8AndSecrets(t *testing.T) {
	front, browser := newTestWebsocketPair(t)
	defer front.Close()
	defer browser.Close()
	agentServer, agent := newTestWebsocketPair(t)
	defer agentServer.Close()
	defer agent.Close()
	done := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- forwardDatakitLogMessages(front, agentServer, ws.GetDatakitLogTailAction, done, true)
	}()
	payload := []byte("INFO 中文 token=secret\n")
	for _, value := range payload {
		chunk := []byte{value}
		data := &ws.WebsocketMessage{Action: ws.GetDatakitLogTailAction, Data: &ws.DCAResponse{Success: true, Code: 200, Content: &chunk}}
		require.NoError(t, agent.WriteMessage(websocket.TextMessage, data.Bytes()))
	}
	require.NoError(t, browser.SetReadDeadline(time.Now().Add(time.Second)))
	_, body, err := browser.ReadMessage()
	require.NoError(t, err)
	var frame logStreamFrame
	require.NoError(t, json.Unmarshal(body, &frame))
	require.Equal(t, "lines", frame.Kind)
	require.Contains(t, frame.Text, "中文")
	require.NotContains(t, frame.Text, "secret")
	close(done)
	require.NoError(t, <-result)
}

func TestForwardLogSnapshotAndOffsetChunks(t *testing.T) {
	front, browser := newTestWebsocketPair(t)
	defer front.Close()
	defer browser.Close()
	upstream, agent := newTestWebsocketPair(t)
	defer upstream.Close()
	defer agent.Close()
	done := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- forwardDatakitLogMessages(front, upstream, ws.GetDatakitLogTailAction, done, true) }()
	page := logStreamFrame{Protocol: "dca-log-v1", Kind: "page", Text: "INFO token=secret\n", File: "identity", Start: 100, End: 118, Offsets: []int64{100}, HasMore: true}
	send := func(content interface{}) {
		response := &ws.DCAResponse{Success: true, Code: 200, Content: content}
		require.NoError(t, agent.WriteMessage(websocket.TextMessage, (&ws.WebsocketMessage{Action: ws.GetDatakitLogTailAction, Data: response}).Bytes()))
	}
	send(page)
	require.NoError(t, browser.SetReadDeadline(time.Now().Add(time.Second)))
	_, body, err := browser.ReadMessage()
	require.NoError(t, err)
	var frame logStreamFrame
	require.NoError(t, json.Unmarshal(body, &frame))
	require.Equal(t, page.Offsets, frame.Offsets)
	require.Equal(t, "identity", frame.File)
	require.NotContains(t, frame.Text, "secret")
	payload := []byte("WARN 中文 password=secret\n\n")
	for i, value := range payload {
		send(struct {
			Protocol string `json:"protocol"`
			Kind     string `json:"kind"`
			Start    int64  `json:"start"`
			Data     []byte `json:"data"`
		}{"dca-log-v1", "chunk", int64(118 + i), []byte{value}})
	}
	_, body, err = browser.ReadMessage()
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, &frame))
	require.Equal(t, []int64{118}, frame.Offsets)
	require.Contains(t, frame.Text, "中文")
	require.NotContains(t, frame.Text, "secret")
	_, body, err = browser.ReadMessage()
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(body, &frame))
	require.Equal(t, []int64{118 + int64(len(payload)) - 1}, frame.Offsets)
	close(done)
	require.NoError(t, <-result)
}
