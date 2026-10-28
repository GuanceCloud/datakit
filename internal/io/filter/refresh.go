// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package filter

import (
	"crypto/md5" //nolint:gosec
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	fp "github.com/GuanceCloud/cliutils/filter"
)

func (f *filter) refresh(body []byte) error {
	bodymd5 := fmt.Sprintf("%x", md5.Sum(body)) //nolint:gosec
	f.mtx.RLock()
	unchanged := bodymd5 == f.md5
	f.mtx.RUnlock()
	if unchanged {
		return nil
	}

	l.Infof("try refresh filter %q", body)

	// try refresh conditions
	var filters Filters
	if err := json.Unmarshal(body, &filters); err != nil {
		l.Errorf("json.Unmarshal: %v", err)
		return err
	}

	// Build the entire replacement before publishing so a parse failure leaves
	// the last valid rules and their checksum intact.
	conditions := make(map[string]fp.WhereConditions, len(filters.Filters))
	rawConditions := make(map[string]string, len(filters.Filters))
	for k, v := range filters.Filters {
		conds, err := GetConds(v)
		if err != nil {
			l.Errorf("GetConds failed: %v", err)
			return err
		}
		conditions[k] = conds

		l.Debugf("set raw filter conditions %v on %s", v, k)
		rawConditions[k] = strings.Join(v, " ")
	}

	f.mtx.Lock()
	if bodymd5 == f.md5 {
		f.mtx.Unlock()
		return nil
	}
	f.conditions = conditions
	f.rawConditions = rawConditions
	f.md5 = bodymd5
	if filters.PullInterval > 0 && f.pullInterval != filters.PullInterval {
		l.Infof("set pull interval from %s to %s", f.pullInterval, filters.PullInterval)
		f.pullInterval = filters.PullInterval
		f.tick.Reset(f.pullInterval)
	}
	f.mtx.Unlock()

	filtersUpdateCount.Inc()
	lastUpdate.Set(float64(time.Now().Unix()))

	if err := dump(body, f.dumpDir); err != nil {
		l.Warnf("dump: %s, ignored", err)
	}
	return nil
}

func dump(rules []byte, dir string) error {
	return os.WriteFile(filepath.Join(dir, ".pull"), rules, os.ModePerm)
}
