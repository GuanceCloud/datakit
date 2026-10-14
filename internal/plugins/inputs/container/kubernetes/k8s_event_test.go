// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
)

func testEvent(uid, rv string) corev1.Event {
	return corev1.Event{
		TypeMeta:      metav1.TypeMeta{APIVersion: "v1", Kind: "Event"},
		ObjectMeta:    metav1.ObjectMeta{Name: uid, Namespace: "default", UID: types.UID(uid), ResourceVersion: rv},
		LastTimestamp: metav1.Now(),
	}
}

func eventListResponse(w http.ResponseWriter, rv, next string, items ...corev1.Event) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(&corev1.EventList{
		TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "EventList"},
		ListMeta: metav1.ListMeta{ResourceVersion: rv, Continue: next}, Items: items,
	})
}

func eventWatchResponse(w http.ResponseWriter, kind watch.EventType, object interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"type": kind, "object": object})
	w.(http.Flusher).Flush()
}

func eventStatus(code int) metav1.Status {
	return metav1.Status{TypeMeta: metav1.TypeMeta{APIVersion: "v1", Kind: "Status"}, Status: "Failure", Code: int32(code)}
}

func newEventTestCollector(t *testing.T, handler http.HandlerFunc) (*eventCollector, *cacheTestFeeder) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL, QPS: -1})
	require.NoError(t, err)
	feeder := &cacheTestFeeder{}
	cfg := &Config{Feeder: feeder}
	c, err := newEventCollector(&Kube{cfg: cfg, apiClient: client}, cfg)
	require.NoError(t, err)
	c.retryMin, c.retryMax = time.Millisecond, 5*time.Millisecond
	return c, feeder
}

func eventIDs(feeder *cacheTestFeeder) []string {
	var ids []string
	for _, p := range feeder.snapshot(point.Logging) {
		ids = append(ids, p.GetTag("uid")+"/"+p.Get("resource_version").(string))
	}
	return ids
}

func TestEventWatchRecovery(t *testing.T) {
	for _, fault := range []string{"empty", "http410", "stream410"} {
		t.Run(fault, func(t *testing.T) {
			var lists atomic.Int32
			historical := testEvent("historical", "old")
			historical.LastTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
			c, feeder := newEventTestCollector(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Query().Get("watch") != "true" {
					if lists.Add(1) == 1 {
						eventListResponse(w, "initial", "", historical)
					} else {
						eventListResponse(w, "snapshot", "", historical, testEvent("missed", "rv-a"))
					}
					return
				}
				if r.URL.Query().Get("resourceVersion") == "snapshot" {
					eventWatchResponse(w, watch.Added, testEvent("live", "rv-b"))
					<-r.Context().Done()
					return
				}
				switch fault {
				case "empty":
					w.WriteHeader(http.StatusOK)
				case "http410":
					w.WriteHeader(http.StatusGone)
					_ = json.NewEncoder(w).Encode(eventStatus(http.StatusGone))
				case "stream410":
					eventWatchResponse(w, watch.Error, eventStatus(http.StatusGone))
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { defer close(done); c.run(ctx) }()
			t.Cleanup(func() {
				cancel()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					t.Error("event collector did not stop")
				}
			})
			require.Eventually(t, func() bool { return len(eventIDs(feeder)) >= 2 }, 5*time.Second, time.Millisecond)
			require.Equal(t, []string{"missed/rv-a", "live/rv-b"}, eventIDs(feeder))
			require.EqualValues(t, 2, lists.Load())
		})
	}
}

func TestEventReplayWindowAndPartialList(t *testing.T) {
	// A delayed retry must retain the cutoff, including events on its boundary.
	cutoff := time.Now().Add(-time.Hour).Truncate(time.Second)
	items := []corev1.Event{testEvent("old", "0"), testEvent("legacy", "1"), testEvent("series", "2"), testEvent("modern", "3"), testEvent("created", "4")}
	for i := range items {
		items[i].CreationTimestamp = metav1.NewTime(cutoff.Add(-time.Second))
		items[i].LastTimestamp = items[i].CreationTimestamp
	}
	items[1].LastTimestamp = metav1.NewTime(cutoff)
	items[2].Series = &corev1.EventSeries{LastObservedTime: metav1.NewMicroTime(cutoff)}
	items[3].LastTimestamp, items[4].LastTimestamp = metav1.Time{}, metav1.Time{}
	items[3].EventTime = metav1.NewMicroTime(cutoff)
	items[4].CreationTimestamp = metav1.NewTime(cutoff)
	var calls atomic.Int32
	c, feeder := newEventTestCollector(t, func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			eventListResponse(w, "snapshot1", "next", items[:2]...)
		case 2:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGone)
			_ = json.NewEncoder(w).Encode(eventStatus(410))
		default:
			eventListResponse(w, "snapshot2", "", items...)
		}
	})
	c.rv, c.replaySince = "previous", cutoff
	require.Error(t, c.list(context.Background()))
	require.Equal(t, "previous", c.rv)
	require.NoError(t, c.list(context.Background()))
	require.Equal(t, "snapshot2", c.rv)
	require.Equal(t, []string{"legacy/1", "series/2", "modern/3", "created/4"}, eventIDs(feeder))
}

