// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package kubernetes

import (
	"context"
	"errors"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"github.com/hashicorp/golang-lru/v2/simplelru"
	kubeapi "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	kubewatch "k8s.io/apimachinery/pkg/watch"
	corev1 "k8s.io/client-go/kubernetes/typed/core/v1"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const (
	eventLoggingMeasurement = "kubernetes_events"
	eventCacheSize          = 4096
	eventReplayWindow       = 10 * time.Second
)

const (
	eventStopped = iota
	eventListing
	eventWatching
	eventFeeding
	eventBackoff
)

// One collector belongs to one leader term. Only this loop owns the cursor and
// deduplication cache; RVs are opaque strings, never numeric high-water marks.
type eventCollector struct {
	cfg      *Config
	client   corev1.EventInterface
	seen     *simplelru.LRU[types.UID, string]
	rv       string
	phase    int
	failures int
	lastLog  time.Time
	lastFeed time.Time
	// Keep the cutoff fixed across pagination and recovery within this term.
	replaySince time.Time

	watchTimeout, requestTimeout, checkInterval, retryMin, retryMax time.Duration
}

func newEventCollector(k *Kube, cfg *Config) (*eventCollector, error) {
	seen, err := simplelru.NewLRU[types.UID, string](eventCacheSize, nil)
	if err != nil {
		return nil, err
	}
	return &eventCollector{
		cfg: cfg, client: k.apiClient.CoreV1().Events(allNamespaces), seen: seen,
		replaySince:  time.Now().Add(-eventReplayWindow),
		watchTimeout: 5 * time.Minute, requestTimeout: 30 * time.Second, checkInterval: 15 * time.Minute,
		retryMin: time.Second, retryMax: time.Minute,
	}, nil
}

func (k *Kube) gatherEvent(ctx context.Context, cfg *Config) {
	c, err := newEventCollector(k, cfg)
	if err != nil {
		klog.Warn("cannot initialize Kubernetes event cache")
		return
	}
	c.run(ctx)
}

func (c *eventCollector) run(ctx context.Context) {
	defer c.setPhase(eventStopped)
	defer eventPending.Set(0)
	eventFailures.Set(0)
	for _, stage := range []string{"list", "watch", "receive", "feed"} {
		eventProgress.WithLabelValues(stage).Set(0)
	}
	klog.Infof("k8s event replay window: lookback=%s since=%s", eventReplayWindow, c.replaySince.Format(time.RFC3339Nano))
	relist, shortStreams := "initial", 0
	var nextCheck time.Time
	for ctx.Err() == nil {
		if relist != "" {
			err := c.list(ctx)
			eventOperations.WithLabelValues("list", relist, eventErrorReason(err)).Inc()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				c.retry(ctx, err, "list_"+eventErrorReason(err))
				continue
			}
			c.logState("list_" + relist)
			relist, shortStreams = "", 0
			nextCheck = time.Now().Add(c.checkInterval)
		}

		reason, err := c.watch(ctx, nextCheck)
		eventOperations.WithLabelValues("watch", reason, eventErrorReason(err)).Inc()
		if ctx.Err() != nil {
			return
		}
		switch reason {
		case "expired", "invalid":
			relist = reason
		case "reconcile":
			if nextCheck = c.lastFeed.Add(c.checkInterval); !time.Now().Before(nextCheck) {
				relist = reason
			}
		case "short_empty":
			shortStreams++
			if shortStreams >= 3 {
				relist = reason
			}
		default:
			shortStreams = 0
		}
		if reason == "reconcile" || reason == "timeout" || reason == "closed" {
			c.failures = 0
			eventFailures.Set(0)
			if reason != "reconcile" {
				c.pause(ctx, c.retryMin)
			}
		} else {
			c.retry(ctx, err, reason)
		}
	}
}

// Replay events since the start of this term's lookback window. Advance the watch
// cursor only after all pages succeed; the bounded cache deduplicates retries.
func (c *eventCollector) list(ctx context.Context) error {
	options := metav1.ListOptions{Limit: queryLimit}
	var snapshot string
	var eligible, skipped int
	for {
		c.setPhase(eventListing)
		pageCtx, cancel := context.WithTimeout(ctx, c.requestTimeout)
		page, err := c.client.List(pageCtx, options)
		cancel()
		if err != nil {
			return err
		}
		if page.ResourceVersion == "" || (snapshot != "" && snapshot != page.ResourceVersion) {
			return errors.New("invalid event snapshot resource version")
		}
		snapshot = page.ResourceVersion
		for i := range page.Items {
			item := &page.Items[i]
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if eventLastObservedTime(item).Before(c.replaySince) {
				skipped++
				continue
			}
			eligible++
			if err := c.submit(ctx, item); err != nil {
				return err
			}
		}
		if page.Continue == "" {
			if c.rv == "" {
				klog.Infof("k8s event initial replay completed: lookback=%s since=%s eligible=%d skipped=%d",
					eventReplayWindow, c.replaySince.Format(time.RFC3339Nano), eligible, skipped)
			}
			c.rv = snapshot
			eventProgress.WithLabelValues("list").SetToCurrentTime()
			return nil
		}
		options.Continue = page.Continue
	}
}

