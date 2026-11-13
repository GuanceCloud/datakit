// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package oracle

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestGetFullSQLTextCleanupAndExit(t *testing.T) {
	ipt := &Input{Host: "127.0.0.1", Port: -1, timeoutDuration: time.Second}
	ipt.goOraConnectionMu.Lock()
	ipt.closeGoOraConnectionLocked()
	ipt.goOraConnectionMu.Unlock()
	var statement string
	// Error cleanup must still allow a connection attempt; the invalid port prevents network access.
	require.ErrorContains(t, ipt.getFullSQLText(context.Background(), &statement, "sql_id", "test"),
		"failed to create go-ora connection")

	ipt.exit()
	const workers = 8
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			var statement string
			errs <- ipt.getFullSQLText(context.Background(), &statement, "sql_id", "test")
		}()
	}
	ipt.exit() // Repeated shutdown is safe while late DBM requests arrive.
	for i := 0; i < workers; i++ {
		require.EqualError(t, <-errs, "oracle input has exited")
	}
	require.Nil(t, ipt.goOraConnection)
}

func mockOraclePool(t *testing.T) (*sqlx.DB, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, mock.ExpectationsWereMet())
		mock.ExpectClose()
		require.NoError(t, db.Close())
	})
	return sqlx.NewDb(db, "sqlmock"), mock
}

func TestSetupDBFailureKeepsOldPool(t *testing.T) {
	oldDB, mock := mockOraclePool(t)
	// The invalid port makes the new pool's Ping fail before any network access.
	ipt := &Input{db: oldDB, Host: "127.0.0.1", Port: -1, timeoutDuration: time.Second}
	require.Error(t, ipt.setupDB(oldDB))
	require.Same(t, oldDB, ipt.getDB())
	mock.ExpectPing()
	require.NoError(t, oldDB.Ping(), "failed replacement must not close the current pool")
}

func TestSetupDBIgnoresRetiredPool(t *testing.T) {
	oldDB, oldMock := mockOraclePool(t)
	newDB, newMock := mockOraclePool(t)
	oldMock.ExpectClose()
	require.NoError(t, oldDB.Close())
	ipt := &Input{db: newDB, Host: "127.0.0.1", Port: -1, timeoutDuration: time.Second}
	require.NoError(t, ipt.setupDB(oldDB), "a stale error must not replace the current pool")
	require.Same(t, newDB, ipt.getDB())
	newMock.ExpectPing()
	require.NoError(t, newDB.Ping())
	newMock.ExpectClose()

	const workers = 8
	start := make(chan struct{})
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			ipt.getDB()
			errs <- ipt.setupDB(oldDB)
		}()
	}
	close(start)
	ipt.exit()
	for i := 0; i < workers; i++ {
		require.NoError(t, <-errs)
	}
	require.Nil(t, ipt.getDB())
	require.NoError(t, ipt.setupDB(newDB), "a late error must not reopen the pool after exit")
}
