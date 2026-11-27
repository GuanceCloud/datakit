// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/GuanceCloud/pipeline-go/constants"
	"github.com/GuanceCloud/pipeline-go/lang"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	k8sclient "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/kubernetes/client"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/pipeline/plval"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	typed "k8s.io/client-go/kubernetes/typed/core/v1"
)

type cloudRouteTestPods struct {
	typed.PodInterface
	pod   *corev1.Pod
	err   error
	calls int
}

func (p *cloudRouteTestPods) Get(context.Context, string, metav1.GetOptions) (*corev1.Pod, error) {
	p.calls++
	if p.err != nil {
		return nil, p.err
	}
	return p.pod.DeepCopy(), nil
}

type cloudRouteTestClient struct {
	k8sclient.Client
	pods *cloudRouteTestPods
}

func (c *cloudRouteTestClient) GetPods(string) typed.PodInterface { return c.pods }

type cloudRouteTestFeeder struct{ cloudLoggingTestFeeder }

func (f *cloudRouteTestFeeder) Feed(cat point.Category, pts []*point.Point, opts ...dkio.FeedOption) error {
	fd := dkio.GetFeedData()
	for _, opt := range opts {
		opt(fd)
	}
	// FeedOption intentionally keeps Pipeline private. Inspect only ScriptMap,
	// without unsafe, and run the real engine with the options emitted by Feed.
	scripts := map[string]string{}
	option := reflect.ValueOf(fd).Elem().FieldByName("plOption")
	if !option.IsNil() {
		iter := option.Elem().FieldByName("ScriptMap").MapRange()
		for iter.Next() {
			scripts[iter.Key().String()] = iter.Value().String()
		}
	}
	result, err := pipeline.RunPl(cat, pts, &lang.LogOption{ScriptMap: scripts})
	if err != nil {
		datakit.PutbackPoints(pts...)
		return err
	}
	defer result.Release()
	return f.cloudLoggingTestFeeder.Feed(cat, result.Pts(), opts...)
}

func cloudRouteFixture(t *testing.T) (*gcpCloudLoggingCollector, *cloudRouteTestPods, *cloudLogEntry) {
	t.Helper()
	ipt := newInput()
	ipt.GCPClusterName = "cluster"
	logFilter, err := createLogFilter(ipt)
	require.NoError(t, err)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "probe", Namespace: "test", UID: "uid-1", ResourceVersion: "1",
		CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour)), Annotations: map[string]string{"datakit/logs": `[{"source":"annotated","service":"svc","pipeline":"route.p","storage_index":"archive","tags":{"team":"test"}}]`}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "app", Image: "image:v1"}, {Name: "sidecar", Image: "sidecar:v1"}}}}
	pods := &cloudRouteTestPods{pod: pod}
	c := &gcpCloudLoggingCollector{ipt: ipt, defaults: newLoggingDefaults(ipt), logFilter: logFilter, k8sClient: &cloudRouteTestClient{pods: pods}}
	entry := &cloudLogEntry{Timestamp: time.Now().UTC().Format(time.RFC3339Nano), InsertID: "first", TextPayload: "original body"}
	entry.Resource.Labels = map[string]string{"namespace_name": "test", "pod_name": "probe", "container_name": "app"}
	return c, pods, entry
}
func routeRound() *cloudLogPodCache { return &cloudLogPodCache{pods: map[string]cloudLogPodLookup{}} }
func resolveRoute(c *gcpCloudLoggingCollector, entry *cloudLogEntry, round *cloudLogPodCache) (*logConfig, bool) {
	ts, _ := cloudLogTimestamp(entry)
	cfg, _, enabled := c.resolveCachedLogConfig(context.Background(), entry, ts, round)
	return cfg, enabled
}

