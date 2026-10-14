package exporter

import (
	"context"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/GuanceCloud/cliutils/point"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/externals/ebpf/pkg/stats"
)

type sampling struct {
	rate         map[string]float64
	credit       map[string]float64
	ptsPerMinute map[string]float64

	sync.RWMutex
}

func newSampling(ctx context.Context, c *cfg) *sampling {
	switch {
	case c.samplingRate != "":
		r, rmp := parseRate(
			c.samplingRate, 0.3)
		log.Infof("set sampling rate %.2f", r)
		return &sampling{
			rate:         rmp,
			ptsPerMinute: map[string]float64{},
		}
	case c.samplingRatePtsPerMin != "":
		r, rmp := parseRate(
			c.samplingRatePtsPerMin, 1500)
		log.Infof("set sampling rate %.2f pts/min", r)

		s := &sampling{
			rate:         map[string]float64{},
			ptsPerMinute: rmp,
		}
		s.autoRate(ctx)
		return s
	default:
		return &sampling{
			rate:         map[string]float64{},
			ptsPerMinute: map[string]float64{},
		}
	}
}

func parseRate(r string, defaultVal float64) (float64, map[string]float64) {
	v, err := strconv.ParseFloat(r, 64)
	if err != nil {
		log.Error("unsupported rate %s, use default rate %f",
			r, defaultVal)
		v = defaultVal
	}
	ret := map[string]float64{}
	for _, c := range []point.Category{point.Logging, point.Tracing} {
		ret[c.String()] = v
	}
	return v, ret
}

// Aggregated counters and health measurements are never sampled. The existing
// sampling settings control detailed logging and tracing only. Credits survive
// batch boundaries, so fractional rates do not round up to a larger stride.
func (s *sampling) sampling(cat string, pts []*point.Point) []*point.Point {
	if cat != point.Logging.String() && cat != point.Tracing.String() {
		return pts
	}
	s.Lock()
	defer s.Unlock()
	kept := 0
	for _, pt := range pts {
		if s.acceptLocked(cat) {
			pts[kept] = pt
			kept++
		}
	}
	for i := kept; i < len(pts); i++ {
		pts[i] = nil
	}
	return pts[:kept]
}

func (s *sampling) acceptLocked(cat string) bool {
	rate := s.rate[cat]
	if rate <= 0 || rate >= 1 || math.IsNaN(rate) {
		return true
	}
	if s.credit == nil {
		s.credit = make(map[string]float64)
	}
	credit := s.credit[cat] + rate
	accept := credit >= 1-1e-12
	if accept {
		credit = max(0, credit-1)
	}
	s.credit[cat] = credit
	return accept
}

// SelectDetail applies sampling before allocating log/span Point fields.
// Accepted data must be fed with FeedSelectedPoint to avoid a second sample.
func SelectDetail(name string, cat point.Category) bool {
	ePtsVec.WithLabelValues(name, cat.String()).Inc()
	if globalSender == nil || globalSender.sampling == nil || (cat != point.Logging && cat != point.Tracing) {
		return true
	}
	s := globalSender.sampling
	s.Lock()
	defer s.Unlock()
	return s.acceptLocked(cat.String())
}

func (s *sampling) autoRate(ctx context.Context) {
	fn := func() {
		var lastStats map[string]float64
		tk := time.NewTicker(time.Minute)
		defer tk.Stop()
		for {
			select {
			case <-tk.C:
				lastStats = s.changeRate(lastStats)
			case <-ctx.Done():
				return
			}
		}
	}

	go fn()
}

func (s *sampling) changeRate(lastStats map[string]float64) map[string]float64 {
	s.Lock()
	defer s.Unlock()

	curStats, _ := getTotalPtsMetric()
	rate := calRate(lastStats, curStats, s.ptsPerMinute)
	lastStats = curStats
	for cat, val := range rate {
		s.rate[cat] = val
	}
	log.Infof("rate changed: %v", s.rate)
	return lastStats
}

func calRate(prv, cur, limit map[string]float64) map[string]float64 {
	rate := map[string]float64{}
	for c, v := range cur {
		if prv, ok := prv[c]; ok {
			count := v - prv
			if limit, ok := limit[c]; ok && count > 0 && limit > 0 {
				r := limit / count
				if r > 0.99 {
					r = 1
				}
				rate[c] = r
			}
		}
	}
	return rate
}

func getTotalPtsMetric() (map[string]float64, error) {
	r := map[string]float64{}
	mfs, err := stats.GetRegistry().Gather()
	if err != nil {
		return nil, err
	}
	for _, m := range mfs {
		if m.GetName() != "dkebpf_exporter_points_total" {
			continue
		}
		for _, v := range m.GetMetric() {
			for _, lb := range v.GetLabel() {
				if *lb.Name == "category" {
					r[*lb.Value] += *(v.GetCounter().Value)
				}
			}
		}
	}
	return r, nil
}
