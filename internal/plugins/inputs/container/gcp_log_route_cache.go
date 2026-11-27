// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package container

import (
	"container/list"
	"context"
	"math"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
)

const (
	cloudLogRouteCacheEntries = 4096
	cloudLogRouteCacheBytes   = 16 << 20
	cloudLogRouteMinTTL       = 10 * time.Minute
)

// Only the serial collection loop owns this cache. Each Pod has one generation;
// replacing it also discards every previously resolved container configuration.
type cloudLogRouteCache struct {
	pods    map[string]*list.Element
	lru     list.List
	bytes   int
	evicted uint64
}

type cloudLogPodRoutes struct {
	key, uid, version          string
	created, observed, expires time.Time
	routes                     map[string]cloudLogRoute
	bytes                      int
}

type cloudLogRoute struct {
	cfg     *logConfig
	info    *containerLogInfo
	enabled bool
}

func (c *cloudLogRouteCache) remove(e *list.Element) {
	p := e.Value.(*cloudLogPodRoutes)
	delete(c.pods, p.key)
	c.bytes -= p.bytes
	c.lru.Remove(e)
}

func (c *cloudLogRouteCache) get(key string, now time.Time) *cloudLogPodRoutes {
	e := c.pods[key]
	if e == nil {
		return nil
	}
	p := e.Value.(*cloudLogPodRoutes)
	if !now.Before(p.expires) {
		c.remove(e)
		return nil
	}
	c.lru.MoveToFront(e)
	return p
}

// reserve charges retained strings and conservative per-entry/map overhead.
// As with the batch budget, this is an accounting bound rather than an RSS cap.
func (c *cloudLogRouteCache) reserve(p *cloudLogPodRoutes, extra int) bool {
	if p.bytes+extra > cloudLogRouteCacheBytes {
		if e := c.pods[p.key]; e != nil {
			c.remove(e)
		}
		c.evicted++
		return false
	}
	if c.pods == nil {
		c.pods = make(map[string]*list.Element)
	}
	if e := c.pods[p.key]; e != nil {
		c.lru.MoveToFront(e)
	} else {
		c.pods[p.key] = c.lru.PushFront(p)
		c.bytes += p.bytes
	}
	p.bytes += extra
	c.bytes += extra
	for len(c.pods) > cloudLogRouteCacheEntries || c.bytes > cloudLogRouteCacheBytes {
		c.remove(c.lru.Back())
		c.evicted++
	}
	return true
}

func (c *gcpCloudLoggingCollector) routeTTL() time.Duration {
	interval, overlap := max(c.ipt.LoggingSearchInterval, 0), max(c.ipt.GCPCloudLoggingOverlap, 0)
	if overlap > (time.Duration(math.MaxInt64)-interval)/2 {
		return time.Duration(math.MaxInt64)
	}
	return max(cloudLogRouteMinTTL, interval+2*overlap)
}

func (c *gcpCloudLoggingCollector) routeWarning(now time.Time, reason string) {
	if now.Before(c.nextRouteWarning) {
		return
	}
	c.nextRouteWarning = now.Add(time.Minute)
	l.Warnf("cloud logging Pod configuration cache: %s", reason)
}

