// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package compact

import (
	"bytes"
	"testing"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
)

func TestBodyDumpLazyBuffers(t *testing.T) {
	// A body on the memory/HTTP path only needs its encoding buffer.
	b := &Body{SendBuf: make([]byte, 8192), selfBuffer: bufOnwerSelf}
	b.CacheData = CacheData{
		PayloadType: int32(point.Protobuf), Category: int32(point.Metric), Pts: 1,
		Payload: []byte("payload"), RawLen: 7,
		Headers: []*HTTPHeader{{Key: "X-Global-Tags", Value: "host=application,category=metric"}},
		DynURL:  "http://example.invalid/v1/write/metric?token=test-buffer",
	}
	for _, payload := range [][]byte{[]byte("payload"), bytes.Repeat([]byte("x"), 4096)} {
		b.Payload = payload
		b.CacheData.RawLen = int32(len(payload))
		encoded, err := b.Dump()
		require.NoError(t, err)
		var got CacheData
		require.NoError(t, got.Unmarshal(encoded))
		require.Equal(t, b.CacheData, got)
		require.Less(t, cap(b.MarshalBuf), len(b.SendBuf), "small cache records should not reserve the full packet limit")
	}

	// Keep the existing maximum cache-record size check, including metadata.
	b.Headers[0].Value = string(bytes.Repeat([]byte("x"), 8192))
	_, err := b.Dump()
	require.Error(t, err)
}

func TestBodyBufferCapacityReuse(t *testing.T) {
	b := &Body{}
	withSendBuffer(128)(b)
	withSendBuffer(8192)(b)
	require.Len(t, b.SendBuf, 8192, "a smaller pooled buffer must grow for the next batch")
	require.Nil(t, b.MarshalBuf)
	b.Payload = []byte("payload")
	_, err := b.Dump()
	require.NoError(t, err)
	require.Less(t, len(b.MarshalBuf), len(b.SendBuf))
	// A pooled encoder body can next serve a WAL reader with a smaller limit.
	WithNewBuffer(512)(b)
	require.Len(t, b.SendBuf, 512, "a larger pooled buffer must not increase the next batch's limit")
	require.Len(t, b.MarshalBuf, 512+512/10)
	WithNewBuffer(8192)(b)
	withSendBuffer(512)(b)
	b.Payload = bytes.Repeat([]byte("x"), 1024)
	_, err = b.Dump()
	require.Error(t, err, "a retained large marshal buffer must not bypass the current packet limit")
}
