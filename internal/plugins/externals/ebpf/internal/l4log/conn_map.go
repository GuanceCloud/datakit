//go:build linux
// +build linux

package l4log

import (
	"time"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
)

const (

	// map create duration is 20s.
	mapCreateDuarion = time.Second * 20

	connMapShrinkPercentThreshold = 60
	connMapShrinkMinEntries       = 256
	connMapShrinkMinDeletes       = 64
)

type connMap struct {
	// Only tuples with aliased retired generations allocate an index.
	aliases     map[PMeta][]uint64
	m           map[PMeta]*PValue
	insertCount int
	deleteCount int

	dirty      []PMeta
	dirtySet   map[PMeta]struct{}
	dirtyHead  int
	dirtyCount int

	tn           time.Time
	lastFullScan time.Time
}

func (cm *connMap) get(key PMeta) (*PValue, bool) {
	v, ok := cm.m[key]
	return v, ok
}

func (cm *connMap) delete(key PMeta) {
	if key.reuseidx != 0 {
		tuple := key
		tuple.reuseidx = 0
		ids := cm.aliases[tuple]
		for i, id := range ids {
			if id == key.reuseidx {
				ids = append(ids[:i], ids[i+1:]...)
				break
			}
		}
		if len(ids) == 0 {
			delete(cm.aliases, tuple)
		} else {
			cm.aliases[tuple] = ids
		}
		if len(cm.aliases) == 0 {
			cm.aliases = nil
		}
	}
	delete(cm.m, key)
	// A queued key remains a member until consumed. A reused tuple then
	// updates that pending entry instead of appending duplicate queue markers.
	cm.deleteCount++
	cm.maybeShrink()
}

func (cm *connMap) insert(k PMeta, v *PValue) {
	if cm.m == nil {
		cm.m = make(map[PMeta]*PValue)
	}

	if _, ok := cm.m[k]; ok {
		// just update
		cm.m[k] = v
	} else {
		cm.m[k] = v
		cm.insertCount++
		if k.reuseidx != 0 {
			tuple := k
			tuple.reuseidx = 0
			if cm.aliases == nil {
				cm.aliases = make(map[PMeta][]uint64)
			}
			cm.aliases[tuple] = append(cm.aliases[tuple], k.reuseidx)
		}
	}

	if cm.deleteCount >= connMapShrinkMinDeletes {
		cm.maybeShrink()
	}
}

func (cm *connMap) markDirty(key PMeta) {
	if cm.dirtySet == nil {
		cm.dirtySet = make(map[PMeta]struct{})
	}
	if _, ok := cm.dirtySet[key]; ok {
		return
	}
	cm.dirtySet[key] = struct{}{}
	if cm.dirtyCount == len(cm.dirty) {
		next := make([]PMeta, max(16, 2*len(cm.dirty)))
		if cm.dirtyCount > 0 {
			n := copy(next, cm.dirty[cm.dirtyHead:])
			copy(next[n:], cm.dirty[:cm.dirtyHead])
		}
		cm.dirty = next
		cm.dirtyHead = 0
	}
	at := (cm.dirtyHead + cm.dirtyCount) % len(cm.dirty)
	cm.dirty[at] = key
	cm.dirtyCount++
}

// Caller holds the connection lock. Capture appends after the unconsumed
// prefix, so the gather can stop at its original count without copying keys or
// clearing dirty markers belonging to packets that arrived during encoding.
func (cm *connMap) popDirty() (PMeta, bool) {
	if cm.dirtyCount == 0 {
		return PMeta{}, false
	}
	k := cm.dirty[cm.dirtyHead]
	cm.dirty[cm.dirtyHead] = PMeta{}
	cm.dirtyHead = (cm.dirtyHead + 1) % len(cm.dirty)
	cm.dirtyCount--
	delete(cm.dirtySet, k)
	return k, true
}

