// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package profile

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/diskcache"
	"github.com/golang/protobuf/proto"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/profile/metrics"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/rum"
	"google.golang.org/protobuf/encoding/protowire"
)

func gzipSnapshot(tb testing.TB, data []byte) []byte {
	tb.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	_, err := writer.Write(data)
	require.NoError(tb, err)
	require.NoError(tb, writer.Close())
	return buffer.Bytes()
}

func TestKubernetesSnapshotValidation(t *testing.T) {
	valid := writeTestProfile(t, deltaTestProfile(0))
	require.NoError(t, validateSnapshot(context.Background(), valid, 32*MiB))
	gz := gzipSnapshot(t, valid)
	require.NoError(t, validateSnapshot(context.Background(), gz, 32*MiB))
	corrupt := append([]byte(nil), gz...)
	corrupt[len(corrupt)-8] ^= 1
	for _, data := range [][]byte{
		nil, []byte("not a pprof"), valid[:len(valid)-1], corrupt, gz[:len(gz)-5],
		append(append([]byte(nil), valid...), 0),
		protowire.AppendBytes(protowire.AppendTag(nil, 2, protowire.BytesType), []byte{0x0a, 0x01, 0x80}),
		protowire.AppendVarint(protowire.AppendTag(nil, 1, protowire.VarintType), 1),
	} {
		require.Error(t, validateSnapshot(context.Background(), data, 32*MiB))
	}
	require.NoError(t, validateSnapshot(context.Background(), valid, int64(len(valid))))
	require.Error(t, validateSnapshot(context.Background(), valid, int64(len(valid)-1)))
	// A large string-table payload is streamed, never allocated by the validator.
	large := append([]byte(nil), valid...)
	large = protowire.AppendBytes(protowire.AppendTag(large, 6, protowire.BytesType), make([]byte, maxKubernetesSnapshotDecodedSize))
	require.Error(t, validateSnapshot(context.Background(), gzipSnapshot(t, large), 32*MiB))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, validateSnapshot(ctx, gz, 32*MiB), context.Canceled)
}

func FuzzKubernetesSnapshotValidation(f *testing.F) {
	f.Add(writeTestProfile(f, deltaTestProfile(0)))
	f.Add([]byte{0x0a, 0x80})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > MiB {
			t.Skip()
		}
		_ = validateSnapshot(context.Background(), data, MiB)
	})
}

type snapshotUploadResult struct {
	name     string
	hash     [32]byte
	metadata metrics.Metadata
}