func eventLastObservedTime(item *kubeapi.Event) time.Time {
	switch {
	case item.Series != nil && !item.Series.LastObservedTime.IsZero():
		return item.Series.LastObservedTime.Time
	case !item.LastTimestamp.IsZero():
		return item.LastTimestamp.Time
	case !item.EventTime.IsZero():
		return item.EventTime.Time
	default:
		return item.CreationTimestamp.Time
	}
}

func (c *eventCollector) watch(ctx context.Context, nextCheck time.Time) (string, error) {
	if !time.Now().Before(nextCheck) {
		return "reconcile", nil
	}
	deadline := time.Now().Add(c.watchTimeout + c.requestTimeout)
	if nextCheck.Before(deadline) {
		deadline = nextCheck
	}
	watchCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	seconds := max(int64(c.watchTimeout/time.Second), 1)
	c.setPhase(eventWatching)
	started := time.Now()
	w, err := c.client.Watch(watchCtx, metav1.ListOptions{
		ResourceVersion: c.rv, AllowWatchBookmarks: true, TimeoutSeconds: &seconds,
	})
	if err != nil {
		return eventWatchError(err), err
	}
	defer w.Stop()
	eventProgress.WithLabelValues("watch").SetToCurrentTime()
	received := false
	for {
		c.setPhase(eventWatching)
		select {
		case <-watchCtx.Done():
			return eventWatchDeadline(ctx, nextCheck)
		case event, ok := <-w.ResultChan():
			if !ok {
				if watchCtx.Err() != nil {
					return eventWatchDeadline(ctx, nextCheck)
				}
				if !received && time.Since(started) < time.Second {
					return "short_empty", nil
				}
				return "closed", nil
			}
			if event.Type == kubewatch.Error {
				err := apierrors.FromObject(event.Object)
				return eventWatchError(err), err
			}
			obj, err := meta.Accessor(event.Object)
			if err != nil || obj.GetResourceVersion() == "" {
				return "invalid", errors.New("invalid event metadata")
			}
			// Error events have already been handled above.
			//nolint:exhaustive
			switch event.Type {
			case kubewatch.Added, kubewatch.Modified:
				item, ok := event.Object.(*kubeapi.Event)
				if !ok {
					return "invalid", errors.New("invalid event type")
				}
				eventProgress.WithLabelValues("receive").SetToCurrentTime()
				if err := c.submit(ctx, item); err != nil {
					return "feed", err
				}
			case kubewatch.Bookmark, kubewatch.Deleted:
				// Preserve the existing output behavior, but acknowledge the RV.
			default:
				return "invalid", errors.New("unexpected watch event type")
			}
			// Feed owns its points now; retain only source-object metadata.
			c.rv = obj.GetResourceVersion()
			received, c.failures = true, 0
			eventFailures.Set(0)
		}
	}
}

func (c *eventCollector) submit(ctx context.Context, item *kubeapi.Event) error {
	if rv, ok := c.seen.Get(item.UID); ok && item.UID != "" && rv == item.ResourceVersion {
		return nil
	}
	eventPending.Set(1)
	defer eventPending.Set(0)
	for ctx.Err() == nil {
		c.setPhase(eventFeeding)
		// Feed may consume, mutate or pool points even on error. Rebuild from the
		// source event for each attempt; never reuse or retain submitted points.
		err := feedLogging("k8s-event", c.cfg.Feeder, c.buildEventPoints(item))
		eventOperations.WithLabelValues("feed", "submit", eventErrorReason(err)).Inc()
		if err == nil {
			c.remember(item)
			c.lastFeed = time.Now()
			eventProgress.WithLabelValues("feed").SetToCurrentTime()
			return nil
		}
		c.retry(ctx, err, "feed_error")
	}
	return ctx.Err()
}

func (c *eventCollector) remember(item *kubeapi.Event) {
	if item.UID != "" && c.seen.Add(item.UID, item.ResourceVersion) {
		eventOperations.WithLabelValues("cache", "capacity", "evicted").Inc()
	}
}

func (c *eventCollector) setPhase(phase int) {
	c.phase = phase
	eventPhase.Set(float64(phase))
}