func TestEventLeaderChange(t *testing.T) {
	item := testEvent("before-switch", "rv-1")
	old := testEvent("old", "rv-old")
	old.LastTimestamp = metav1.NewTime(time.Now().Add(-20 * time.Second))
	client := newCacheTestClientset(t, &item, &old)
	for _, node := range []string{"node-a", "node-b"} {
		t.Run(node, func(t *testing.T) {
			feeder := &cacheTestFeeder{}
			cfg := &Config{NodeName: node, EnableK8sEvent: true, Feeder: feeder}
			k := &Kube{cfg: cfg, apiClient: client, wake: make(chan struct{}, 1)}
			t.Cleanup(func() { k.SetLeader(false); k.reconcileCluster(context.Background()) })
			k.SetLeader(true)
			k.reconcileCluster(t.Context())
			want := []string{"before-switch/rv-1"}
			if node == "node-b" {
				want = append(want, "during-switch/rv-2")
			}
			require.Eventually(t, func() bool { return len(eventIDs(feeder)) >= len(want) }, 5*time.Second, time.Millisecond)
			require.ElementsMatch(t, want, eventIDs(feeder))
		})
		if node == "node-a" {
			gap := testEvent("during-switch", "rv-2")
			require.NoError(t, client.Tracker().Add(&gap))
		}
	}
}

type eventRetryFeeder struct {
	*cacheTestFeeder
	attempts int
}

func (f *eventRetryFeeder) Feed(cat point.Category, pts []*point.Point, opts ...dkio.FeedOption) error {
	f.attempts++
	if f.attempts == 1 {
		pts[0].SetTag("uid", "mutated-by-io")
		return errors.New("temporary feed failure")
	}
	return f.cacheTestFeeder.Feed(cat, pts, opts...)
}

func TestEventFeedRetriesAndDeduplicates(t *testing.T) {
	c, feeder := newEventTestCollector(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected request") })
	f := &eventRetryFeeder{cacheTestFeeder: feeder}
	c.cfg.Feeder = f
	item := testEvent("a", "rv-1")
	require.NoError(t, c.submit(t.Context(), &item))
	require.Equal(t, 2, f.attempts)
	require.NoError(t, c.submit(t.Context(), &item))
	require.Equal(t, 2, f.attempts, "the same UID/RV must not be submitted again")
	item.ResourceVersion = "rv-2"
	require.NoError(t, c.submit(t.Context(), &item))
	require.Equal(t, []string{"a/rv-1", "a/rv-2"}, eventIDs(feeder), "retry must rebuild points mutated by Feed")
}
