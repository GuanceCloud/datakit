// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"bytes"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tinylib/msgp/msgp"
	"github.com/ugorji/go/codec"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func TestClientStatsDecodeAllocationBound(t *testing.T) {
	largeArray := make([]interface{}, 1<<16)
	for _, tc := range []struct {
		name  string
		stats interface{}
	}{
		{"buckets", largeArray},
		{"entries", []interface{}{map[string]interface{}{"Stats": largeArray}}},
		{"tags", []interface{}{map[string]interface{}{"Stats": []interface{}{map[string]interface{}{"PeerTags": largeArray}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body []byte
			payload := map[string]interface{}{"RuntimeID": "allocation-test", "Sequence": 1, "Stats": tc.stats}
			require.NoError(t, codec.NewEncoderBytes(&body, &codec.MsgpackHandle{}).Encode(payload))
			result := testing.Benchmark(func(b *testing.B) {
				b.Helper()
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, err := decodeClientStats(body); err == nil {
						b.Fatal("oversize array was accepted")
					}
				}
			})
			t.Logf("%d-byte payload: %d B/decode", len(body), result.AllocedBytesPerOp())
			require.Less(t, result.AllocedBytesPerOp(), int64(64<<10))
			ipt := defaultInput()
			ipt.ClientStatsEnable = true
			feed := dkio.NewMockedFeeder()
			ipt.feeder = feed
			require.Equal(t, http.StatusRequestEntityTooLarge, postStats(ipt, body).Code)
			_, err := feed.AnyPoints(time.Millisecond)
			require.ErrorIs(t, err, dkio.ErrTimeout)
		})
	}
}

func TestClientStatsDecodeCumulativeLimits(t *testing.T) {
	payload := statsPayload(t)
	payload.Stats[0].Stats = make([]clientStatsEntry, maxStatsEntries)
	_, err := decodeClientStats(encodeStats(t, payload))
	require.NoError(t, err)
	payload.Stats = append(payload.Stats, clientStatsBucket{Stats: []clientStatsEntry{{}}})
	_, err = decodeClientStats(encodeStats(t, payload))
	require.ErrorIs(t, err, errStatsLimit)

	// Repeated map fields must consume one cumulative budget even if the typed
	// decoder would overwrite the previous slice.
	body := msgp.AppendMapHeader(nil, 2)
	for i := 0; i < 2; i++ {
		body = msgp.AppendString(body, "Stats")
		body = msgp.AppendArrayHeader(body, maxStatsBuckets)
		body = append(body, bytes.Repeat([]byte{0x80}, maxStatsBuckets)...)
	}
	_, err = decodeClientStats(body)
	require.ErrorIs(t, err, errStatsLimit)

	payload = statsPayload(t)
	payload.Stats[0].Stats[0].PeerTags = make([]string, maxStatsTags)
	payload.Stats[0].Stats[0].AdditionalMetricTags = []string{"extra:value"}
	_, err = decodeClientStats(encodeStats(t, payload))
	require.ErrorIs(t, err, errStatsLimit)
}

func TestClientStatsDecodeMalformedStructure(t *testing.T) {
	valid := encodeStats(t, statsPayload(t))
	for _, body := range [][]byte{
		{0xdf, 0xff, 0xff, 0xff, 0xff},
		{0x81, 0xa5, 'S', 't', 'a', 't', 's', 0xdd, 0xff, 0xff, 0xff, 0xff},
		valid[:len(valid)-1],
		append(append([]byte(nil), valid...), msgp.AppendArrayHeader(nil, 1<<16)...),
	} {
		_, err := decodeClientStats(body)
		require.Error(t, err)
	}
}

func FuzzClientStatsDecode(f *testing.F) {
	f.Add([]byte{0x80})
	f.Add([]byte{0x81, 0xa5, 'S', 't', 'a', 't', 's', 0x90})
	f.Fuzz(func(t *testing.T, body []byte) {
		if len(body) > maxStatsBody {
			t.Skip()
		}
		_, _ = decodeClientStats(body)
	})
}
