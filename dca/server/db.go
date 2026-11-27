// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/jmoiron/sqlx"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

const (
	maxUpdatedAtInterval = 24 * time.Hour // list datakits which updated_at > now - maxUpdatedAtInterval
)

const (
	// maxDatakitPageSize caps the page size of the datakit list API.
	maxDatakitPageSize = 200
)

type (
	DB struct {
		db *sqlx.DB
	}
)

const (
	sqlCreateTable = `
create table if not exists datakit (
	id integer primary key autoincrement not null,
	runtime_id text not null,
	arch text not null,
	host_name text not null,
	os text not null,
	run_mode text not null,
	usage_cores int not null,
	version text not null,
	updated_at int not null,
	workspace_uuid text not null,
	ip text not null,
	start_time int not null,
	run_in_container bool not null,
	conn_id string,
	url string,
	status text not null,
	global_host_tags json,
	config json
);

create unique index if not exists datakit_conn_id_index on datakit(conn_id,runtime_id);

create index if not exists datakit_workspace_updated_index on datakit(workspace_uuid,updated_at);

create table if not exists global_host_tags (
	id integer primary key autoincrement not null,
	conn_id text not null,
	workspace_uuid text not null,
	tags JSON not null default '{}'
);

create table if not exists collector_inventory (
	conn_id text primary key,
	workspace_uuid text not null,
	inputs json not null,
	updated_at integer not null
);
create index if not exists collector_inventory_workspace on collector_inventory(workspace_uuid);
`
)

const DefaultDBPath = ":memory:"

func (db *DB) Init() error {
	// open db
	if v, err := sqlx.Open("sqlite", dbPath); err != nil {
		return fmt.Errorf("open sqlite db failed: %w", err)
	} else {
		l.Infof("open sqlite db %s success", dbPath)
		v.SetMaxOpenConns(1)
		db.db = v
	}

	// create table
	if _, err := db.Exec(sqlCreateTable); err != nil {
		return fmt.Errorf("create table failed: %w", err)
	}

	// update datakit status
	if _, err := db.Exec("update datakit set status=?", ws.StatusOffline); err != nil {
		l.Errorf("update datakit failed: %s", err.Error())
		return fmt.Errorf("Init db error:%w ", err)
	}

	if err := db.DeleteExpired(); err != nil {
		return err
	}

	// container rows are re-created on the next registration, so they are only
	// removed here (a running container datakit keeps its session for a long
	// time and must not lose its row during the periodic cleanup).
	if err := db.DeleteContainerRows(); err != nil {
		return err
	}

	l.Info("init db success")

	return nil
}

// DeleteExpired removes the datakits that have not been updated for
// maxUpdatedAtInterval. It runs at startup and periodically afterwards, long
// running DCA processes would otherwise never clean up.
func (db *DB) DeleteExpired() error {
	defer func() {
		if _, err := db.Exec("delete from collector_inventory where conn_id not in (select conn_id from datakit)"); err != nil {
			l.Errorf("clean collector inventories: %s", err)
		}
	}()
	if _, err := db.Exec("delete from datakit where updated_at < ?",
		time.Now().Add(-maxUpdatedAtInterval).UnixMilli()); err != nil {
		return fmt.Errorf("delete old datakit error:%w ", err)
	}

	if _, err := db.Exec("delete from global_host_tags where conn_id not in (select conn_id from datakit)"); err != nil {
		return fmt.Errorf("delete global host tags error:%w ", err)
	}

	return nil
}

// DeleteContainerRows removes the datakits running in containers: their row is
// re-created on the next registration, and after a DCA restart the row of a
// container datakit is stale until it reconnects.
func (db *DB) DeleteContainerRows() error {
	if _, err := db.Exec("delete from datakit where run_in_container=true"); err != nil {
		return fmt.Errorf("delete container datakit error:%w ", err)
	}

	if _, err := db.Exec("delete from global_host_tags where conn_id not in (select conn_id from datakit)"); err != nil {
		return fmt.Errorf("delete global host tags error:%w ", err)
	}

	return nil
}

func (db *DB) Select(sql string, res any, args ...interface{}) error {
	l.Debugf("select sql: %s, args: %v", sql, args)
	return db.db.Select(res, sql, args...)
}

