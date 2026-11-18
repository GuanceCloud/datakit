// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package mysql

import (
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestCollectPropagatesBasicInfoError(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.timeoutDuration = time.Second
	ipt.Object.Enable = false

	failure := errors.New("database unavailable")
	mock.ExpectQuery("SHOW GLOBAL STATUS LIKE 'Uptime';").WillReturnError(failure)
	_, err = ipt.Collect()
	require.ErrorIs(t, err, failure)

	mock.ExpectQuery("SHOW GLOBAL STATUS LIKE 'Uptime';").WillReturnRows(
		sqlmock.NewRows([]string{"Variable_name", "Value"}).AddRow("Uptime", 120),
	)
	_, err = ipt.Collect()
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestBuildMysqlObjectRatesInitialBaseline(t *testing.T) {
	ipt := defaultInput()
	ipt.objectMetric = &objectMertric{}
	ipt.globalStatus = map[string]interface{}{
		"Queries": int64(100000), "Com_commit": int64(1000), "Com_rollback": int64(100),
	}
	_, err := ipt.buildMysql()
	require.NoError(t, err)
	require.Zero(t, ipt.objectMetric.QPS)
	require.Zero(t, ipt.objectMetric.TPS)

	ipt.objectMetric.Time = time.Now().Add(-10 * time.Second)
	ipt.globalStatus["Queries"] = int64(100010)
	ipt.globalStatus["Com_commit"] = int64(1004)
	ipt.globalStatus["Com_rollback"] = int64(106)
	_, err = ipt.buildMysql()
	require.NoError(t, err)
	require.InDelta(t, 1, ipt.objectMetric.QPS, 0.01)
	require.InDelta(t, 1, ipt.objectMetric.TPS, 0.01)
}

func TestRegexNameFilter(t *testing.T) {
	t.Run("empty includes all", func(t *testing.T) {
		filter, err := newRegexNameFilter(nil, nil)
		require.NoError(t, err)
		require.True(t, filter.allow("orders"))
	})

	t.Run("exclude takes precedence", func(t *testing.T) {
		filter, err := newRegexNameFilter([]string{`^app_`}, []string{`_tmp$`})
		require.NoError(t, err)
		require.True(t, filter.allow("app_orders"))
		require.False(t, filter.allow("app_orders_tmp"))
		require.False(t, filter.allow("system_orders"))
	})

	t.Run("invalid pattern", func(t *testing.T) {
		_, err := newRegexNameFilter([]string{"["}, nil)
		require.Error(t, err)
	})
}

func TestGetMysqlDatabasesAppliesFilterBeforeCollectingTables(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.timeoutDuration = time.Second
	ipt.Object.CollectSchemas.IncludeDatabases = []string{`^app_db$`}
	require.NoError(t, ipt.Object.CollectSchemas.initFilters())

	databaseRows := sqlmock.NewRows([]string{
		"name",
		"default_character_set_name",
		"default_collation_name",
	}).
		AddRow("app_db", "utf8mb4", "utf8mb4_general_ci").
		AddRow("archive_db", "utf8mb4", "utf8mb4_general_ci")
	mock.ExpectQuery(`FROM information_schema\.SCHEMATA`).WillReturnRows(databaseRows)
	mock.ExpectQuery(`WHERE TABLE_SCHEMA = 'app_db'`).WillReturnRows(
		sqlmock.NewRows([]string{"name", "engine", "row_format", "create_time"}),
	)

	databases, err := ipt.getMysqlDatabases()
	require.NoError(t, err)
	require.Len(t, databases, 1)
	require.Equal(t, "app_db", databases[0].Name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetDatabaseTablesFiltersBeforePopulatingMetadata(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.timeoutDuration = time.Second
	ipt.Interval.Duration = time.Second
	ipt.Object.CollectSchemas.IncludeTables = []string{`^orders$`}
	require.NoError(t, ipt.Object.CollectSchemas.initFilters())

	tableRows := sqlmock.NewRows([]string{"name", "engine", "row_format", "create_time"}).
		AddRow("audit_log", "InnoDB", "Dynamic", "2026-07-27 10:00:00")
	mock.ExpectQuery(`FROM information_schema\.TABLES`).WillReturnRows(tableRows)

	tables, err := ipt.getDatabaseTables("app_db")
	require.NoError(t, err)
	require.Empty(t, tables)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGetDatabaseTablesWithNullCreateTime(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer db.Close() //nolint:errcheck

	ipt := defaultInput()
	ipt.db = db
	ipt.timeoutDuration = time.Second
	ipt.Interval.Duration = time.Minute
	require.NoError(t, ipt.Object.CollectSchemas.initFilters())

	const createTime = "2026-10-26 10:00:00"
	tableRows := sqlmock.NewRows([]string{"name", "engine", "row_format", "create_time"}).
		AddRow("before_null", "InnoDB", "Dynamic", createTime).
		AddRow("null_time", "InnoDB", "Dynamic", nil).
		AddRow("after_null", "InnoDB", "Dynamic", createTime)
	mock.ExpectQuery(regexp.QuoteMeta(fmt.Sprintf(sqlGetDatabaseTables, "app_db"))).WillReturnRows(tableRows)

	const tableNames = `"before_null","null_time","after_null"`
	columnRows := sqlmock.NewRows([]string{
		"table_name", "name", "column_type", "column_default", "nullable", "ordinal_position", "column_key", "extra",
	}).AddRow("after_null", "id", "bigint", nil, "NO", 1, "PRI", "")
	mock.ExpectQuery(regexp.QuoteMeta(fmt.Sprintf(sqlGetTableColumns, "app_db", tableNames))).WillReturnRows(columnRows)
	mock.ExpectQuery(regexp.QuoteMeta(fmt.Sprintf(sqlGetTablePartitions, "app_db", tableNames))).WillReturnRows(
		sqlmock.NewRows([]string{"table_name"}),
	)
	mock.ExpectQuery(regexp.QuoteMeta(fmt.Sprintf(sqlGetTableForeignKeys, "app_db", tableNames))).WillReturnRows(
		sqlmock.NewRows([]string{"table_name"}),
	)
	mock.ExpectQuery(regexp.QuoteMeta(sqlIndexesExpressionColumnCheck)).WillReturnRows(
		sqlmock.NewRows([]string{"count"}).AddRow(1),
	)
	mock.ExpectQuery(regexp.QuoteMeta(fmt.Sprintf(sqlGetIndexes8, "app_db", tableNames))).WillReturnRows(
		sqlmock.NewRows([]string{"table_name"}),
	)

	tables, err := ipt.getDatabaseTables("app_db")
	require.NoError(t, err)
	require.Len(t, tables, 3)
	for i, name := range []string{"before_null", "null_time", "after_null"} {
		require.Equal(t, name, tables[i].Name)
	}
	require.Equal(t, createTime, tables[0].CreateTime)
	require.Empty(t, tables[1].CreateTime)
	require.Equal(t, createTime, tables[2].CreateTime)
	require.Len(t, tables[2].Columns, 1)
	require.Equal(t, "id", tables[2].Columns[0].Name)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestDefaultObjectSchemaCollectionEnabled(t *testing.T) {
	require.True(t, defaultInput().Object.CollectSchemas.Enabled)
}

func TestInvalidObjectSchemaFilterDisablesOnlySchemaCollection(t *testing.T) {
	ipt := defaultInput()
	ipt.Object.CollectSchemas.IncludeTables = []string{"["}

	ipt.initObjectCollectSchemas()

	require.True(t, ipt.Object.Enable)
	require.False(t, ipt.Object.CollectSchemas.Enabled)
}
