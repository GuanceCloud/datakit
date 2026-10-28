//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"bytes"
	"io"
	"net"
	"strings"
)

// Keep the original 128-byte accounting while making every completed exchange
// a valid HTTP transaction. The raw soak remains unchanged unless requested.
func soakMessages(httpTraffic bool) ([]byte, []byte) {
	if !httpTraffic {
		payload := make([]byte, 128)
		return payload, payload
	}
	pad := func(header string) []byte {
		header += "X-Padding: "
		return []byte(header + strings.Repeat("x", 128-len(header)-4) + "\r\n\r\n")
	}
	return pad("GET /soak-http HTTP/1.1\r\nHost: native.test\r\n"),
		pad("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n")
}

func serveSoakConnection(conn net.Conn, request, response []byte, httpTraffic bool) {
	defer conn.Close() //nolint:errcheck
	if !httpTraffic {
		_, _ = io.Copy(conn, conn)
		return
	}
	incoming := make([]byte, len(request))
	for {
		if _, err := io.ReadFull(conn, incoming); err != nil || !bytes.Equal(incoming, request) {
			return
		}
		if written, err := conn.Write(response); err != nil || written != len(response) {
			return
		}
	}
}