// The collector owns this scratch storage under the connection lock. Reuse
// steady-state capacity, but release a large high-water allocation after churn.
func (cm *connMap) clearDirty() {
	clear(cm.dirty)
	if cap(cm.dirty) > max(1024, 2*len(cm.m)) {
		cm.dirty = nil
		cm.dirtySet = nil
	} else {
		clear(cm.dirtySet)
	}
	cm.dirtyHead, cm.dirtyCount = 0, 0
}

// Busy connections can enqueue the next pass while the current one encodes.
// Shrink an old churn spike even when the queue never becomes completely idle.
func (cm *connMap) trimDirty() {
	if cm.dirtyCount == 0 {
		cm.clearDirty()
		return
	}
	if len(cm.dirty) <= max(1024, 2*max(len(cm.m), cm.dirtyCount)) {
		return
	}
	next := make([]PMeta, max(16, 2*cm.dirtyCount))
	first := min(cm.dirtyCount, len(cm.dirty)-cm.dirtyHead)
	copy(next, cm.dirty[cm.dirtyHead:cm.dirtyHead+first])
	copy(next[first:], cm.dirty[:cm.dirtyCount-first])
	cm.dirty = next
	cm.dirtyHead = 0
	cm.dirtySet = make(map[PMeta]struct{}, cm.dirtyCount)
	for _, k := range cm.dirty[:cm.dirtyCount] {
		cm.dirtySet[k] = struct{}{}
	}
}

func (cm *connMap) maybeShrink() {
	if cm.insertCount < connMapShrinkMinEntries || cm.deleteCount < connMapShrinkMinDeletes {
		return
	}
	if len(cm.m)*100 > cm.insertCount*connMapShrinkPercentThreshold {
		return
	}

	tmp := make(map[PMeta]*PValue, len(cm.m))
	for k, v := range cm.m {
		tmp[k] = v
	}

	cm.m = tmp
	cm.insertCount = len(tmp)
	cm.deleteCount = 0
}

func newConnMap() *connMap {
	now := ntp.Now()
	return &connMap{
		m:            make(map[PMeta]*PValue),
		tn:           now,
		lastFullScan: now,
	}
}

type connsMaps struct {
	// default map create interval is 20s
	createInterval time.Duration

	maps []*connMap
}

func newConnsMaps(dur time.Duration) *connsMaps {
	if dur <= 0 {
		dur = mapCreateDuarion
	}
	return &connsMaps{
		maps: []*connMap{
			newConnMap(),
		},
		createInterval: dur,
	}
}

func (p *connsMaps) getMapAndV(k PMeta) (*connMap, *PValue, bool) {
	for _, mps := range p.maps {
		if mps == nil {
			continue
		}
		v, _ := mps.get(k)
		if v != nil {
			// 如果存在则返回
			return mps, v, true
		}
	}

	return nil, nil, false
}

// Lookup is limited to retained generations of this tuple, never the flow table.
func (p *connsMaps) getHandshake(k PMeta, dir int8, ln *PktTCPHdr) (*connMap, *PValue, PMeta, bool) {
	for _, m := range p.maps {
		if m == nil {
			continue
		}
		if v := m.m[k]; v != nil && v.tcpInfo.matchesHandshake(dir, ln) {
			return m, v, k, true
		}
		for _, id := range m.aliases[k] {
			alias := k
			alias.reuseidx = id
			if v := m.m[alias]; v != nil && v.tcpInfo.matchesHandshake(dir, ln) {
				return m, v, alias, true
			}
		}
	}
	return nil, nil, PMeta{}, false
}

func (p *connsMaps) insert2LastMap(k PMeta, v *PValue) *connMap {
	lenMaps := len(p.maps)

	lastMaps := p.maps[lenMaps-1]
	if lastMaps == nil || time.Since(lastMaps.tn) >= p.createInterval {
		lastMaps = newConnMap()
		p.maps = append(p.maps, lastMaps)
	}

	lastMaps.insert(k, v)
	return lastMaps
}

func (p *connsMaps) entries() int {
	if p == nil {
		return 0
	}

	total := 0
	for _, mps := range p.maps {
		if mps == nil {
			continue
		}
		total += len(mps.m)
	}
	return total
}