// Uses real HTTP on both ends, the production collector and sender, and an
// actual disk queue. It does not claim to start Dataway/Kodo or a cloud parser.
func replaySnapshotUpload(tb testing.TB, data []byte, kinds []string, reopen bool, iterations, workers int, cloudURL string) {
	tb.Helper()
	path := tb.TempDir()
	open := func() *diskcache.DiskCache {
		queue, err := diskcache.Open(diskcache.WithPath(path), diskcache.WithBatchSize(1))
		require.NoError(tb, err)
		return queue
	}
	queue := open()
	previous := diskQueue
	diskQueue = queue
	defer func() { diskQueue = previous; require.NoError(tb, queue.Close()) }()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := w.Write(data)
		if err != nil {
			tb.Errorf("serve snapshot: %v", err)
		}
	}))
	defer source.Close()
	results := make(chan snapshotUploadResult, len(kinds)*workers)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != datakit.ProfilingUpload || r.Header.Get(profileSourceHeader) != "" {
			tb.Errorf("unexpected upload path or internal header")
		}
		var cloudBody []byte
		if cloudURL != "" {
			var readErr error
			cloudBody, readErr = io.ReadAll(r.Body)
			if readErr != nil {
				tb.Errorf("read test upload body: %v", readErr)
				w.WriteHeader(400)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(cloudBody))
		}
		reader, err := r.MultipartReader()
		if err != nil {
			tb.Errorf("read multipart: %v", err)
			w.WriteHeader(400)
			return
		}
		result := snapshotUploadResult{}
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				tb.Errorf("read part: %v", err)
				w.WriteHeader(400)
				return
			}
			switch part.FileName() {
			case metrics.EventJSONFile:
				err = json.NewDecoder(part).Decode(&result.metadata)
			case metrics.MetricJSONFile:
				tb.Errorf("Kubernetes snapshot unexpectedly contains metrics.json")
			default:
				result.name = part.FileName()
				hash := sha256.New()
				_, err = io.Copy(hash, part)
				copy(result.hash[:], hash.Sum(nil))
			}
			if err != nil {
				tb.Errorf("read attachment: %v", err)
				w.WriteHeader(400)
				return
			}
		}
		if cloudURL != "" {
			request, requestErr := http.NewRequestWithContext(r.Context(), http.MethodPost, cloudURL, bytes.NewReader(cloudBody))
			if requestErr != nil {
				tb.Error("invalid test Dataway URL")
				w.WriteHeader(500)
				return
			}
			request.Header = r.Header.Clone()
			client := &http.Client{Timeout: time.Minute}
			response, requestErr := client.Do(request)
			if requestErr != nil {
				tb.Errorf("test Dataway request failed (%T)", requestErr)
				w.WriteHeader(502)
				return
			}
			defer response.Body.Close()
			var payload any
			decodeErr := json.NewDecoder(io.LimitReader(response.Body, MiB)).Decode(&payload)
			if response.StatusCode/100 != 2 || decodeErr != nil {
				tb.Errorf("test Dataway status=%d JSON=%v", response.StatusCode, decodeErr)
				w.WriteHeader(502)
				return
			}
			id := snapshotProfileID(payload)
			if id == "" {
				tb.Error("test Dataway did not acknowledge a ProfileID")
				w.WriteHeader(502)
				return
			}
			tb.Logf("test_dataway_profile_id=%s attachment=%s sha256=%x", id, result.name, result.hash)
		}
		results <- result
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()
	input := DefaultInput()
	input.KubernetesMaxConcurrency = workers
	input.Tags = map[string]string{"replay": "3389"} // Exercise multipart metadata rewriting too.
	input.httpClient = sink.Client()
	var err error
	input.profileSendingAPI, err = url.Parse(sink.URL + datakit.ProfilingUpload)
	require.NoError(tb, err)
	manager, err := newKubernetesProfileManager(input, nil, &fakeProfileStatsProvider{}, "node-a", []*KubernetesProfiler{{Port: "6060", MaxConcurrency: workers}})
	require.NoError(tb, err)
	collectors := make([]profileTargetCollector, workers)
	for index := range collectors {
		collectors[index], err = manager.newGoCollector(manager.rules[0], source.URL, input)
		require.NoError(tb, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if b, ok := tb.(*testing.B); ok {
		b.ReportAllocs()
		b.ResetTimer()
	}
	for iteration := 0; iteration < iterations; iteration++ {
		var group sync.WaitGroup
		errors := make(chan error, workers)
		for index, collector := range collectors {
			group.Add(1)
			go func(index int, collector profileTargetCollector) {
				defer group.Done()
				errors <- collector.collect(ctx, kinds, 3*time.Second, map[string]string{
					"service": "snapshot-replay", "pod_uid": fmt.Sprintf("pod-%d", index), "trigger_type": "resource_threshold",
				})
			}(index, collector)
		}
		group.Wait()
		for range collectors {
			require.NoError(tb, <-errors)
		}
		if reopen {
			require.NoError(tb, queue.Close())
			queue = open()
			diskQueue = queue
			// A fresh sender has no producer-side state after process restart.
			sender := DefaultInput()
			sender.Tags, sender.httpClient, sender.profileSendingAPI = input.Tags, input.httpClient, input.profileSendingAPI
			input = sender
		}
		for count := 0; count < len(kinds)*workers; count++ {
			require.NoError(tb, queue.Get(func(encoded []byte) error {
				var request rum.RequestPB
				if err := proto.Unmarshal(encoded, &request); err != nil {
					return err
				}
				if request.Header[profileSourceHeader] != kubernetesSnapshotSource {
					return fmt.Errorf("source marker lost across queue reopen")
				}
				return input.sendRequestToDW(ctx, encoded)
			}))
			result := <-results
			require.Equal(tb, sha256.Sum256(data), result.hash)
			require.NotContains(tb, result.name, "delta-")
			require.Contains(tb, result.metadata.TagsProfiler, "trigger_type:resource_threshold")
			require.Equal(tb, []string{result.name}, result.metadata.Attachments)
		}
	}
	if b, ok := tb.(*testing.B); ok {
		b.StopTimer()
	}
	require.Nil(tb, input.metricsSlots, "even generate_metrics=true must never enter the extractor")
}

func TestKubernetesSnapshotFirstCaptureQueueRestartUpload(t *testing.T) {
	data := gzipSnapshot(t, writeTestProfile(t, deltaTestProfile(0)))
	replaySnapshotUpload(t, data, []string{"heap", "goroutine", "cpu", "mutex", "block"}, true, 2, 1, "")
}

func TestKubernetesSnapshotHTTPSourceMarkerCannotBeSpoofed(t *testing.T) {
	queue, err := diskcache.Open(diskcache.WithPath(t.TempDir()), diskcache.WithBatchSize(1))
	require.NoError(t, err)
	previous := diskQueue
	diskQueue = queue
	defer func() { diskQueue = previous; require.NoError(t, queue.Close()) }()
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte("body")))
	req.Header.Set(profileSourceHeader, kubernetesSnapshotSource)
	require.Nil(t, cacheRequest(httptest.NewRecorder(), req, 32*MiB))
	require.NoError(t, queue.Get(func(encoded []byte) error {
		var request rum.RequestPB
		if err := proto.Unmarshal(encoded, &request); err != nil {
			return err
		}
		require.Empty(t, request.Header[profileSourceHeader])
		return nil
	}))
}