func TestCloudLogRouteTailPipeline(t *testing.T) {
	original, _ := plval.GetManager()
	t.Cleanup(func() { plval.SetManager(original) })
	manager := plval.NewScriptManager(nil, nil)
	manager.SetJITCheck(func(string) bool { return false })
	require.NoError(t, manager.LoadScriptWithCatChecked(point.Logging, constants.NSDefault,
		map[string]string{"route.p": `add_key(pipeline_seen, true)`}, nil))
	plval.SetManager(manager)
	for _, failure := range []error{apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, "probe"), errors.New("temporary API failure")} {
		t.Run(failure.Error(), func(t *testing.T) {
			fixture, pods, entry := cloudRouteFixture(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"entries": []*cloudLogEntry{entry}})
			}))
			defer srv.Close()
			f := &cloudRouteTestFeeder{}
			t.Cleanup(func() { datakit.PutbackPoints(f.points...) })
			c := newStreamingLogTestCollector(t, srv, f)
			c.k8sClient = fixture.k8sClient
			c.collect()
			pods.err = failure
			entry.InsertID = "tail"
			c.collect()
			require.Len(t, f.points, 2)
			require.Equal(t, 2, pods.calls)
			for _, pt := range f.points {
				assert.Equal(t, "annotated", pt.Name())
				assert.Equal(t, "svc", pt.Get("service"))
				assert.Equal(t, "test", pt.Get("team"))
				assert.Equal(t, true, pt.Get("pipeline_seen"))
				assert.Equal(t, "original body", pt.Get("message"))
			}
			assert.Equal(t, []string{"archive", "archive"}, f.indexes)
			// A newly constructed collector reads dedup state, but cannot recover the
			// deleted Pod's in-memory route. Use a new ID to exercise that fallback.
			restarted := newStreamingLogTestCollector(t, srv, f)
			restarted.ipt.GCPCloudLoggingStateFile = c.ipt.GCPCloudLoggingStateFile
			require.NoError(t, restarted.loadState())
			restarted.k8sClient = fixture.k8sClient
			entry.InsertID = "after-restart"
			restarted.collect()
			require.Len(t, f.points, 3)
			assert.Equal(t, "app", f.points[2].Name())
			assert.Nil(t, f.points[2].Get("pipeline_seen"))
		})
	}
}

func TestCloudLogRouteUpdatesAndGeneration(t *testing.T) {
	c, pods, entry := cloudRouteFixture(t)
	firstRound := routeRound()
	cfg, ok := resolveRoute(c, entry, firstRound)
	require.True(t, ok)
	require.Equal(t, "annotated", cfg.Source)
	for i := 0; i < 50000; i++ {
		repeated, enabled := resolveRoute(c, entry, firstRound)
		require.True(t, enabled)
		require.Same(t, cfg, repeated)
	}
	require.Equal(t, 1, pods.calls)
	entry.Resource.Labels["container_name"] = "sidecar"
	_, ok = resolveRoute(c, entry, firstRound)
	require.True(t, ok)
	require.Equal(t, 1, pods.calls)
	entry.Resource.Labels["container_name"] = "app"
	pods.pod.ResourceVersion = "2"
	pods.pod.Annotations["datakit/app.logs"] = `[{"source":"specific"}]`
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "specific", cfg.Source)
	pods.pod.ResourceVersion = "3"
	pods.pod.Annotations = nil
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "app", cfg.Source)
	require.Empty(t, cfg.Pipeline)
	require.Empty(t, cfg.StorageIndex)
	require.NotContains(t, cfg.Tags, "team")
	pods.pod.UID = "uid-2"
	pods.pod.ResourceVersion = "4"
	pods.pod.CreationTimestamp = metav1.NewTime(time.Now().Add(time.Minute))
	pods.pod.Annotations = map[string]string{"datakit/logs": `[{"source":"new-generation"}]`}
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "app", cfg.Source, "old logs must not acquire new Pod annotations")
	entry.Timestamp = pods.pod.CreationTimestamp.Add(time.Second).Format(time.RFC3339Nano)
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "new-generation", cfg.Source)
	pods.err = errors.New("deleted again")
	entry.Resource.Labels["container_name"] = "sidecar"
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "sidecar", cfg.Source, "old generation's other containers must be discarded")
	entry.Resource.Labels["container_name"] = "app"
	entry.Timestamp = time.Now().Format(time.RFC3339Nano)
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "app", cfg.Source, "cached new generation must also reject older logs")
}

func TestCloudLogRouteDisabledAndInvalid(t *testing.T) {
	for _, annotation := range []string{`[{"disable":true}]`, `[]`, `null`, `[null]`, `{invalid`} {
		t.Run(annotation, func(t *testing.T) {
			c, pods, entry := cloudRouteFixture(t)
			_, ok := resolveRoute(c, entry, routeRound())
			require.True(t, ok)
			pods.pod.ResourceVersion = "2"
			pods.pod.Annotations["datakit/logs"] = annotation
			_, ok = resolveRoute(c, entry, routeRound())
			require.False(t, ok)
			pods.err = errors.New("unavailable")
			_, ok = resolveRoute(c, entry, routeRound())
			require.False(t, ok, "must not enable a known disabled/invalid configuration on API failure")
		})
	}
}

