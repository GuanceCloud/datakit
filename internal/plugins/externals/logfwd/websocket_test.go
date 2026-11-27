// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

//go:build linux
// +build linux

package logfwd

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestForwardOutputCategories(t *testing.T) {
	for _, tc := range []struct {
		name       string
		config     string
		categories []string
		wantError  string
	}{
		{name: "default", config: `[{"path":"/var/log/app.log"}]`},
		{
			name:       "security only",
			config:     `[{"path":"/var/log/app.log","output_categories":["security_logging"]}]`,
			categories: []string{"security_logging"},
		},
		{
			name:       "dual output with duplicates",
			config:     `[{"path":"/var/log/app.log","output_categories":["security_logging","logging","logging"]}]`,
			categories: []string{"logging", "security_logging"},
		},
		{
			name:      "empty",
			config:    `[{"path":"/var/log/app.log","output_categories":[]}]`,
			wantError: "output_categories cannot be empty",
		},
		{
			name:      "unknown category",
			config:    `[{"path":"/var/log/app.log","output_categories":["unknown"]}]`,
			wantError: "output_categories accepts only logging and security_logging",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configs, err := parseLogConfigs(tc.config)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			require.Len(t, configs, 1)

			var messages [][]byte
			forward := forwardFunc(configs[0], func(data []byte) error {
				messages = append(messages, data)
				return nil
			})
			require.NoError(t, forward("/var/log/app.log", "audit record", nil))
			require.Len(t, messages, 1)

			var msg struct {
				OutputCategories []string `json:"output_categories"`
			}
			require.NoError(t, json.Unmarshal(messages[0], &msg))
			require.Equal(t, tc.categories, msg.OutputCategories)
		})
	}
}

func TestWebsocketWriteMessageQueueFull(t *testing.T) {
	wsClient := newWebsocketClient(&url.URL{})
	for i := 0; i < cap(wsClient.dataCh); i++ {
		wsClient.dataCh <- []byte("x")
	}

	err := wsClient.writeMessage([]byte("overflow"))
	if err == nil {
		t.Fatal("writeMessage() error = nil, want queue full error")
	}

	if !strings.Contains(err.Error(), "queue full") {
		t.Fatalf("writeMessage() error = %v, want queue full", err)
	}
}

func TestWebsocketWriteMessageAfterClose(t *testing.T) {
	wsClient := newWebsocketClient(&url.URL{})

	if err := wsClient.close(); err != nil {
		t.Fatalf("close() error = %v", err)
	}

	err := wsClient.writeMessage([]byte("closed"))
	if err == nil {
		t.Fatal("writeMessage() error = nil, want closed error")
	}

	if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("writeMessage() error = %v, want closed", err)
	}
}
