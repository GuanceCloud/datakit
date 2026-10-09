// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mysql

import (
	"database/sql"
	"math"
	"strconv"
)

// Maps current field names to legacy names. Read-only after initialization.
var replicationAliases = map[string]string{
	"Replica_IO_Running":    "Slave_IO_Running",
	"Replica_SQL_Running":   "Slave_SQL_Running",
	"Seconds_Behind_Source": "Seconds_Behind_Master",
	"Exec_Source_Log_Pos":   "Exec_Master_Log_Pos",
	"Source_Server_Id":      "Master_Server_Id",
	"Source_Host":           "Master_Host",
	"Source_User":           "Master_User",
	"Source_Port":           "Master_Port",
	"Source_Log_File":       "Master_Log_File",
}

func replicationMetrics(r rows) map[string]interface{} {
	if r == nil {
		return nil
	}

	res := map[string]interface{}{}

	defer closeRows(r)

	columns, err := r.Columns()
	if err != nil {
		l.Warnf("Error getting columns: %s", err)
		return nil
	}

	rawBytesColumns := make([]sql.RawBytes, len(columns))
	scanArgs := make([]interface{}, len(columns))

	for i := range rawBytesColumns {
		scanArgs[i] = &rawBytesColumns[i]
	}

	for r.Next() {
		// scan for every column
		if err := r.Scan(scanArgs...); err != nil {
			l.Warnf("Scan: %s, ignored", err)
			continue
		}
		for i, key := range columns {
			// A NULL replication delay is unknown, not zero or an empty string.
			if rawBytesColumns[i] == nil {
				delete(res, key)
				continue
			}
			raw := string(rawBytesColumns[i])
			if v, err := strconv.ParseUint(raw, 10, 64); err == nil {
				if v > uint64(math.MaxInt64) {
					l.Warnf("%s exceed maxint64: %d > %d, ignored", key, v, int64(math.MaxInt64))
					continue
				}
				res[key] = int64(v)
			} else {
				res[key] = raw
			}
		}
	}

	return res
}

// Add legacy names for current fields without introducing new names on older servers.
func addReplicationAliases(fields map[string]interface{}) {
	for current, legacy := range replicationAliases {
		if value, ok := fields[current]; ok {
			fields[legacy] = value
		}
	}
}
