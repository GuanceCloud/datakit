// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package logging

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

const (
	DefaultEndpoint = "https://logging.googleapis.com"
)

type Config struct {
	ProjectID   string
	ClusterName string
	Location    string
	Endpoint    string
}

type ListRequest struct {
	ResourceNames []string `json:"resourceNames"`
	Filter        string   `json:"filter"`
	OrderBy       string   `json:"orderBy"`
	PageSize      int      `json:"pageSize"`
	PageToken     string   `json:"pageToken,omitempty"`
}

type Entry struct {
	LogName          string `json:"logName"`
	Timestamp        string `json:"timestamp"`
	ReceiveTimestamp string `json:"receiveTimestamp"`
	InsertID         string `json:"insertId"`
	Severity         string `json:"severity"`

	TextPayload  string          `json:"textPayload"`
	JSONPayload  json.RawMessage `json:"jsonPayload"`
	ProtoPayload json.RawMessage `json:"protoPayload"`

	Resource struct {
		Type   string            `json:"type"`
		Labels map[string]string `json:"labels"`
	} `json:"resource"`

	// Optional metadata is decoded separately so a wrong type cannot reject
	// an otherwise valid entry or the entire entries:list response.
	Trace        json.RawMessage `json:"trace,omitempty"`
	SpanID       json.RawMessage `json:"spanId,omitempty"`
	TraceSampled json.RawMessage `json:"traceSampled,omitempty"`
	Labels       json.RawMessage `json:"labels,omitempty"`
	HTTPRequest  json.RawMessage `json:"httpRequest,omitempty"`
}

func Timestamp(entry *Entry) (time.Time, bool) {
	if entry == nil {
		return time.Time{}, false
	}
	for _, value := range []string{entry.Timestamp, entry.ReceiveTimestamp} {
		if value == "" {
			continue
		}
		timestamp, err := time.Parse(time.RFC3339Nano, value)
		if err == nil {
			return timestamp, true
		}
	}
	return time.Time{}, false
}

func EntryKey(entry *Entry) string {
	if entry == nil {
		return ""
	}
	if entry.InsertID != "" && entry.Timestamp != "" {
		return entry.Timestamp + "\x00" + entry.InsertID
	}
	// Preserve the fallback key used before optional metadata was collected.
	content := *entry
	content.Trace, content.SpanID, content.TraceSampled = nil, nil, nil
	content.Labels, content.HTTPRequest = nil, nil
	data, _ := json.Marshal(&content)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func Message(entry *Entry) string {
	if entry == nil {
		return ""
	}
	if entry.TextPayload != "" {
		return entry.TextPayload
	}
	for _, payload := range []json.RawMessage{entry.JSONPayload, entry.ProtoPayload} {
		if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
			continue
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, payload); err == nil {
			return compact.String()
		}
		return string(payload)
	}
	return ""
}
