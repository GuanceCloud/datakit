// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

// Package exporter collect RealTime data.
package exporter

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
)

func TestGetKeyNameAPICacheMiss(t *testing.T) {
	for _, tc := range []struct {
		name, key, baseKey, metric string
	}{
		{"with parameters", "system.cpu.util[,user]", "system.cpu.util", "system_cpu_util"},
		{"without parameters", "kernel.maxfiles", "kernel.maxfiles", "kernel_maxfiles"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				response := strings.ReplaceAll(`{"jsonrpc":"2.0","result":[{"itemid":"123","type":"0","name":"Test item","key_":"ITEM_KEY","hostid":"456","units":"%"}],"id":1}`, "ITEM_KEY", tc.key)
				_, err := w.Write([]byte(response))
				if err != nil {
					t.Errorf("write API response: %v", err)
				}
			}))
			t.Cleanup(server.Close)
			cd := &CacheData{
				api:   &ZabbixAPI{server: server.URL},
				Items: make(map[int64]*ItemC),
				Measurements: map[string]*Measurement{
					tc.baseKey: {Metric: tc.metric},
				},
			}
			require.Equal(t, tc.metric, cd.getKeyName("Test item", 123))
			require.Equal(t, tc.baseKey, cd.Items[123].key)
			require.Equal(t, "%", cd.Items[123].Units)
			server.Close()
			require.Equal(t, tc.metric, cd.getKeyName("Test item", 123))
		})
	}
}

func TestMetadataRowsError(t *testing.T) {
	readErr := errors.New("interrupted metadata query")
	for _, tc := range []struct {
		name  string
		rows  *sqlmock.Rows
		query string
		read  func(*CacheData, *sql.DB) error
	}{
		{
			name: "items", query: "select itemid,type,name,key_,hostid,units from items",
			rows: sqlmock.NewRows([]string{"itemid", "type", "name", "key_", "hostid", "units"}).
				AddRow(123, 0, "CPU", "system.cpu.util[,user]", 456, "%").
				AddRow(124, 0, "CPU", "system.cpu.util[,system]", 456, "%").RowError(1, readErr),
			read: (*CacheData).readItemsFromDB,
		},
		{
			name: "interface", query: "select hostid,main,type,ip from interface",
			rows: sqlmock.NewRows([]string{"hostid", "main", "type", "ip"}).
				AddRow(456, 1, 1, "192.0.2.10").AddRow(457, 1, 1, "192.0.2.11").RowError(1, readErr),
			read: (*CacheData).readInterfaceFromDB,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			t.Cleanup(func() {
				require.NoError(t, db.Close())
				require.NoError(t, mock.ExpectationsWereMet())
			})
			mock.ExpectQuery(tc.query).WillReturnRows(tc.rows).RowsWillBeClosed()
			cd := &CacheData{Items: make(map[int64]*ItemC), Interfaces: make(map[int64]*InterfaceC)}
			require.ErrorIs(t, tc.read(cd, db), readErr)
			mock.ExpectClose()
		})
	}
}

func TestCacheData_readMeasurementFromDir(t *testing.T) {
	dir := t.TempDir()
	fileName := "agentitem.yaml"
	err := os.WriteFile(filepath.Join(dir, fileName), []byte(data), 0o600)
	if err != nil {
		t.Errorf("write ro file err = %v", err)
		return
	}
	fs, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range fs {
		if strings.HasSuffix(entry.Name(), "yaml") {
			t.Logf("yaml file name=%s", entry.Name())
		}
	}
}

var data = `
- measurement: Kernel
  metric: kernel_maxfiles
  key: kernel.maxfiles
  params: []
  values: []
- measurement: Kernel
  metric: kernel_maxproc
  key: kernel.maxproc
  params: []
  values: []
- measurement: Kernel
  metric: kernel_openfiles
  key: kernel.openfiles
  params: []
  values: []
- measurement: Log_monitoring
  metric: log
  key: log
  params:
    - file
    - regexp
    - encoding
    - maxlines
    - mode
    - output
    - maxdelay
    - options
    - persistent_dir
  values:
    - ''
    - ''
    - ''
    - '100'
    - all
    - ''
    - ''
    - ''
-`

