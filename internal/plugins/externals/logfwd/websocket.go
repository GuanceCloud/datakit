// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package logfwd

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"time"

	"github.com/gorilla/websocket"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/logtail"
)

type message struct {
	Type             string                 `json:"type"`
	Source           string                 `json:"source"`
	OutputCategories logtail.Outputs        `json:"output_categories,omitempty"`
	StorageIndex     string                 `json:"storage_index,omitempty"`
	JSONAsFields     bool                   `json:"json_as_fields,omitempty"`
	Pipeline         string                 `json:"pipeline,omitempty"`
	Tags             map[string]string      `json:"tags,omitempty"`
	Fields           map[string]interface{} `json:"fields,omitempty"`
	Log              string                 `json:"log"`
}

func (m *message) json() ([]byte, error) {
	return json.Marshal(m)
}

type websocketClient struct {
	u            *url.URL
	dataCh       chan []byte
	writeTimeout time.Duration
}

func newWebsocketClient(u *url.URL, timeout time.Duration) *websocketClient {
	return &websocketClient{u: u, writeTimeout: timeout, dataCh: make(chan []byte, 64)}
}

func (w *websocketClient) enqueue(ctx context.Context, data []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case w.dataCh <- data:
		return nil
	}
}

// Gorilla applies the handshake deadline after TCP connect, but cancellation must
// also interrupt a peer that accepts TCP and never sends the HTTP upgrade.
func (w *websocketClient) dial(ctx context.Context) (*websocket.Conn, error) {
	dialer := *websocket.DefaultDialer
	var stop func() bool
	dialer.NetDialContext = func(dialCtx context.Context, network, address string) (net.Conn, error) {
		var tcp net.Dialer
		c, err := tcp.DialContext(dialCtx, network, address)
		if err == nil {
			stop = context.AfterFunc(ctx, func() { _ = c.Close() })
		}
		return c, err
	}
	conn, _, err := dialer.DialContext(ctx, w.u.String(), nil)
	if stop != nil {
		stop()
	}
	return conn, err
}

// The writer owns the connection. A failed frame stays current through reconnects.
func (w *websocketClient) start(ctx context.Context) {
	var conn *websocket.Conn
	var interrupt func() bool
	closeConn := func() {
		if conn != nil {
			interrupt()
			_ = conn.Close()
			conn = nil
		}
	}
	defer closeConn()
	var failures int
	var paused time.Time
	for {
		var data []byte
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-w.dataCh:
			if !ok {
				return
			}
			data = msg
		}
		for ctx.Err() == nil {
			var err error
			if conn == nil {
				conn, err = w.dial(ctx)
				if err == nil {
					wire := conn.UnderlyingConn()
					interrupt = context.AfterFunc(ctx, func() { _ = wire.Close() })
				}
			}
			if err == nil {
				err = conn.SetWriteDeadline(time.Now().Add(w.writeTimeout))
				if err == nil {
					err = conn.WriteMessage(websocket.TextMessage, data)
				}
			}
			if err == nil {
				if failures > 0 {
					log.Infof("websocket forwarding resumed after %s and %d failed attempts", time.Since(paused), failures)
					failures = 0
				}
				break
			}
			closeConn()
			failures++
			if failures == 1 {
				paused = time.Now()
				log.Warnf("websocket forwarding paused, retrying current message: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}
