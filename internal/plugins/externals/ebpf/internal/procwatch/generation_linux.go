//go:build linux

// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package procwatch

import (
	"time"

	"golang.org/x/sys/unix"
)

const generationLookupLimit = 8192

type processValidation struct {
	info  *ProcessInfo
	start uint64
	valid bool
}

// GenerationLookup belongs to a single consumer. Reset bounds both the cache
// lifetime and the monotonic birth through which a validation can be reused.
type GenerationLookup struct {
	catalog      *Catalog
	checked      map[int]processValidation
	at           time.Time
	mono, offset uint64
	clockOK      bool
}

func (g *GenerationLookup) Reset(c *Catalog, now time.Time) {
	g.catalog, g.at = c, now
	if len(g.checked) > generationLookupLimit {
		g.checked = nil
	} else {
		clear(g.checked)
	}
	g.mono, g.offset, g.clockOK = 0, 0, false
	if c == nil {
		return
	}
	var mono, boot unix.Timespec
	if unix.ClockGettime(unix.CLOCK_MONOTONIC, &mono) == nil && unix.ClockGettime(unix.CLOCK_BOOTTIME, &boot) == nil {
		g.mono = uint64(mono.Nano())
		g.offset = uint64(boot.Nano() - mono.Nano())
		g.clockOK = true
	}
}
func (g *GenerationLookup) Refresh(c *Catalog, now time.Time) {
	if g.catalog != c || g.at.IsZero() || now.Sub(g.at) >= 20*time.Millisecond {
		g.Reset(c, now)
	}
}
func (g *GenerationLookup) LookupBorn(pid int, birth uint64) (*ProcessInfo, bool) {
	if g.catalog == nil {
		return nil, false
	}
	info, ok := g.catalog.Lookup(pid)
	if !ok || info == nil {
		return g.lookupRetiredBorn(pid, birth)
	}
	if birth != 0 && info.validAfter != 0 && birth < info.validAfter {
		return g.lookupRetiredBorn(pid, birth)
	}
	if birth != 0 && info.validUntil != 0 && birth >= info.validUntil {
		return nil, false
	}
	g.catalog.execMu.RLock()
	fresh := info.metadataEpoch == g.catalog.metadataEpoch
	g.catalog.execMu.RUnlock()
	if !fresh {
		return nil, false
	}
	// Future births can belong to a PID reused after this cycle started.
	reusable := g.clockOK && birth != 0 && birth <= g.mono
	validation, cached := g.checked[pid]
	if !reusable || !cached || validation.info != info {
		name, _, start, err := readProcessStat(pid)
		validation = processValidation{info: info, start: start, valid: err == nil}
		if validation.valid && ((info.startTime != 0 && start != info.startTime) || name != info.Name()) {
			g.catalog.active.Del(pid)
			return nil, false
		}
		if reusable {
			if g.checked == nil {
				g.checked = make(map[int]processValidation)
			}
			if len(g.checked) < generationLookupLimit {
				g.checked[pid] = validation
			}
		}
	}
	if validation.valid && birth != 0 && g.clockOK && validation.start*uint64(10*time.Millisecond) > birth+g.offset {
		return nil, false
	}
	return info, true
}

func (g *GenerationLookup) lookupRetiredBorn(pid int, birth uint64) (*ProcessInfo, bool) {
	if birth != 0 {
		if value, ok := g.catalog.deleted.Get(pid); ok {
			if prior, ok := value.(*ProcessInfo); ok && g.catalog.metadataFresh(prior) && prior.validUntil != 0 && birth < prior.validUntil && (prior.validAfter == 0 || birth >= prior.validAfter) {
				return prior, true
			}
		}
	}
	return nil, false
}