func TestDatabaseConfig(t *testing.T) {
	for _, tc := range []struct {
		name, config        string
		wantError, postgres bool
	}{
		{name: "missing", wantError: true},
		{name: "both", config: "[[inputs.zabbix_exporter]]\n[inputs.zabbix_exporter.mysql]\n[inputs.zabbix_exporter.postgresql]", wantError: true},
		{name: "mysql", config: "[[inputs.zabbix_exporter]]\n[inputs.zabbix_exporter.mysql]\ndb_host='localhost'\ndb_port='3306'"},
		{name: "postgres", config: "[[inputs.zabbix_exporter]]\n[inputs.zabbix_exporter.postgresql]\ndb_host='localhost'\nuser='reader'", postgres: true},
		{name: "invalid ssl", config: "[[inputs.zabbix_exporter]]\n[inputs.zabbix_exporter.postgresql]\ndb_host='localhost'\nuser='reader'\npw='secret'\nsslmode='bad'", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var config struct {
				Inputs struct {
					ZabbixExporter []Input `toml:"zabbix_exporter"`
				} `toml:"inputs"`
			}
			_, err := toml.Decode(tc.config, &config)
			require.NoError(t, err)
			var input Input
			if len(config.Inputs.ZabbixExporter) > 0 {
				input = config.Inputs.ZabbixExporter[0]
			}
			db, err := openDatabase(input.Mysql, input.Postgresql)
			if tc.wantError {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "secret")
				return
			}
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			if tc.postgres {
				require.IsType(t, &stdlib.Driver{}, db.Driver())
			} else {
				require.IsType(t, &mysql.MySQLDriver{}, db.Driver())
			}
		})
	}
}

func TestPostgresqlConnectionConfig(t *testing.T) {
	pg := &Postgresql{DBHost: "::1", User: "reader@tenant", PW: "a:/?#% '"}
	cfg, err := pg.connectionConfig()
	require.NoError(t, err)
	require.Equal(t, pg.User, cfg.User)
	require.Equal(t, pg.PW, cfg.Password)
	require.Equal(t, "::1", cfg.Host)
	require.Equal(t, uint16(5432), cfg.Port)
	require.Equal(t, "zabbix", cfg.Database)
	require.Nil(t, cfg.TLSConfig)
	pg.Database = "tenant db"
	pg.SSLMode = "require"
	pg.DBPort = "15432"
	cfg, err = pg.connectionConfig()
	require.NoError(t, err)
	require.Equal(t, "tenant db", cfg.Database)
	require.Equal(t, uint16(15432), cfg.Port)
	require.NotNil(t, cfg.TLSConfig)
	for _, tc := range []struct {
		name   string
		config Postgresql
	}{
		{name: "missing host", config: Postgresql{User: "reader"}},
		{name: "missing user", config: Postgresql{DBHost: "localhost"}},
		{name: "invalid port", config: Postgresql{DBHost: "localhost", User: "reader", PW: "secret", DBPort: "bad"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := tc.config.connectionConfig()
			require.Error(t, err)
			require.NotContains(t, err.Error(), "secret")
		})
	}
}

// The optional test uses only temporary tables on a local test PostgreSQL server.
// Credentials: reader/test-password, database: zabbix, TLS: disabled.
func TestPostgresqlMetadata(t *testing.T) {
	port := os.Getenv("ZABBIX_POSTGRES_TEST_PORT")
	if port == "" {
		t.Skip("ZABBIX_POSTGRES_TEST_PORT is not set")
	}
	db, err := openDatabase(nil, &Postgresql{DBHost: "127.0.0.1", DBPort: port, User: "reader", PW: "test-password", SSLMode: "disable"})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	db.SetMaxOpenConns(1)
	for _, query := range []string{
		`CREATE TEMP TABLE items (itemid bigint PRIMARY KEY, type integer NOT NULL, name varchar(255) NOT NULL, key_ varchar(2048) NOT NULL, hostid bigint NOT NULL, units varchar(255) NOT NULL)`,
		`CREATE TEMP TABLE interface (interfaceid bigint PRIMARY KEY, hostid bigint NOT NULL, main integer NOT NULL, type integer NOT NULL, ip varchar(64) NOT NULL)`,
		`INSERT INTO items VALUES (123,0,'CPU usage','system.cpu.util[,user]',456,'%')`,
		`INSERT INTO interface VALUES (1,456,1,1,'192.0.2.10')`,
	} {
		_, err = db.Exec(query)
		require.NoError(t, err)
	}
	cd := &CacheData{Items: make(map[int64]*ItemC), Interfaces: make(map[int64]*InterfaceC)}
	require.NoError(t, cd.readItemsFromDB(db))
	require.NoError(t, cd.readInterfaceFromDB(db))
	require.Equal(t, "system.cpu.util", cd.getKeyName("CPU", 123))
	require.Equal(t, "%", cd.Items[123].Units)
	require.Equal(t, "192.0.2.10", cd.Interfaces[456].IP)
	_, err = db.Exec(`UPDATE items SET units='updated' WHERE itemid=123`)
	require.NoError(t, err)
	require.NoError(t, cd.readItemsFromDB(db))
	require.Equal(t, "updated", cd.Items[123].Units)
}
