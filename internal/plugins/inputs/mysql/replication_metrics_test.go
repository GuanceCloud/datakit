// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mysql

import (
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

// Verify SQL compatibility and the emitted fields together: changing only the
// query would silently drop the renamed fields during measurement construction.
func TestCollectMysqlReplicationCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, version, flavor, query string
		modernColumns                bool
	}{
		{"mysql57", "5.7.44", "MySQL", "SHOW SLAVE STATUS;", false},
		{"mysql8021", "8.0.21", "MySQL", "SHOW SLAVE STATUS;", false},
		{"mysql8022", "8.0.22", "MySQL", "SHOW REPLICA STATUS;", true},
		{"mysql84", "8.4.0", "MySQL", "SHOW REPLICA STATUS;", true},
		{"mysql84-suffix", "8.4.0-commercial", "MySQL", "SHOW REPLICA STATUS;", true},
		{"mariadb1050", "10.5.0", strMariaDB, "SHOW SLAVE STATUS;", false},
		{"mariadb1051", "10.5.1", strMariaDB, "SHOW REPLICA STATUS;", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt, mock := replicationTestInput(t, tc.version, tc.flavor)
			columns := []string{
				"Slave_IO_Running", "Slave_SQL_Running", "Seconds_Behind_Master",
				"Exec_Master_Log_Pos", "Master_Server_Id", "Master_Host",
				"Master_User", "Master_Port", "Master_Log_File", "Last_IO_Errno",
			}
			if tc.modernColumns {
				columns = []string{
					"Replica_IO_Running", "Replica_SQL_Running", "Seconds_Behind_Source",
					"Exec_Source_Log_Pos", "Source_Server_Id", "Source_Host",
					"Source_User", "Source_Port", "Source_Log_File", "Last_IO_Errno",
				}
			}
			mock.ExpectQuery(tc.query).WillReturnRows(sqlmock.NewRows(columns).
				AddRow("Yes", "Yes", 5, 690, 1, "source", "repl", 3306, "mysql-bin.000003", 0))
			expectReplicationWorkers(mock)

			pts, err := ipt.metricCollectMysqlReplication()
			require.NoError(t, err)
			require.Len(t, pts, 1)
			for key, value := range map[string]interface{}{
				"Slave_IO_Running": true, "Replica_IO_Running": true,
				"Slave_SQL_Running": true, "Replica_SQL_Running": true,
				"Seconds_Behind_Master": int64(5), "Seconds_Behind_Source": int64(5),
				"Exec_Master_Log_Pos": int64(690), "Exec_Source_Log_Pos": int64(690),
				"Master_Server_Id": int64(1), "Source_Server_Id": int64(1),
				"Last_IO_Errno": int64(0),
			} {
				if !tc.modernColumns && (strings.HasPrefix(key, "Replica_") || strings.Contains(key, "Source")) {
					value = nil
				}
				require.Equal(t, value, pts[0].Get(key), key)
			}
			logs, err := ipt.buildMysqlReplicationLog()
			require.NoError(t, err)
			require.Len(t, logs, 1)
			for key, value := range map[string]interface{}{
				"Master_Host": "source", "Source_Host": "source",
				"Master_User": "repl", "Source_User": "repl",
				"Master_Port": int64(3306), "Source_Port": int64(3306),
				"Master_Log_File": "mysql-bin.000003", "Source_Log_File": "mysql-bin.000003",
			} {
				if !tc.modernColumns && strings.HasPrefix(key, "Source_") {
					value = nil
				}
				require.Equal(t, value, logs[0].Get(key), key)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

// A stopped or unconfigured replica must not emit a healthy status or zero lag
// when the server reports an unknown delay or no replication channel.
func TestCollectMysqlReplicationStatus(t *testing.T) {
	for _, tc := range []struct {
		name, io, sql string
		lag           driver.Value
		empty         bool
	}{
		{"caught-up", "Yes", "Yes", int64(0), false},
		{"stopped", "No", "No", nil, false},
		{"connecting", "Connecting", "Yes", nil, false},
		{"unconfigured", "", "", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ipt, mock := replicationTestInput(t, "8.4.0", "MySQL")
			rows := sqlmock.NewRows([]string{"Replica_IO_Running", "Replica_SQL_Running", "Seconds_Behind_Source"})
			if !tc.empty {
				rows.AddRow(tc.io, tc.sql, tc.lag)
			}
			mock.ExpectQuery("SHOW REPLICA STATUS;").WillReturnRows(rows)
			expectReplicationWorkers(mock)
			pts, err := ipt.metricCollectMysqlReplication()
			require.NoError(t, err)
			require.Len(t, pts, 1)
			for _, name := range []string{"Seconds_Behind_Master", "Seconds_Behind_Source"} {
				require.Equal(t, tc.lag, pts[0].Get(name), name)
			}
			for _, names := range [][3]string{
				{"Slave_IO_Running", "Replica_IO_Running", tc.io},
				{"Slave_SQL_Running", "Replica_SQL_Running", tc.sql},
			} {
				for _, name := range names[:2] {
					if tc.empty {
						require.Nil(t, pts[0].Get(name), name)
					} else {
						require.Equal(t, names[2] == "Yes", pts[0].Get(name), name)
					}
				}
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func replicationTestInput(t *testing.T, version, flavor string) (*Input, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	t.Cleanup(func() {
		mock.ExpectClose()
		require.NoError(t, db.Close())
	})
	ipt := defaultInput()
	ipt.db = db
	ipt.Replica = true
	ipt.GroupReplica = false
	ipt.Version = &mysqlVersion{version: version, flavor: flavor}
	ipt.timeoutDuration = time.Second
	return ipt, mock
}

func expectReplicationWorkers(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("SELECT THREAD_ID, NAME FROM performance_schema.threads WHERE NAME LIKE '%worker';").
		WillReturnRows(sqlmock.NewRows([]string{"THREAD_ID", "NAME"}))
}
