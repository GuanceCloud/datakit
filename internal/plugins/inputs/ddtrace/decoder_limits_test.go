// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package ddtrace

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/tinylib/msgp/msgp"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	itrace "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/trace"
)

func TestMsgpackMalformedLengthsBoundedAlloc(t *testing.T) {
	const inflatedCount = 1 << 16

	v04TraceCount := msgp.AppendArrayHeader(nil, inflatedCount)
	v04SpanCount := msgp.AppendArrayHeader(nil, 1)
	v04SpanCount = msgp.AppendArrayHeader(v04SpanCount, inflatedCount)
	v04MapCount := msgp.AppendArrayHeader(nil, 1)
	v04MapCount = msgp.AppendArrayHeader(v04MapCount, 1)
	v04MapCount = msgp.AppendMapHeader(v04MapCount, 1)
	v04MapCount = msgp.AppendString(v04MapCount, "meta")
	v04MapCount = msgp.AppendMapHeader(v04MapCount, inflatedCount)
	v05DictionaryCount := msgp.AppendArrayHeader(nil, 2)
	v05DictionaryCount = msgp.AppendArrayHeader(v05DictionaryCount, inflatedCount)
	v05TraceCount := msgp.AppendArrayHeader(nil, 2)
	v05TraceCount = msgp.AppendArrayHeader(v05TraceCount, 0)
	v05TraceCount = msgp.AppendArrayHeader(v05TraceCount, inflatedCount)
	v05SpanCount := msgp.AppendArrayHeader(nil, 2)
	v05SpanCount = msgp.AppendArrayHeader(v05SpanCount, 0)
	v05SpanCount = msgp.AppendArrayHeader(v05SpanCount, 1)
	v05SpanCount = msgp.AppendArrayHeader(v05SpanCount, inflatedCount)
	v05MapPrefix := msgp.AppendArrayHeader(nil, 2)
	v05MapPrefix = msgp.AppendArrayHeader(v05MapPrefix, 1)
	v05MapPrefix = msgp.AppendString(v05MapPrefix, "")
	v05MapPrefix = msgp.AppendArrayHeader(v05MapPrefix, 1)
	v05MapPrefix = msgp.AppendArrayHeader(v05MapPrefix, 1)
	v05MapPrefix = msgp.AppendArrayHeader(v05MapPrefix, spanPropertyCount)
	v05MapPrefix = append(v05MapPrefix, make([]byte, 9)...)
	v05MetaCount := msgp.AppendMapHeader(append([]byte(nil), v05MapPrefix...), inflatedCount)
	v05MetricsCount := msgp.AppendMapHeader(append([]byte(nil), v05MapPrefix...), 0)
	v05MetricsCount = msgp.AppendMapHeader(v05MetricsCount, inflatedCount)

	tests := []struct {
		name    string
		payload []byte
		decode  func([]byte) error
	}{
		{"v0.4 traces", v04TraceCount, decodeV04},
		{"v0.4 spans", v04SpanCount, decodeV04},
		{"v0.4 meta", v04MapCount, decodeV04},
		{"v0.5 dictionary", v05DictionaryCount, decodeV05},
		{"v0.5 traces", v05TraceCount, decodeV05},
		{"v0.5 spans", v05SpanCount, decodeV05},
		{"v0.5 meta", v05MetaCount, decodeV05},
		{"v0.5 metrics", v05MetricsCount, decodeV05},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := testing.Benchmark(func(b *testing.B) {
				b.Helper()
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if err := tc.decode(tc.payload); err == nil {
						b.Fatal("truncated payload accepted")
					}
				}
			})
			if got := result.AllocedBytesPerOp(); got > 64<<10 {
				t.Errorf("%d-byte payload allocated %d bytes per decode", len(tc.payload), got)
			}
		})
	}
}

func decodeV04(payload []byte) error {
	var traces DDTraces
	return decodeRequest(&itrace.TraceParameters{
		Media: "application/msgpack",
		Body:  bytes.NewBuffer(payload),
	}, &traces)
}

func decodeV05(payload []byte) error {
	var traces DDTraces
	return traces.UnmarshalMsgDictionary(payload)
}

