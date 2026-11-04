// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"sync"
	"time"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

type collectorInventoryRefresher struct {
	db       *DB
	manager  *ClientManager
	attempts map[*Client]time.Time
	fetch    func(context.Context, *ws.DataKit) (*ws.DCAResponse, error)
}

func newCollectorInventoryRefresher(db *DB, manager *ClientManager) *collectorInventoryRefresher {
	return &collectorInventoryRefresher{db: db, manager: manager, attempts: map[*Client]time.Time{},
		fetch: func(ctx context.Context, dk *ws.DataKit) (*ws.DCAResponse, error) {
			return manager.Execute(ctx, ws.GetDatakitStatsAction, dk, ws.ActionData{})
		}}
}

func (r *collectorInventoryRefresher) run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		r.refresh(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *collectorInventoryRefresher) refresh(ctx context.Context) {
	rows := []collectorInventory{}
	if err := r.db.Select("SELECT conn_id,inputs,updated_at FROM collector_inventory", &rows); err != nil {
		l.Warn("failed to read collector inventory refresh timestamps")
		return
	}
	updated := map[string]int64{}
	for _, row := range rows {
		updated[row.ConnID] = row.UpdatedAt
	}
	type job struct {
		owner *Client
		dk    ws.DataKit
	}
	jobs := []job{}
	live := map[*Client]bool{}
	now := time.Now()
	r.manager.RLock()
	for _, client := range r.manager.Clients {
		if client == nil || client.exited.Load() || client.DataKit == nil {
			continue
		}
		live[client] = true
		// New DKs push inventories themselves. Backfill only the legacy path,
		// cache successful reads and back off failed reads for one minute.
		if client.DataKit.OS != "aix" && client.DataKit.EnabledInputs == nil && updated[client.ID] < now.Add(-time.Minute).UnixMilli() &&
			now.Sub(r.attempts[client]) >= time.Minute {
			jobs = append(jobs, job{owner: client, dk: *client.DataKit})
		}
	}
	r.manager.RUnlock()
	for client := range r.attempts {
		if !live[client] {
			delete(r.attempts, client)
		}
	}
	sort.Slice(jobs, func(i, j int) bool {
		left, right := r.attempts[jobs[i].owner], r.attempts[jobs[j].owner]
		if !left.Equal(right) {
			return left.Before(right)
		}
		return jobs[i].dk.ConnID < jobs[j].dk.ConnID
	})
	if len(jobs) > 100 {
		jobs = jobs[:100]
	}
	queue := make(chan job, len(jobs))
	for _, item := range jobs {
		r.attempts[item.owner] = now
		queue <- item
	}
	close(queue)
	var workers sync.WaitGroup
	for i := 0; i < min(5, len(jobs)); i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for item := range queue {
				if ctx.Err() != nil {
					return
				}
				requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				response, err := r.fetch(requestCtx, &item.dk)
				cancel()
				if err != nil || response == nil || !response.Success {
					continue
				}
				inputs, err := collectorNamesFromStats(response.Content)
				if err != nil {
					continue
				}
				r.manager.RLock()
				current := r.manager.Clients[item.dk.ConnID]
				if current == item.owner && !current.exited.Load() && current.DataKit != nil &&
					current.DataKit.WorkspaceUUID == item.dk.WorkspaceUUID && current.DataKit.RunTimeID == item.dk.RunTimeID &&
					current.DataKit.EnabledInputs == nil {
					item.dk.EnabledInputs = inputs
					if err := r.db.updateCollectorInventory(&item.dk); err != nil {
						l.Warn("failed to cache legacy collector inventory")
					}
				}
				r.manager.RUnlock()
			}
		}()
	}
	workers.Wait()
}

func collectorNamesFromStats(content any) ([]string, error) {
	data, err := json.Marshal(content)
	if err != nil {
		return nil, err
	}
	type input struct {
		Name      string `json:"input"`
		Instances int    `json:"instances"`
	}
	var stats struct {
		Inputs     map[string]input `json:"enabled_input_list"`
		Deprecated []input          `json:"enabled_inputs"`
	}
	if err := json.Unmarshal(data, &stats); err != nil {
		return nil, err
	}
	names := []string{}
	if stats.Inputs != nil {
		for name, in := range stats.Inputs {
			if name != "" && in.Instances > 0 {
				names = append(names, name)
			}
		}
	} else if stats.Deprecated != nil {
		for _, in := range stats.Deprecated {
			if in.Name != "" && in.Instances > 0 {
				names = append(names, in.Name)
			}
		}
	} else {
		return nil, fmt.Errorf("collector inventory is absent from stats")
	}
	sort.Strings(names)
	return names, nil
}