func (db *DB) Exec(sql string, args ...interface{}) (sql.Result, error) {
	return db.db.Exec(sql, args...)
}

// ForceUpdate delete datakit by connID and insert new datakit.
func (db *DB) ForceUpdate(dk *ws.DataKit) error {
	if dk == nil {
		l.Warnf("dks is empty")
		return nil
	}
	// A restarted upgrader can lack the running agent's URL while a config edit
	// is pending. Keep the registration already verified for this instance.
	if dk.Config == "" && dk.RunTimeID != "" {
		err := db.db.Get(&dk.Config, `select coalesce(config,'') from datakit
			where runtime_id=? and workspace_uuid=? and coalesce(config,'')<>''
			order by updated_at desc, id desc limit 1`, dk.RunTimeID, dk.WorkspaceUUID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read existing datakit registration: %w", err)
		}
	}
	if err := db.DeleteByConnID(dk.ConnID, true); err != nil {
		return fmt.Errorf("failed to delete datakit: %w", err)
	}

	if err := db.DeleteSuperseded(dk); err != nil {
		return err
	}

	return db.Insert(dk)
}

func (db *DB) registerAuthenticatedAgent(dk *ws.DataKit, previousConnID string) error {
	tx, err := db.db.Beginx()
	if err != nil {
		return fmt.Errorf("begin DCA Agent registration: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck

	// Restrict the lookup to IDs assigned in the credential file.
	if dk.Config == "" && dk.RunTimeID != "" {
		err := tx.Get(&dk.Config, `select coalesce(config,'') from datakit
			where conn_id in (?, nullif(?, '')) and runtime_id=? and workspace_uuid=? and coalesce(config,'')<>''
			order by updated_at desc, id desc limit 1`, dk.ConnID, previousConnID, dk.RunTimeID, dk.WorkspaceUUID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read existing DCA Agent registration: %w", err)
		}
	}
	if _, err := tx.Exec("delete from datakit where conn_id=?", dk.ConnID); err != nil {
		return fmt.Errorf("replace DCA Agent registration: %w", err)
	}
	if _, err := tx.Exec("delete from collector_inventory where conn_id=? and workspace_uuid<>?", dk.ConnID, dk.WorkspaceUUID); err != nil {
		return fmt.Errorf("clean DCA Agent inventory: %w", err)
	}
	if previousConnID != "" {
		// A deployment can explicitly migrate its compatibility-mode row even
		// when a DataKit restart has changed its runtime ID.
		for _, query := range []string{
			"delete from datakit where conn_id=? and workspace_uuid=?",
			"delete from global_host_tags where conn_id=? and workspace_uuid=?",
			"delete from collector_inventory where conn_id=? and workspace_uuid=?",
		} {
			if _, err := tx.Exec(query, previousConnID, dk.WorkspaceUUID); err != nil {
				return fmt.Errorf("migrate previous DCA Agent registration: %w", err)
			}
		}
	}
	if err := insertDatakit(tx, dk); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteSuperseded removes the rows registered by the same datakit process
// (same runtime id and workspace) with an older conn id.
//
// A datakit reconnects with a new conn id when its IP, the websocket server
// address or the workspace changes; the runtime id stays the same as long as
// the datakit process is alive. Keeping the old row would list the very same
// host twice and report it as offline.
func (db *DB) DeleteSuperseded(dk *ws.DataKit) error {
	if dk == nil || dk.RunTimeID == "" || dk.WorkspaceUUID == "" {
		return nil
	}

	old := []*ws.DataKit{}
	query := "select * from datakit where runtime_id=? and workspace_uuid=? and conn_id<>?"
	if err := db.Select(query, &old, dk.RunTimeID, dk.WorkspaceUUID, dk.ConnID); err != nil {
		return fmt.Errorf("failed to query superseded datakit: %w", err)
	}

	if len(old) == 0 {
		return nil
	}

	for _, o := range old {
		if err := db.DeleteGlobalHostTags(o); err != nil {
			return err
		}
	}

	if _, err := db.Exec(
		"delete from datakit where runtime_id=? and workspace_uuid=? and conn_id<>?",
		dk.RunTimeID, dk.WorkspaceUUID, dk.ConnID,
	); err != nil {
		return fmt.Errorf("failed to delete superseded datakit: %w", err)
	}

	l.Infof("removed %d superseded datakit row(s) of runtime %s", len(old), dk.RunTimeID)
	return nil
}

func (db *DB) Update(dk *ws.DataKit) error {
	updatedAt := time.Now().UnixMilli()
	//nolint:lll
	sql := `
		update datakit set 
			runtime_id=?,arch=?,host_name=?,os=?,version=?,ip=?,
			start_time=?,run_in_container=?,run_mode=?,
			usage_cores=?,updated_at=?,
			workspace_uuid=?,status=?,url=?,global_host_tags=?,
			config=case when ?='' and runtime_id=? and workspace_uuid=? then config else ? end
		where conn_id=?
	`

	globalHostTags := dk.GetGlobalHostTagsString()

	res, err := db.Exec(sql, dk.RunTimeID, dk.Arch, dk.HostName,
		dk.OS, dk.Version, dk.IP, dk.StartTime, dk.RunInContainer,
		dk.RunMode, dk.UsageCores, updatedAt, dk.WorkspaceUUID,
		dk.Status.String(), dk.URL, globalHostTags, dk.Config, dk.RunTimeID, dk.WorkspaceUUID, dk.Config, dk.ConnID)
	if err != nil {
		return fmt.Errorf("execute sql failed: %w", err)
	}
	if affected, err := res.RowsAffected(); err == nil && affected == 0 {
		return fmt.Errorf("datakit not found: %s", dk.ConnID)
	}

	return db.UpdateGlobalHostTags(dk)
}

func (db *DB) UpdateInsert(dk *ws.DataKit) error {
	if v, err := db.Find(dk); err != nil {
		return fmt.Errorf("find dk failed: %w", err)
	} else if v == nil {
		return db.Insert(dk)
	}
	return db.Update(dk)
}

func (db *DB) UpdateByConnID(dk *ws.DataKit, connID string) error {
	updatedAt := time.Now().UnixMilli()
	sql := `
     update datakit 
       set runtime_id=?,arch=?,host_name=?,os=?,version=?,ip=?,
			     start_time=?,run_in_container=?,run_mode=?,usage_cores=?,
					 updated_at=?,workspace_uuid=?,status=?,url=?,global_host_tags=?,config=?
      where conn_id=?
	`
	res, err := db.Exec(sql,
		dk.RunTimeID, dk.Arch, dk.HostName, dk.OS, dk.Version, dk.IP, dk.StartTime,
		dk.RunInContainer, dk.RunMode, dk.UsageCores, updatedAt, dk.WorkspaceUUID,
		dk.Status.String(), dk.URL, dk.GetGlobalHostTagsString(), dk.Config, connID)
	if err != nil {
		return fmt.Errorf("execute sql failed: %w", err)
	}
	if affected, err := res.RowsAffected(); err == nil && affected == 0 {
		return fmt.Errorf("datakit not found: %s", connID)
	}

	return db.UpdateGlobalHostTags(dk)
}

func (db *DB) UpdateGlobalHostTags(dk *ws.DataKit) error {
	return updateGlobalHostTags(db.db, dk)
}

func updateGlobalHostTags(exec sqlx.Execer, dk *ws.DataKit) error {
	if dk == nil {
		return nil
	}
	if err := updateCollectorInventory(exec, dk); err != nil {
		return err
	}

	// delete old global host tags
	if err := deleteGlobalHostTags(exec, dk); err != nil {
		return fmt.Errorf("failed to delete global host tags: %w", err)
	}

	tags := dk.GetGlobalHostTagsString()
	if tags != "" {
		if _, err := exec.Exec("insert into global_host_tags(conn_id,tags,workspace_uuid) values(?,?,?)",
			dk.ConnID, tags, dk.WorkspaceUUID); err != nil {
			return fmt.Errorf("failed to insert global host tags: %w", err)
		}
	}

	return nil
}

func (db *DB) DeleteGlobalHostTags(dk *ws.DataKit) error {
	return deleteGlobalHostTags(db.db, dk)
}

func deleteGlobalHostTags(exec sqlx.Execer, dk *ws.DataKit) error {
	if dk == nil {
		return nil
	}

	if _, err := exec.Exec("delete from global_host_tags where conn_id=?", dk.ConnID); err != nil {
		return fmt.Errorf("exec sql failed: %w", err)
	}

	return nil
}

// checkStatus check if the status transition is valid.
// running -> all state
// all state -> offline
// stopped -> restarting (a live upgrader can recover a stopped DK)
// upgrading | restarting | offline | stopped -> running.
func checkStatus(from, to ws.DataKitStatus) bool {
	if (from == to) || (from == ws.StatusRunning) || (to == ws.StatusOffline) {
		return true
	}

	return to == ws.StatusRunning || (from == ws.StatusStopped && to == ws.StatusRestarting)
}

func (db *DB) UpdateStatus(dk *ws.DataKit, status ws.DataKitStatus) error {
	if dk == nil {
		return nil
	}

	targetDK, err := db.Find(dk)
	if err != nil {
		return fmt.Errorf("failed to find datakit: %w", err)
	}

	if targetDK == nil || targetDK.WorkspaceUUID != dk.WorkspaceUUID {
		return fmt.Errorf("datakit not found")
	}

	if !checkStatus(targetDK.Status, status) {
		return fmt.Errorf("invalid status transition: %s -> %s", targetDK.Status, status)
	}

	result, err := db.Exec("update datakit set status=? where conn_id=? and workspace_uuid=?",
		status.String(), dk.ConnID, dk.WorkspaceUUID)
	if err != nil {
		return err
	}
	if affected, err := result.RowsAffected(); err == nil && affected == 0 {
		return fmt.Errorf("datakit not found")
	}
	return nil
}

func (db *DB) Heartbeat(connID string) error {
	updatedAt := time.Now().UnixMilli()
	_, err := db.Exec("update datakit set updated_at=? where conn_id=?", updatedAt, connID)
	return err
}

func (db *DB) Insert(dk *ws.DataKit) error {
	return insertDatakit(db.db, dk)
}

func insertDatakit(exec sqlx.Execer, dk *ws.DataKit) error {
	if dk == nil {
		return nil
	}

	updatedAt := time.Now().UnixMilli()
	sql := `
	  insert into 
		  datakit(runtime_id,arch,host_name,os,version,ip,
			  start_time,run_in_container,run_mode,usage_cores,updated_at,
			   workspace_uuid,conn_id,status,url,global_host_tags,config) 
		  values(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
  `
	_, err := exec.Exec(sql, dk.RunTimeID, dk.Arch, dk.HostName, dk.OS,
		dk.Version, dk.IP, dk.StartTime, dk.RunInContainer, dk.RunMode, dk.UsageCores,
		updatedAt, dk.WorkspaceUUID, dk.ConnID, ws.StatusRunning, dk.URL, dk.GetGlobalHostTagsString(), dk.Config)
	if err != nil {
		return fmt.Errorf("execute sql failed: %w", err)
	}

	return updateGlobalHostTags(exec, dk)
}

// Delete update datakit status to offline when datakit is online.
// Don't delete datakit when datakit is upgrading.
func (db *DB) Delete(dk *ws.DataKit, isHard bool) error {
	if dk == nil {
		return nil
	}
	if isHard {
		_, err := db.Exec("delete from datakit where conn_id=?", dk.ConnID)
		if err != nil {
			return fmt.Errorf("execute sql failed: %w", err)
		}

		return db.DeleteGlobalHostTags(dk)
	}

	_, err := db.Exec("update datakit set status=? where conn_id=?", ws.StatusOffline, dk.ConnID)
	return err
}

func (db *DB) DeleteByConnID(connID string, isHard bool) error {
	if isHard {
		_, err := db.Exec("delete from datakit where conn_id=?", connID)
		return err
	}

	_, err := db.Exec("update datakit set status=? where conn_id=?", ws.StatusOffline, connID)
	return err
}

func (db *DB) Find(dk *ws.DataKit) (*ws.DataKit, error) {
	rows := []ws.DataKit{}
	if err := db.Select("select * from datakit where conn_id=?", &rows, dk.ConnID); err != nil {
		return nil, fmt.Errorf("failed to query datakit: %w", err)
	}

	switch {
	case len(rows) == 0:
		return nil, nil
	case len(rows) > 1:
		return nil, fmt.Errorf("duplicated datakit found")
	default:
		return &rows[0], nil
	}
}