func TestMsgpackStructureLimits(t *testing.T) {
	t.Run("array budget boundary", func(t *testing.T) {
		count := uint32(maxMsgpackContainerBytes / arrayElementBytes)
		payload := msgp.AppendArrayHeader(nil, count)
		payload = append(payload, bytes.Repeat([]byte{0xc0}, int(count))...)
		if err := validateMsgpackStructure(payload); err != nil {
			t.Fatalf("boundary payload rejected: %v", err)
		}
		payload = msgp.AppendArrayHeader(nil, count+1)
		payload = append(payload, bytes.Repeat([]byte{0xc0}, int(count+1))...)
		if err := validateMsgpackStructure(payload); !errors.Is(err, errMsgpackStructureLimit) {
			t.Fatalf("above-boundary payload: got %v, want structure limit", err)
		}
	})
	t.Run("map budget boundary", func(t *testing.T) {
		count := uint32(maxMsgpackContainerBytes / mapEntryBytes)
		payload := msgp.AppendMapHeader(nil, count)
		payload = append(payload, bytes.Repeat([]byte{0xc0}, int(count)*2)...)
		if err := validateMsgpackStructure(payload); err != nil {
			t.Fatalf("boundary payload rejected: %v", err)
		}
		payload = msgp.AppendMapHeader(nil, count+1)
		payload = append(payload, bytes.Repeat([]byte{0xc0}, int(count+1)*2)...)
		if err := validateMsgpackStructure(payload); !errors.Is(err, errMsgpackStructureLimit) {
			t.Fatalf("above-boundary payload: got %v, want structure limit", err)
		}
	})
	t.Run("deeply nested arrays", func(t *testing.T) {
		payload := bytes.Repeat([]byte{0x91}, maxMsgpackDepth)
		payload = append(payload, 0xc0)
		if err := validateMsgpackStructure(payload); !errors.Is(err, errMsgpackStructureLimit) {
			t.Fatalf("deep payload: got %v, want structure limit", err)
		}
	})
	t.Run("truncated headers", func(t *testing.T) {
		for _, payload := range [][]byte{
			{0xdc, 0x00},
			{0xdf, 0x00, 0x01},
			{0x91},
			{0x81, 0xa1, 'x'},
		} {
			if err := validateMsgpackStructure(payload); err == nil {
				t.Errorf("truncated %x was accepted", payload)
			}
		}
	})
	t.Run("v0.5 root size", func(t *testing.T) {
		for _, count := range []uint32{0, 1, 3} {
			payload := msgp.AppendArrayHeader(nil, count)
			payload = append(payload, bytes.Repeat([]byte{0xc0}, int(count))...)
			if err := decodeV05(payload); err == nil {
				t.Errorf("v0.5 root with %d elements accepted", count)
			}
		}
	})
	t.Run("uint32 length boundary", func(t *testing.T) {
		v04 := msgp.AppendArrayHeader(nil, ^uint32(0))
		if err := decodeV04(v04); err == nil {
			t.Fatal("v0.4 accepted maximum uint32 trace count")
		}
		v05 := msgp.AppendArrayHeader(nil, 2)
		v05 = msgp.AppendArrayHeader(v05, ^uint32(0))
		if err := decodeV05(v05); err == nil {
			t.Fatal("v0.5 accepted maximum uint32 dictionary count")
		}
		if _, _, err := dictionaryString(msgp.AppendUint32(nil, ^uint32(0)), []string{"value"}); err == nil {
			t.Fatal("v0.5 accepted maximum uint32 dictionary index")
		}
	})
}

