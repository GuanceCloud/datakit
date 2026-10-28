//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestSoakHTTPMessagesPreserveWireAccounting(t *testing.T) {
	request, response := soakMessages(true)
	if len(request) != 128 || len(response) != 128 {
		t.Fatal("wire byte accounting changed")
	}
	parsedRequest, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(request)))
	if err != nil {
		t.Fatal(err)
	}
	if parsedRequest.Method != "GET" || parsedRequest.URL.Path != "/soak-http" {
		t.Fatal(parsedRequest)
	}
	parsedResponse, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(response)), parsedRequest)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(parsedResponse.Body)
	if err != nil || len(body) != 0 || parsedResponse.StatusCode != 200 {
		t.Fatal("invalid HTTP response", err)
	}
	if err := parsedResponse.Body.Close(); err != nil {
		t.Fatal(err)
	}
	rawRequest, rawResponse := soakMessages(false)
	if len(rawRequest) != 128 || !bytes.Equal(rawRequest, rawResponse) {
		t.Fatal("raw echo workload changed")
	}
}

func TestSoakHTTPConnectionHandlesFragmentedKeepAlive(t *testing.T) {
	request, response := soakMessages(true)
	client, server := net.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); serveSoakConnection(server, request, response, true) }()
	defer client.Close() //nolint:errcheck
	if err := client.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	for round := 0; round < 3; round++ {
		for _, part := range [][]byte{request[:13], request[13:]} {
			if _, err := client.Write(part); err != nil {
				t.Fatal(err)
			}
		}
		reply := make([]byte, len(response))
		if _, err := io.ReadFull(client, reply); err != nil || !bytes.Equal(reply, response) {
			t.Fatal("fragmented transaction failed", round, err)
		}
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("fixture retained a closed connection")
	}
}
