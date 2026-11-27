// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package websocket

import (
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// ValidAgentToken accepts a 32-byte random token encoded as hex.
func ValidAgentToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	var decoded [32]byte
	_, err := hex.Decode(decoded[:], []byte(token))
	return err == nil
}

// NewAgentClient configures the optional Agent credential for both DataKit and dk_upgrader.
func NewAgentClient(opts ...func(*Client)) (*Client, error) {
	client, err := NewClient(opts...)
	if err != nil {
		return nil, err
	}
	path := os.Getenv("DK_DCA_AGENT_TOKEN_FILE")
	if path == "" {
		return client, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read DK_DCA_AGENT_TOKEN_FILE: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if !ValidAgentToken(token) {
		return nil, fmt.Errorf("DK_DCA_AGENT_TOKEN_FILE must contain a 32-byte random token encoded as hex")
	}
	address, err := url.Parse(client.websocketAddress)
	if err != nil || address.Scheme != "wss" || address.Host == "" || address.User != nil {
		return nil, fmt.Errorf("DCA Agent authentication requires a valid wss:// server address")
	}
	if client.tlsConfig == nil {
		client.tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else if client.tlsConfig.InsecureSkipVerify {
		return nil, fmt.Errorf("DCA Agent authentication requires server certificate verification")
	}
	client.agentToken = token
	return client, nil
}
