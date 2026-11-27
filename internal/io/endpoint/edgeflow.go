// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package endpoint

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/aggregate"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

const (
	topologyPath       = "/v1/edgeflow/topology"
	epochHeader        = "X-EdgeFlow-Epoch"
	minRefreshInterval = 500 * time.Millisecond
)

type edgeFlowRouter struct {
	refreshEvery, probeTimeout time.Duration
	refreshCh                  chan struct{}
	probeSlots                 chan struct{}
	mu                         sync.RWMutex
	epoch                      uint64
	etag                       string
	owners                     []*edgeFlowNode
	nodes                      map[string]*edgeFlowNode
}

type edgeFlowNode struct {
	url                *url.URL
	reachable, probing bool
	failures           int
	nextProbe          time.Time
}

func WithEdgeFlowRouting(enabled bool, refresh, probe time.Duration) endPointOption {
	if !enabled {
		return nil
	}
	if refresh <= 0 {
		refresh = 30 * time.Second
	}
	if probe <= 0 {
		probe = time.Second
	}
	return func(ep *EndPoint) {
		ep.edgeflow = &edgeFlowRouter{
			refreshEvery: max(refresh, minRefreshInterval),
			probeTimeout: probe,
			refreshCh:    make(chan struct{}, 1),
			probeSlots:   make(chan struct{}, 8),
		}
	}
}

type edgeFlowDo func(*http.Request) (*http.Response, error)

func edgeFlowHash(key string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return h.Sum64()
}

func (r *edgeFlowRouter) target(key string) (*edgeFlowNode, uint64) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if key != "" && len(r.owners) > 0 {
		node := r.owners[edgeFlowHash(key)%uint64(len(r.owners))]
		if node.reachable {
			return node, r.epoch
		}
	}
	return nil, r.epoch
}

// The current retry attempt owns both deliveries, including response-body reads.
func (ep *EndPoint) uploadWithRouting(req *http.Request, api string) (*http.Response, []byte, string, error) {
	r := ep.edgeflow
	if r == nil || req.URL.Path != api || req.URL.Host != ep.Host || req.URL.Scheme != ep.scheme {
		return ep.uploadOnce(req, nil)
	}
	path := req.URL.Path
	var key string
	switch {
	case path == datakit.TailSampling || path == datakit.TailSamplingV2 || strings.HasPrefix(path, "/v1/write/"):
		key = req.Header.Get(aggregate.GuancePickKey)
		if _, present := req.Header[aggregate.GuancePickKey]; !present {
			key = req.Header.Get("X-EdgeFlow-Pick-Key")
		}
	case path == datakit.TailSamplingConfig:
		// The handshake can carry a pick key but always goes to the seed.
	default:
		return ep.uploadOnce(req, nil)
	}

	node, epoch := r.target(strings.TrimSpace(key))
	req = req.Clone(req.Context())
	if epoch > 0 {
		req.Header.Set(epochHeader, strconv.FormatUint(epoch, 10))
	}
	if node != nil && req.GetBody != nil {
		direct := req.WithContext(req.Context())
		u := *req.URL
		u.Scheme, u.Host = node.url.Scheme, node.url.Host
		direct.URL, direct.Host = &u, u.Host
		resp, body, result, err := ep.uploadOnce(direct, r)
		failed := result == "network_error" || result == "read_error"
		if req.Context().Err() != nil {
			return resp, body, result, err
		}
		r.mu.Lock()
		if failed {
			node.failures++
			if node.reachable && node.failures >= 3 {
				node.reachable = false
				node.nextProbe = time.Now().Add(5 * time.Second)
				r.signal()
			}
		} else {
			node.failures = 0
		}
		r.mu.Unlock()
		if !failed {
			return resp, body, result, err
		}
		if req.Body, err = req.GetBody(); err != nil {
			return nil, nil, "request_body", ErrDirtyUpload
		}
		// sendUpload counts the seed result. Account for the direct attempt and its replay here.
		uploadRequests.WithLabelValues(result).Inc()
		httpRetry.WithLabelValues(api, ep.owner, "upload").Inc()
	}
	return ep.uploadOnce(req, r)
}

func (r *edgeFlowRouter) observe(resp *http.Response) {
	if resp == nil {
		return
	}
	epoch, err := strconv.ParseUint(resp.Header.Get(epochHeader), 10, 64)
	r.mu.RLock()
	stale := err == nil && epoch != r.epoch
	r.mu.RUnlock()
	if stale || strings.EqualFold(resp.Header.Get("X-EdgeFlow-Topology-Stale"), "true") {
		r.signal()
	}
}

