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

const logStreamTestIOTimeout = 15 * time.Second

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

func TestForwardLargeLogSnapshotAndRejectOversizedLiveMessage(t *testing.T) {
	front, browser := newTestWebsocketPair(t)
	defer front.Close()   //nolint:errcheck
	defer browser.Close() //nolint:errcheck
	upstream, agent := newTestWebsocketPair(t)
	defer upstream.Close() //nolint:errcheck
	defer agent.Close()    //nolint:errcheck
	upstream.SetReadLimit(maxLogMessageBytes)

	// Cross the normal frame limit while keeping the redaction workload small.
	line := strings.Repeat("snapshot ", 144) + "\n"
	text := strings.Repeat(line, ws.MaxLogPageLines)
	offsets := make([]int64, ws.MaxLogPageLines)
	for i := range offsets {
		offsets[i] = int64(i * len(line))
	}
	page := logStreamFrame{
		Protocol: "dca-log-v1", Kind: "page", Text: text, File: "identity", End: int64(len(text)), Offsets: offsets,
	}
	message := (&ws.WebsocketMessage{
		Action: ws.GetDatakitLogTailAction,
		Data:   &ws.DCAResponse{Success: true, Code: 200, Content: page},
	}).Bytes()
	require.Greater(t, len(message), maxLogMessageBytes)
	require.LessOrEqual(t, len(text), ws.MaxLogPageBytes)

	result := make(chan error, 1)
	go func() { result <- forwardDatakitLogMessages(front, upstream, ws.GetDatakitLogTailAction, nil, true) }()
	require.NoError(t, agent.SetWriteDeadline(time.Now().Add(logStreamTestIOTimeout)))
	require.NoError(t, agent.WriteMessage(websocket.TextMessage, message))
	require.NoError(t, browser.SetReadDeadline(time.Now().Add(logStreamTestIOTimeout)))
	var received logStreamFrame
	require.NoError(t, browser.ReadJSON(&received))
	require.Equal(t, "page", received.Kind)
	require.Equal(t, page.End, received.End)
	require.Equal(t, offsets, received.Offsets)
	require.True(t, received.Text == text, "the browser should receive the complete snapshot")

	checkLogReadLimit(t, upstream, agent, result, maxLogMessageBytes)
}

func TestForwardRejectsOversizedInitialLogFrame(t *testing.T) {
	front, browser := newTestWebsocketPair(t)
	defer front.Close()   //nolint:errcheck
	defer browser.Close() //nolint:errcheck
	upstream, agent := newTestWebsocketPair(t)
	defer upstream.Close() //nolint:errcheck
	defer agent.Close()    //nolint:errcheck
	upstream.SetReadLimit(maxLogMessageBytes)

	result := make(chan error, 1)
	go func() { result <- forwardDatakitLogMessages(front, upstream, ws.GetDatakitLogTailAction, nil, true) }()
	checkLogReadLimit(t, upstream, agent, result, maxLogSnapshotMessageBytes)
}

func checkLogReadLimit(t *testing.T, upstream, agent *websocket.Conn, result <-chan error, limit int) {
	t.Helper()
	require.NoError(t, agent.SetWriteDeadline(time.Now().Add(logStreamTestIOTimeout)))
	written := make(chan error, 1)
	go func() { written <- agent.WriteMessage(websocket.BinaryMessage, make([]byte, limit+1)) }()
	select {
	case err := <-result:
		require.ErrorIs(t, err, websocket.ErrReadLimit)
	case <-time.After(logStreamTestIOTimeout):
		t.Fatal("oversized log message was not rejected")
	}
	require.NoError(t, upstream.Close())
	<-written
}