func TestCloudLogRouteExpiryAndIsolation(t *testing.T) {
	c, pods, entry := cloudRouteFixture(t)
	round := routeRound()
	_, ok := resolveRoute(c, entry, round)
	require.True(t, ok)
	cached := c.routes.get("test/probe", time.Now())
	require.NotNil(t, cached)
	originalExpiry := cached.expires
	_, ok = resolveRoute(c, entry, round)
	require.True(t, ok)
	require.Equal(t, originalExpiry, cached.expires)
	pods.err = errors.New("unavailable")
	cfg, ok := resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "annotated", cfg.Source)
	require.Equal(t, originalExpiry, cached.expires)
	entry.Resource.Labels["namespace_name"] = "other"
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "app", cfg.Source)
	entry.Resource.Labels["namespace_name"] = "test"
	entry.Resource.Labels["container_name"] = "unknown"
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "unknown", cfg.Source)
	entry.Resource.Labels["container_name"] = "app"
	cached.expires = time.Now().Add(-time.Second)
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "app", cfg.Source)
	require.Empty(t, c.routes.pods)
	// A stale per-round successful lookup must query again, not revive the cache.
	stale := round.pods["test/probe"]
	stale.queriedAt = time.Now().Add(-c.routeTTL() - time.Second)
	round.pods["test/probe"] = stale
	before := pods.calls
	_, ok = resolveRoute(c, entry, round)
	require.True(t, ok)
	require.Equal(t, before+1, pods.calls)
	pods.err = nil
	_, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	refreshed := c.routes.get("test/probe", time.Now())
	require.NotNil(t, refreshed)
	require.True(t, refreshed.expires.After(originalExpiry))
	c.ipt.LoggingSearchInterval = 3 * time.Minute
	c.ipt.GCPCloudLoggingOverlap = 5 * time.Minute
	require.Equal(t, 13*time.Minute, c.routeTTL())
	c.ipt.LoggingSearchInterval = time.Duration(1<<63 - 1)
	require.Positive(t, c.routeTTL())
}

func TestCloudLogRouteCacheCapacity(t *testing.T) {
	for _, size := range []int{256, 1 << 20} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			var cache cloudLogRouteCache
			for i := 0; i < cloudLogRouteCacheEntries+100; i++ {
				p := &cloudLogPodRoutes{key: fmt.Sprint(i), bytes: size, expires: time.Now().Add(time.Hour)}
				require.True(t, cache.reserve(p, 0))
				require.LessOrEqual(t, len(cache.pods), cloudLogRouteCacheEntries)
				require.LessOrEqual(t, cache.bytes, cloudLogRouteCacheBytes)
			}
			require.Positive(t, cache.evicted)
			require.Nil(t, cache.get("0", time.Now()))
			last := cache.get(fmt.Sprint(cloudLogRouteCacheEntries+99), time.Now())
			require.NotNil(t, last)
			require.False(t, cache.reserve(last, cloudLogRouteCacheBytes))
			require.Nil(t, cache.get(last.key, time.Now()))
			total := 0
			for _, e := range cache.pods {
				total += e.Value.(*cloudLogPodRoutes).bytes
			}
			require.Equal(t, total, cache.bytes)
		})
	}
	// Oversized resolved tags are not retained in the runtime cache.
	c, pods, entry := cloudRouteFixture(t)
	pods.pod.Annotations["datakit/logs"] = `[{"source":"large","tags":{"large":"` + strings.Repeat("x", cloudLogRouteCacheBytes) + `"}}]`
	cfg, ok := resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "large", cfg.Source)
	require.Empty(t, c.routes.pods)
	pods.err = errors.New("gone")
	cfg, ok = resolveRoute(c, entry, routeRound())
	require.True(t, ok)
	require.Equal(t, "app", cfg.Source)
}

func TestCloudLogRouteFilterFailure(t *testing.T) {
	c, pods, entry := cloudRouteFixture(t)
	c.ipt.ContainerExcludeLog = []string{"image:image*"}
	var err error
	c.logFilter, err = createLogFilter(c.ipt)
	require.NoError(t, err)
	_, ok := resolveRoute(c, entry, routeRound())
	require.False(t, ok)
	pods.err = errors.New("unavailable")
	round := routeRound()
	for i := 0; i < 1000; i++ {
		_, ok = resolveRoute(c, entry, round)
		require.False(t, ok, "API failure must retain the known image filtering decision")
	}
	require.Equal(t, 2, pods.calls)
}