func (r *edgeFlowRouter) signal() {
	select {
	case r.refreshCh <- struct{}{}:
	default:
	}
}

func (r *edgeFlowRouter) run(seed string, do edgeFlowDo, exit <-chan any) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-exit:
			cancel()
		case <-ctx.Done():
		}
	}()
	poll := time.NewTimer(0)
	defer poll.Stop()
	probes := time.NewTicker(5 * time.Second)
	defer probes.Stop()
	var last time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-probes.C:
			r.probe(ctx, do)
			continue
		case <-poll.C:
		case <-r.refreshCh:
		}
		delay := max(time.Until(last.Add(minRefreshInterval)), time.Duration(rand.IntN(300))*time.Millisecond)
		if datakit.SleepContext(ctx, delay) != nil {
			return
		}
		select {
		case <-r.refreshCh:
		default:
		}
		r.refresh(ctx, seed, do)
		last = time.Now()
		r.probe(ctx, do)
		poll.Reset(r.refreshEvery)
	}
}

func (r *edgeFlowRouter) refresh(ctx context.Context, seed string, do edgeFlowDo) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, seed, nil)
	if err != nil {
		return
	}
	if r.etag != "" {
		req.Header.Set("If-None-Match", r.etag)
	}
	resp, err := do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode == http.StatusNotModified {
		return
	}

	var topo struct {
		Enabled bool   `json:"cluster_enabled"`
		Epoch   uint64 `json:"epoch"`
		Hash    string `json:"slot_hash"`
		Slots   int    `json:"slots"`
		Owners  []int  `json:"slot_owners"`
		Nodes   []struct {
			URL string `json:"advertise_url"`
		} `json:"nodes"`
	}
	switch resp.StatusCode {
	case http.StatusOK:
		const maxTopology = 4 << 20
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxTopology+1))
		if err != nil || len(body) > maxTopology || json.Unmarshal(body, &topo) != nil {
			return
		}
	case http.StatusNotFound, http.StatusForbidden, http.StatusUnauthorized:
		// A seed may revert to standalone operation or revoke this workspace.
	default:
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	var owners []*edgeFlowNode
	nodes := make(map[string]*edgeFlowNode)
	if topo.Enabled && topo.Hash == "fnv1a64" {
		if topo.Slots <= 0 || len(topo.Owners) != topo.Slots {
			return
		}
		byIndex := make([]*edgeFlowNode, len(topo.Nodes))
		for i, n := range topo.Nodes {
			u, err := url.Parse(n.URL)
			if err != nil || !ProxyURLOK(u) || u.Hostname() == "" || u.User != nil ||
				u.RawQuery != "" || u.ForceQuery || strings.Contains(n.URL, "#") {
				return
			}
			addr := strings.TrimRight(u.String(), "/")
			if nodes[addr] != nil {
				return
			}
			node := r.nodes[addr]
			if node == nil {
				node = &edgeFlowNode{url: u}
			}
			nodes[addr], byIndex[i] = node, node
		}
		owners = make([]*edgeFlowNode, len(topo.Owners))
		for i, idx := range topo.Owners {
			if idx < 0 || idx >= len(byIndex) {
				return
			}
			owners[i] = byIndex[idx]
		}
	}
	r.owners, r.nodes, r.epoch, r.etag = owners, nodes, topo.Epoch, resp.Header.Get("ETag")
}

func (r *edgeFlowRouter) probe(ctx context.Context, do edgeFlowDo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for addr, n := range r.nodes {
		if n.reachable || n.probing || time.Now().Before(n.nextProbe) {
			continue
		}
		select {
		case r.probeSlots <- struct{}{}:
		default:
			return
		}
		n.probing = true
		go func() {
			defer func() { <-r.probeSlots }()
			pctx, cancel := context.WithTimeout(ctx, r.probeTimeout)
			defer cancel()
			req, err := http.NewRequestWithContext(pctx, http.MethodGet, addr+"/healthz", nil)
			ok := false
			if err == nil {
				if resp, err := do(req); err == nil {
					ok = resp.StatusCode == http.StatusOK
					_ = resp.Body.Close()
				}
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			n.probing, n.reachable = false, ok
			if ok {
				n.failures = 0
				return
			}
			n.failures++
			delay := min(5*time.Second<<min(n.failures-1, 6), 5*time.Minute)
			n.nextProbe = time.Now().Add(delay)
		}()
	}
}