func (c *eventCollector) retry(ctx context.Context, err error, reason string) {
	c.failures++
	eventFailures.Set(float64(c.failures))
	c.setPhase(eventBackoff)
	c.logState(reason)
	delay := c.retryMin
	for i := 1; i < c.failures && delay < c.retryMax; i++ {
		delay = min(delay*2, c.retryMax)
	}
	// Leave room for jitter even when exponential backoff reaches the cap.
	delay = wait.Jitter(min(delay, c.retryMax*5/6), 0.2)
	if seconds, ok := apierrors.SuggestsClientDelay(err); ok {
		delay = max(delay, time.Duration(seconds)*time.Second)
	}
	c.pause(ctx, min(delay, c.retryMax))
}

func (c *eventCollector) pause(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (c *eventCollector) logState(reason string) {
	if time.Since(c.lastLog) < time.Minute {
		return
	}
	c.lastLog = time.Now()
	// Error responses can contain event bodies or credentials. Log only bounded
	// classifications and the cursor, never the original API/Feed error text.
	klog.Infof("k8s event state: phase=%d reason=%s failures=%d rv=%.128q", c.phase, reason, c.failures, c.rv)
}

func eventWatchDeadline(ctx context.Context, nextCheck time.Time) (string, error) {
	if ctx.Err() != nil {
		return "canceled", ctx.Err()
	}
	if !time.Now().Before(nextCheck) {
		return "reconcile", nil
	}
	return "timeout", nil
}

func eventWatchError(err error) string {
	if apierrors.IsResourceExpired(err) || apierrors.IsGone(err) {
		return "expired"
	}
	return "error"
}

func eventErrorReason(err error) string {
	switch {
	case err == nil:
		return "success"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded), apierrors.IsTimeout(err), apierrors.IsServerTimeout(err):
		return "timeout"
	case apierrors.IsResourceExpired(err), apierrors.IsGone(err):
		return "expired"
	case apierrors.IsTooManyRequests(err):
		return "throttled"
	case apierrors.IsForbidden(err), apierrors.IsUnauthorized(err):
		return "permission"
	default:
		return "error"
	}
}

func (c *eventCollector) buildEventPoints(item *kubeapi.Event) []*point.Point {
	var kvs point.KVs
	kvs = kvs.AddTag("uid", string(item.UID))
	kvs = kvs.AddTag("type", item.Type)
	kvs = kvs.AddTag("reason", item.Reason)
	kvs = kvs.AddTag("from_node", config.RenameNode(c.cfg.NodeName))

	kvs = kvs.Add("involved_kind", item.InvolvedObject.Kind)
	kvs = kvs.Add("involved_uid", string(item.InvolvedObject.UID))
	kvs = kvs.Add("involved_name", item.InvolvedObject.Name)
	kvs = kvs.Add("involved_namespace", item.InvolvedObject.Namespace)
	kvs = kvs.Add("source_component", item.Source.Component)
	kvs = kvs.Add("source_host", item.Source.Host)

	kvs = kvs.Add("resource_version", item.ResourceVersion)
	kvs = kvs.Add("message", item.Message)

	status := "unknown"
	switch item.Type {
	case "Normal":
		status = "info"
	case "Warning":
		status = "warn"
	default:
		// nil
	}

	kvs = kvs.Add("status", status)
	kvs = append(kvs, point.NewTags(c.cfg.ExtraTags)...)
	pt := point.NewPoint(eventLoggingMeasurement, kvs,
		append(point.DefaultLoggingOptions(), point.WithTime(item.LastTimestamp.Time))...)

	return []*point.Point{pt}
}

type K8sEventLog struct{}

//nolint:lll
func (*K8sEventLog) Info() *inputs.MeasurementInfo {
	return &inputs.MeasurementInfo{
		Name:   eventLoggingMeasurement,
		Desc:   "The logging of the Kubernetes Event.",
		DescZh: "Kubernetes Event 日志，记录事件涉及对象、来源组件、来源节点、事件消息和原因。",
		Cat:    point.Logging,
		Tags: map[string]interface{}{
			"uid":    inputs.NewTagInfo("The UID of event."),
			"type":   inputs.NewTagInfo("Type of this event."),
			"reason": inputs.NewTagInfo("This should be a short, machine understandable string that gives the reason, for the transition into the object's current status."),
		},
		Fields: map[string]interface{}{
			"involved_kind":      &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Kind of the referent for involved object."},
			"involved_uid":       &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "The UID of involved object."},
			"involved_name":      &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Name must be unique within a namespace for involved object."},
			"involved_namespace": &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Namespace defines the space within which each name must be unique for involved object."},
			"source_component":   &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Component from which the event is generated."},
			"source_host":        &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Node name on which the event is generated."},
			"message":            &inputs.FieldInfo{DataType: inputs.String, Type: inputs.String, Unit: inputs.NoUnit, Desc: "Details of event log"},
		},
	}
}