func TestCloudLogRouteManyPodsBounded(t *testing.T) {
	for _, tagBytes := range []int{32, 16 << 10} {
		t.Run(fmt.Sprint(tagBytes), func(t *testing.T) {
			c, pods, entry := cloudRouteFixture(t)
			pods.pod.Annotations["datakit/logs"] = `[{"source":"bounded","tags":{"large":"` + strings.Repeat("x", tagBytes) + `"}}]`
			for i := 0; i < 5000; i++ {
				name := fmt.Sprintf("pod-%d", i)
				pods.pod.Name = name
				entry.Resource.Labels["pod_name"] = name
				cfg, ok := resolveRoute(c, entry, routeRound())
				require.True(t, ok)
				require.Equal(t, "bounded", cfg.Source)
				require.LessOrEqual(t, c.routes.bytes, cloudLogRouteCacheBytes)
				require.LessOrEqual(t, len(c.routes.pods), cloudLogRouteCacheEntries)
			}
			require.Positive(t, c.routes.evicted)
			t.Logf("5000 Pods, tag=%d bytes: retained=%d Pods, accounted=%d bytes", tagBytes, len(c.routes.pods), c.routes.bytes)
			pods.err = errors.New("gone")
			entry.Resource.Labels["pod_name"] = "pod-0"
			cfg, ok := resolveRoute(c, entry, routeRound())
			require.True(t, ok)
			require.Equal(t, "app", cfg.Source, "evicted Pod must use defaults")
			entry.Resource.Labels["pod_name"] = "pod-4999"
			cfg, ok = resolveRoute(c, entry, routeRound())
			require.True(t, ok)
			require.Equal(t, "bounded", cfg.Source)
		})
	}
}

type partialCloudLogFeeder struct {
	cloudLoggingTestFeeder
	fail point.Category
}

func (f *partialCloudLogFeeder) Feed(cat point.Category, pts []*point.Point, opts ...dkio.FeedOption) error {
	if cat == f.fail {
		datakit.PutbackPoints(pts...)
		return errors.New("simulated feed failure")
	}
	return f.cloudLoggingTestFeeder.Feed(cat, pts, opts...)
}

func TestCloudLogRetryMissingCategory(t *testing.T) {
	const dual = `[{"source":"audit","storage_index":"archive","output_categories":["security_logging","logging"]}]`
	for _, tc := range []struct {
		name      string
		failed    point.Category
		retryRule string
		wantRetry bool
	}{
		{"logging", point.Logging, dual, true},
		{"security", point.SecurityLogging, dual, true},
		{"only missing security allowed", point.SecurityLogging, `[{"output_categories":["security_logging"]}]`, true},
		{"logging removed", point.Logging, `[{"output_categories":["security_logging"]}]`, false},
		{"security removed", point.SecurityLogging, `[{"output_categories":["logging"]}]`, false},
		{"disabled", point.Logging, `[{"disable":true}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture, pods, entry := cloudRouteFixture(t)
			pods.pod.Annotations["datakit/logs"] = dual
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"entries": []*cloudLogEntry{entry}}))
			}))
			defer srv.Close()
			f := &partialCloudLogFeeder{fail: tc.failed}
			t.Cleanup(func() { datakit.PutbackPoints(f.points...) })
			c := newStreamingLogTestCollector(t, srv, f)
			c.k8sClient = fixture.k8sClient
			c.collect()
			require.Len(t, f.categories, 1)
			require.NotEqual(t, tc.failed, f.categories[0])
			// Simulate restarting after a gap longer than the dedup TTL.
			for key := range c.state.Seen {
				c.state.Seen[key] = time.Now().Add(-3 * c.ipt.GCPCloudLoggingOverlap).Unix()
			}
			require.NoError(t, c.saveState())
			c.state = cloudLoggingState{}
			require.NoError(t, c.loadState())
			f.fail = point.UnknownCategory
			pods.pod.ResourceVersion = "2"
			pods.pod.Annotations["datakit/logs"] = tc.retryRule
			c.collect()
			pods.pod.ResourceVersion = "3"
			pods.pod.Annotations["datakit/logs"] = dual
			c.collect()
			if !tc.wantRetry {
				require.Len(t, f.categories, 1)
				return
			}
			require.Len(t, f.categories, 2)
			require.Equal(t, tc.failed, f.categories[1])
			for i, cat := range f.categories {
				if cat == point.Logging {
					require.Equal(t, "archive", f.indexes[i])
				} else {
					require.Empty(t, f.indexes[i])
				}
				require.Equal(t, "original body", f.points[i].Get("message"))
			}
			require.Equal(t, f.points[0].Time(), f.points[1].Time())
		})
	}
}
