// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package oracle

import (
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/GuanceCloud/cliutils/point"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/config"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	dkio "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/io"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/ntp"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

const metricNameDataGuard = "oracle_dataguard"

const sqlDataGuardStats = `SELECT /* DK */ name, value
FROM v$dataguard_stats
WHERE LOWER(name) IN ('transport lag', 'apply lag', 'apply finish time')`

var dataGuardIntervalPattern = regexp.MustCompile(`^\+?([0-9]{1,9})\s+([0-9]{2}):([0-9]{2}):([0-9]{2}(?:\.[0-9]{1,9})?)$`)

type dataGuardRow struct {
	Name  string         `db:"NAME"`
	Value sql.NullString `db:"VALUE"`
}

// parseDataGuardInterval converts Oracle's day-to-second interval to seconds.
func parseDataGuardInterval(value string) (float64, error) {
	m := dataGuardIntervalPattern.FindStringSubmatch(strings.TrimSpace(value))
	if m == nil {
		return 0, fmt.Errorf("invalid Data Guard interval %q", value)
	}
	days, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid days in Data Guard interval %q: %w", value, err)
	}
	hours, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil || hours >= 24 {
		return 0, fmt.Errorf("invalid hours in Data Guard interval %q", value)
	}
	minutes, err := strconv.ParseInt(m[3], 10, 64)
	if err != nil || minutes >= 60 {
		return 0, fmt.Errorf("invalid minutes in Data Guard interval %q", value)
	}
	seconds, err := strconv.ParseFloat(m[4], 64)
	if err != nil || seconds >= 60 {
		return 0, fmt.Errorf("invalid seconds in Data Guard interval %q", value)
	}
	return float64(days*86400+hours*3600+minutes*60) + seconds, nil
}

func (ipt *Input) collectOracleDataGuard(ptsTime time.Time) {
	var (
		start = time.Now()
		rows  []dataGuardRow
		pts   []*point.Point
	)

	if ipt.isMetricExclude(metricNameDataGuard) {
		l.Debugf("metric [%s] is excluded, ignored", metricNameDataGuard)
		return
	}

	if err := selectWrapper(ipt, &rows, sqlDataGuardStats, getMetricName(metricNameDataGuard, "lag")); err != nil {
		l.Warnf("failed to collect Data Guard statistics: %s", err)
		return
	}
	kvs := ipt.getKVs()
	for _, row := range rows {
		var field string
		switch strings.ToLower(row.Name) {
		case "transport lag":
			field = "transport_lag"
		case "apply lag":
			field = "apply_lag"
		case "apply finish time":
			field = "apply_finish_time"
		default:
			continue
		}
		if !row.Value.Valid {
			continue
		}
		seconds, err := parseDataGuardInterval(row.Value.String)
		if err != nil {
			l.Warnf("skip Data Guard %s: %s", row.Name, err)
			continue
		}
		kvs = kvs.Set(field+"_seconds", seconds)
	}

	if kvs.FieldCount() == 0 {
		return
	}
	opts := ipt.getKVsOptsWithTime(ptsTime)
	pts = append(pts, point.NewPoint(metricNameDataGuard, kvs, opts...))

	if err := ipt.feeder.Feed(point.Metric,
		pts,
		dkio.WithCollectCost(time.Since(start)),
		dkio.WithElection(ipt.Election),
		dkio.WithSource(inputName), dkio.WithInput(inputName),
		dkio.WithMeasurement(ipt.overrideMeasurement)); err != nil {
		l.Warnf("feeder.Feed: %s, ignored", err)
	}
}

func (ipt *Input) runDataGuardCollector() {
	duration := ipt.DataGuard.Interval.Duration
	if duration <= 0 {
		duration = 10 * time.Second
	}
	duration = config.ProtectedInterval(minInterval, maxInterval, duration)
	tick := time.NewTicker(duration)
	defer tick.Stop()

	ptsTime := ntp.Now()
	for {
		if ipt.pause.Load() {
			l.Debugf("not leader, Data Guard collection skipped")
		} else {
			ipt.collectOracleDataGuard(ptsTime)
		}

		select {
		case <-datakit.Exit.Wait():
			l.Info("Data Guard collection exit")
			return
		case <-ipt.semStop.Wait():
			l.Info("Data Guard collection return")
			return
		case tt := <-tick.C:
			ptsTime = inputs.AlignTime(tt, ptsTime, duration)
		}
	}
}