func (c *gcpCloudLoggingCollector) resolveCachedLogConfig(ctx context.Context, entry *cloudLogEntry, timestamp time.Time, round *cloudLogPodCache) (*logConfig, *containerLogInfo, bool) {
	lookup := c.lookupPod(ctx, entry, round)
	now := time.Now()
	key := entry.Resource.Labels["namespace_name"] + "/" + entry.Resource.Labels["pod_name"]
	container := entry.Resource.Labels["container_name"]
	cached := c.routes.get(key, now)
	pod := lookup.pod
	if pod != nil {
		// Never retain an old generation/version after a successful observation,
		// including annotation removal, disable and malformed new annotations.
		if cached != nil && (cached.uid != string(pod.UID) || cached.version != pod.ResourceVersion ||
			(pod.ResourceVersion == "" && !cached.observed.Equal(lookup.queriedAt))) {
			c.routes.remove(c.routes.pods[key])
			cached = nil
		}
		if pod.UID == "" || pod.CreationTimestamp.IsZero() || !podHasLogContainer(pod, container) {
			c.routeWarning(now, "Pod/container identity unavailable; using defaults")
			return c.resolveLogConfig(entry, nil)
		}
		if cached == nil {
			cached = &cloudLogPodRoutes{key: strings.Clone(key), uid: strings.Clone(string(pod.UID)), version: strings.Clone(pod.ResourceVersion),
				created: pod.CreationTimestamp.Time, routes: make(map[string]cloudLogRoute)}
			cached.bytes = len(cached.key) + len(cached.uid) + len(cached.version) + 256
		}
		// queriedAt belongs to the real API request, so a per-round hit cannot
		// extend the lifetime, even when a collection takes a long time.
		cached.observed = lookup.queriedAt
		cached.expires = lookup.queriedAt.Add(c.routeTTL())
		if timestamp.Before(cached.created) {
			c.routes.reserve(cached, 0)
			c.routeWarning(now, "log predates the current Pod; using defaults")
			return c.resolveLogConfig(entry, nil)
		}
		if route, ok := cached.routes[container]; ok {
			return route.cfg, route.info, route.enabled
		}
		cfg, info, enabled := c.resolveLogConfig(entry, pod)
		route, size := compactCloudLogRoute(cfg, info, enabled)
		evicted := c.routes.evicted
		if c.routes.reserve(cached, len(container)+size+96) {
			cached.routes[strings.Clone(container)] = route
		}
		if c.routes.evicted != evicted {
			c.routeWarning(now, "capacity exceeded; older configurations may be unavailable")
		}
		return route.cfg, route.info, route.enabled
	}
	if cached != nil && !timestamp.Before(cached.created) {
		if route, ok := cached.routes[container]; ok {
			c.routeWarning(now, "Pod lookup unavailable; reusing an unexpired configuration")
			return route.cfg, route.info, route.enabled
		}
	}
	c.routeWarning(now, "no unexpired configuration matching this log; using defaults")
	return c.resolveLogConfig(entry, nil)
}

func podHasLogContainer(pod *corev1.Pod, name string) bool {
	for _, c := range pod.Spec.Containers {
		if c.Name == name {
			return true
		}
	}
	for _, c := range pod.Spec.InitContainers {
		if c.Name == name {
			return true
		}
	}
	for _, c := range pod.Spec.EphemeralContainers {
		if c.Name == name {
			return true
		}
	}
	return false
}

// Copy only fields used after resolution. Do not retain the Pod, annotations,
// unused local-file settings or substrings backed by larger metadata values.
func compactCloudLogRoute(cfg *logConfig, info *containerLogInfo, enabled bool) (cloudLogRoute, int) {
	if !enabled {
		return cloudLogRoute{}, 32
	}
	copied := &logConfig{Source: strings.Clone(cfg.Source), Service: strings.Clone(cfg.Service), Pipeline: strings.Clone(cfg.Pipeline),
		OutputCategories: cfg.OutputCategories, StorageIndex: strings.Clone(cfg.StorageIndex), RemoveAnsiEscapeCodes: cfg.RemoveAnsiEscapeCodes, Tags: make(map[string]string, len(cfg.Tags))}
	size := len(copied.Source) + len(copied.Service) + len(copied.Pipeline) + len(copied.StorageIndex) + 512
	for k, v := range cfg.Tags {
		copied.Tags[strings.Clone(k)] = strings.Clone(v)
		size += len(k) + len(v) + 96
	}
	compactInfo := &containerLogInfo{podName: strings.Clone(info.podName), podIP: strings.Clone(info.podIP)}
	size += len(compactInfo.podName) + len(compactInfo.podIP) + 256
	return cloudLogRoute{cfg: copied, info: compactInfo, enabled: true}, size
}