func TestKubernetesSnapshotLocalHeapReplay(t *testing.T) {
	path := os.Getenv("DATAKIT_PROFILE_REPLAY_FILE")
	if path == "" {
		t.Skip("set DATAKIT_PROFILE_REPLAY_FILE to a local heap; customer data is not committed")
	}
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	started := time.Now()
	replaySnapshotUpload(t, data, []string{"heap"}, true, 3, 1, "")
	runtime.ReadMemStats(&after)
	t.Logf("compressed_bytes=%d uploads=3 allocated_bytes=%d allocations=%d elapsed=%s", len(data), after.TotalAlloc-before.TotalAlloc, after.Mallocs-before.Mallocs, time.Since(started))
}

func BenchmarkKubernetesSnapshotUpload(b *testing.B) {
	path := os.Getenv("DATAKIT_PROFILE_REPLAY_FILE")
	if path == "" {
		b.Skip("set DATAKIT_PROFILE_REPLAY_FILE to benchmark a customer heap")
	}
	data, err := os.ReadFile(path)
	require.NoError(b, err)
	for _, workers := range []int{1, 2} {
		b.Run(fmt.Sprintf("workers_%d", workers), func(b *testing.B) {
			replaySnapshotUpload(b, data, []string{"heap"}, false, b.N, workers, "")
		})
	}
}

func snapshotProfileID(value any) string {
	switch item := value.(type) {
	case map[string]any:
		for key, value := range item {
			if strings.EqualFold(strings.ReplaceAll(key, "_", ""), "profileid") {
				if id, ok := value.(string); ok {
					return id
				}
			}
			if id := snapshotProfileID(value); id != "" {
				return id
			}
		}
	}
	return ""
}

func TestKubernetesSnapshotTestDatawayUpload(t *testing.T) {
	target := os.Getenv("DATAKIT_PROFILE_TEST_DATAWAY")
	if target == "" {
		t.Skip("set DATAKIT_PROFILE_TEST_DATAWAY explicitly to upload to a test workspace")
	}
	data, err := os.ReadFile(os.Getenv("DATAKIT_PROFILE_REPLAY_FILE"))
	require.NoError(t, err)
	replaySnapshotUpload(t, data, []string{"heap"}, true, 1, 1, target)
}