func TestMsgpackNormalLargeBatch(t *testing.T) {
	const traceCount, spansPerTrace = 128, 32

	v04 := make(DDTraces, traceCount)
	for i := range v04 {
		v04[i] = make(DDTrace, spansPerTrace)
		for j := range v04[i] {
			v04[i][j] = &DDSpan{
				Service: "service", Name: "operation", Resource: "resource",
				TraceID: uint64(i + 1), SpanID: uint64(j + 1),
				Meta:    map[string]string{"key": "value"},
				Metrics: map[string]float64{"key": 1.25},
			}
		}
	}
	v04Payload, err := v04.MarshalMsg(nil)
	if err != nil {
		t.Fatal(err)
	}
	var decodedV04 DDTraces
	if err := decodeRequest(&itrace.TraceParameters{
		Media: "application/msgpack", Body: bytes.NewBuffer(v04Payload),
	}, &decodedV04); err != nil {
		t.Fatalf("v0.4 decode: %v", err)
	}
	if len(decodedV04) != traceCount || len(decodedV04[0]) != spansPerTrace || decodedV04[0][0].Service != "service" {
		t.Fatalf("v0.4 decoded batch has unexpected contents")
	}

	v05Payload := msgp.AppendArrayHeader(nil, 2)
	dict := []string{"service", "operation", "resource", "type", "key", "value"}
	v05Payload = msgp.AppendArrayHeader(v05Payload, uint32(len(dict)))
	for _, entry := range dict {
		v05Payload = msgp.AppendString(v05Payload, entry)
	}
	v05Payload = msgp.AppendArrayHeader(v05Payload, traceCount)
	for i := 0; i < traceCount; i++ {
		v05Payload = msgp.AppendArrayHeader(v05Payload, spansPerTrace)
		for j := 0; j < spansPerTrace; j++ {
			v05Payload = msgp.AppendArrayHeader(v05Payload, spanPropertyCount)
			for _, index := range []uint32{0, 1, 2} {
				v05Payload = msgp.AppendUint32(v05Payload, index)
			}
			v05Payload = msgp.AppendUint64(v05Payload, uint64(i+1))
			v05Payload = msgp.AppendUint64(v05Payload, uint64(j+1))
			v05Payload = msgp.AppendUint64(v05Payload, 0)
			v05Payload = msgp.AppendInt64(v05Payload, 1)
			v05Payload = msgp.AppendInt64(v05Payload, 1)
			v05Payload = msgp.AppendInt32(v05Payload, 0)
			v05Payload = msgp.AppendMapHeader(v05Payload, 1)
			v05Payload = msgp.AppendUint32(v05Payload, 4)
			v05Payload = msgp.AppendUint32(v05Payload, 5)
			v05Payload = msgp.AppendMapHeader(v05Payload, 1)
			v05Payload = msgp.AppendUint32(v05Payload, 4)
			v05Payload = msgp.AppendFloat64(v05Payload, 1.25)
			v05Payload = msgp.AppendUint32(v05Payload, 3)
		}
	}
	var decodedV05 DDTraces
	if err := decodedV05.UnmarshalMsgDictionary(v05Payload); err != nil {
		t.Fatalf("v0.5 decode: %v", err)
	}
	if len(decodedV05) != traceCount || len(decodedV05[0]) != spansPerTrace || decodedV05[0][0].Meta["key"] != "value" {
		t.Fatalf("v0.5 decoded batch has unexpected contents")
	}
}

func TestMsgpackMalformedRequestRejected(t *testing.T) {
	previousGather := afterGatherRun
	defer func() { afterGatherRun = previousGather }()
	feed := dkio.NewMockedFeeder()
	afterGatherRun = itrace.NewAfterGather(itrace.WithLogger(log), itrace.WithPointOptions(), itrace.WithFeeder(feed))

	for _, tc := range []struct {
		path    string
		payload []byte
	}{
		{v4, msgp.AppendArrayHeader(nil, 1<<16)},
		{v5, msgp.AppendArrayHeader(msgp.AppendArrayHeader(nil, 2), 1<<16)},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(tc.payload))
			req.Header.Set("Content-Type", "application/msgpack")
			req.Header.Set("X-Datadog-Trace-Count", "1")
			resp := httptest.NewRecorder()
			defaultInput().handleDDTraces(resp, req)
			if resp.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.Code)
			}
		})
	}
	if _, err := feed.AnyPoints(time.Millisecond); !errors.Is(err, dkio.ErrTimeout) {
		t.Fatalf("malformed request was fed: %v", err)
	}
}

func FuzzDDTraceMsgpackDecoders(f *testing.F) {
	f.Add([]byte{0x90}, false)
	f.Add([]byte{0x92, 0x90, 0x90}, true)
	f.Add([]byte{0xdd, 0, 1, 0, 0}, false)
	f.Fuzz(func(t *testing.T, payload []byte, v05 bool) {
		if len(payload) > 1<<20 {
			t.Skip()
		}
		if v05 {
			_ = decodeV05(payload)
		} else {
			_ = decodeV04(payload)
		}
	})
}
