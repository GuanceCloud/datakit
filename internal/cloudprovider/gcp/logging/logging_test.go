// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package logging

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOptionalMetadataDoesNotRejectBatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"entries":[
			{"textPayload":"valid body","trace":42,"spanId":[],"traceSampled":"false","labels":true,"httpRequest":"bad"},
			{"jsonPayload":{"message":"structured","number":9007199254740993},"traceSampled":false},
			{"textPayload":"absent"}]}`)
	}))
	defer server.Close()
	var entries []Entry
	err := WalkEntries(context.Background(), server.Client(), Config{
		ProjectID: "project", ClusterName: "cluster", Location: "region", Endpoint: server.URL,
	}, time.Now().Add(-time.Minute), time.Now(), func(entry *Entry) error { entries = append(entries, *entry); return nil })
	require.NoError(t, err)
	require.Len(t, entries, 3)
	assert.Equal(t, "valid body", Message(&entries[0]))
	assert.JSONEq(t, `{"message":"structured","number":9007199254740993}`, Message(&entries[1]))
	assert.Equal(t, "false", string(entries[1].TraceSampled))
	assert.Empty(t, entries[2].TraceSampled)
}

func TestMetadataPreservesLegacyEntryKey(t *testing.T) {
	// This is the serialized pre-metadata Entry shape, including its zero fields.
	legacy := `{"logName":"stdout","timestamp":"now","receiveTimestamp":"","insertId":"","severity":"","textPayload":"body","jsonPayload":null,"protoPayload":null,"resource":{"type":"","labels":null}}`
	var entry Entry
	require.NoError(t, json.Unmarshal([]byte(legacy), &entry))
	hash := sha256.Sum256([]byte(legacy))
	want := hex.EncodeToString(hash[:])
	assert.Equal(t, want, EntryKey(&entry))
	entry.Trace = json.RawMessage(`"original trace"`)
	entry.SpanID = json.RawMessage(`99`)
	entry.TraceSampled = json.RawMessage(`false`)
	entry.Labels = json.RawMessage(`{"key":"value"}`)
	entry.HTTPRequest = json.RawMessage(`{"status":200}`)
	assert.Equal(t, want, EntryKey(&entry))
	entry.InsertID = "insert"
	assert.Equal(t, "now\x00insert", EntryKey(&entry))
}
