// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
)

const openAPITaskSchema = `
CREATE TABLE IF NOT EXISTS openapi_tasks (
 id TEXT PRIMARY KEY, workspace TEXT NOT NULL, credential TEXT NOT NULL, subject TEXT NOT NULL,
 idempotency_key TEXT NOT NULL, fingerprint TEXT NOT NULL, request TEXT NOT NULL,
 state TEXT NOT NULL, created_at INTEGER NOT NULL,
 UNIQUE(workspace, credential, idempotency_key)
);
CREATE TABLE IF NOT EXISTS openapi_task_targets (
 task_id TEXT NOT NULL, host_id TEXT NOT NULL, state TEXT NOT NULL,
 config_status TEXT NOT NULL, apply_status TEXT NOT NULL, error_code TEXT NOT NULL,
 updated_at INTEGER NOT NULL, PRIMARY KEY(task_id, host_id)
);
CREATE INDEX IF NOT EXISTS openapi_targets_state ON openapi_task_targets(state, task_id);
`

type openAPITarget struct {
	HostID   string `json:"host_id"`
	Revision string `json:"revision,omitempty"`
}

type openAPITaskRequest struct {
	Resource  string          `json:"resource,omitempty"`
	Operation string          `json:"operation"`
	Input     string          `json:"input,omitempty"`
	FileName  string          `json:"file_name,omitempty"`
	Content   string          `json:"content,omitempty"`
	Apply     string          `json:"apply"`
	Targets   []openAPITarget `json:"targets"`
}

func (p openAPITaskRequest) config(target openAPITarget) ws.CollectorConfigRequest {
	return ws.CollectorConfigRequest{Operation: p.Operation, Input: p.Input, FileName: p.FileName, Content: p.Content, Revision: target.Revision}
}

func (p *openAPITaskRequest) validate() error {
	if p.Resource != "" && p.Resource != "collector_config" && p.Resource != snmpProfileResource {
		return fmt.Errorf("invalid task resource")
	}
	if p.Apply == "" {
		p.Apply = "save"
	}
	if len(p.Targets) == 0 || len(p.Targets) > 5000 {
		return fmt.Errorf("provide 1 to 5000 explicit targets")
	}
	if p.Apply != "save" && p.Apply != "reload" && p.Apply != "restart" {
		return fmt.Errorf("apply must be save, reload or restart")
	}
	if p.Operation != "reload" && p.Operation != "restart" {
		if p.Operation == "read" {
			return fmt.Errorf("read uses the collector-config GET endpoint")
		}
		// The same content is sent to every target; parse it only once.
		var err error
		if p.Resource == snmpProfileResource {
			err = p.validateProfile()
		} else {
			err = ws.ValidateCollectorConfigRequest(p.config(p.Targets[0]))
		}
		if err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for _, target := range p.Targets {
		if target.HostID == "" || len(target.HostID) > 256 || seen[target.HostID] {
			return fmt.Errorf("invalid or duplicate host_id")
		}
		seen[target.HostID] = true
		if p.Operation == "reload" || p.Operation == "restart" {
			if p.Resource == snmpProfileResource || p.Input != "" || p.FileName != "" || p.Content != "" || target.Revision != "" || p.Apply != "save" {
				return fmt.Errorf("standalone reload/restart must not contain configuration or apply parameters")
			}
			continue
		}
		if p.Operation == "update" || p.Operation == "delete" {
			revision, err := hex.DecodeString(target.Revision)
			if err != nil || len(revision) != sha256.Size || target.Revision != strings.ToLower(target.Revision) {
				return fmt.Errorf("every update/delete target requires its current SHA-256 revision")
			}
		} else if target.Revision != "" {
			return fmt.Errorf("create does not accept a revision")
		}
	}
	return nil
}

type openAPITask struct {
	ID             string `json:"id" db:"id"`
	Workspace      string `json:"workspace" db:"workspace"`
	Credential     string `json:"credential_id" db:"credential"`
	Subject        string `json:"subject_id" db:"subject"`
	IdempotencyKey string `json:"-" db:"idempotency_key"`
	Fingerprint    string `json:"-" db:"fingerprint"`
	Request        string `json:"-" db:"request"`
	State          string `json:"state" db:"state"`
	CreatedAt      int64  `json:"created_at" db:"created_at"`
}

type openAPITargetResult struct {
	HostName     string `json:"host_name,omitempty" db:"host_name"`
	TaskID       string `json:"task_id" db:"task_id"`
	HostID       string `json:"host_id" db:"host_id"`
	State        string `json:"state" db:"state"`
	ConfigStatus string `json:"config_status" db:"config_status"`
	ApplyStatus  string `json:"apply_status" db:"apply_status"`
	ErrorCode    string `json:"error_code" db:"error_code"`
	UpdatedAt    int64  `json:"updated_at" db:"updated_at"`
}

type openAPIHost struct {
	HostID    string `json:"host_id" db:"conn_id"`
	HostName  string `json:"host_name" db:"host_name"`
	IP        string `json:"ip" db:"ip"`
	OS        string `json:"os" db:"os"`
	Version   string `json:"version" db:"version"`
	Status    string `json:"status" db:"status"`
	Container bool   `json:"run_in_container" db:"run_in_container"`
}

func (a *openAPI) setup(router *gin.Engine) {
	r := router.Group("/openapi/v1", collectRequestMetricsHandler(), a.auth)
	r.GET("/workspaces", a.workspaces)
	r.Use(a.workspace)
	r.GET("/hosts", a.hosts)
	r.GET("/hosts/:id/collector-config", a.readConfig)
	r.GET("/hosts/:id/snmp-profile", a.readProfile)
	r.GET("/hosts/:id/snmp-profiles", a.profileCatalog)
	r.POST("/hosts/:id/snmp-profile/validate", a.validateProfile)
	r.POST("/tasks", a.createTask)
	r.GET("/tasks/:id", a.getTask)
	r.GET("/tasks/:id/targets", a.taskTargets)
	r.POST("/tasks/:id/pause", a.pauseTask)
	r.POST("/tasks/:id/resume", a.resumeTask)
}

func (a *openAPI) init() error {
	if _, err := a.db.Exec(openAPITaskSchema); err != nil {
		return err
	}
	// An interrupted mutation may already have reached DK. Never replay it.
	_, err := a.db.Exec(`UPDATE openapi_task_targets SET state='unconfirmed',
 config_status=CASE WHEN config_status='running' THEN 'unconfirmed' ELSE config_status END,
 apply_status=CASE WHEN apply_status='running' THEN 'unconfirmed' ELSE apply_status END,
 error_code='execution.interrupted', updated_at=? WHERE state='running'`, time.Now().UnixMilli())
	if err != nil {
		return err
	}
	// Pending targets are paused on restart: agents need time to reconnect and
	// an administrator can review interrupted work before resuming the queue.
	_, err = a.db.Exec(`UPDATE openapi_tasks SET state=CASE WHEN EXISTS
 (SELECT 1 FROM openapi_task_targets WHERE task_id=openapi_tasks.id AND state='queued')
 THEN 'paused' ELSE 'completed' END WHERE state IN ('active','paused')`)
	return err
}

func decodeOpenAPIJSON(c *gin.Context, target any) error {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*ws.MaxCollectorConfigSize+1024*1024)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("invalid or oversized JSON body")
	}
	if decoder.Decode(&struct{}{}) != io.EOF {
		return fmt.Errorf("expected one JSON object")
	}
	return nil
}

func openAPIPagination(c *gin.Context) (int, int, error) {
	limit, offset := 100, 0
	var err error
	if v := c.Query("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil {
			return 0, 0, err
		}
	}
	if v := c.Query("offset"); v != "" {
		offset, err = strconv.Atoi(v)
		if err != nil {
			return 0, 0, err
		}
	}
	if limit < 1 || limit > 200 || offset < 0 {
		return 0, 0, fmt.Errorf("limit must be 1..200 and offset must be nonnegative")
	}
	return limit, offset, nil
}

func (a *openAPI) hosts(c *gin.Context) {
	limit, offset, err := openAPIPagination(c)
	if err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	where, args, err := hostWhereSQL(openAPIIdentity(c).WorkspaceUUID, c.Query("filter"), c.Query("search"))
	if err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	// Do not return the host's config JSON: it can include Dataway credentials.
	rows := []openAPIHost{}
	args = append(args, limit, offset)
	if err := a.db.Select("SELECT conn_id,host_name,ip,os,version,status,run_in_container FROM datakit "+where+" ORDER BY id LIMIT ? OFFSET ?", &rows, args...); err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to query hosts")
		return
	}
	openAPIReply(c, 200, rows, "", "")
}

func (a *openAPI) findHost(workspace, id string) (*ws.DataKit, error) {
	var rows []*ws.DataKit
	if err := a.db.Select("SELECT * FROM datakit WHERE workspace_uuid=? AND conn_id=?", &rows, workspace, id); err != nil {
		return nil, err
	}
	if len(rows) != 1 {
		return nil, sql.ErrNoRows
	}
	return rows[0], nil
}

func (a *openAPI) readConfig(c *gin.Context) {
	p := ws.CollectorConfigRequest{Operation: "read", Input: c.Query("input"), FileName: c.Query("file_name")}
	if err := ws.ValidateCollectorConfigRequest(p); err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	dk, err := a.findHost(openAPIIdentity(c).WorkspaceUUID, c.Param("id"))
	if err != nil {
		openAPIReply(c, 404, nil, "host.not_found", "host not found")
		return
	}
	response, err := a.configAction(c.Request.Context(), dk, p)
	if err != nil {
		openAPIReply(c, 502, nil, "datakit.unavailable", "failed to read collector configuration")
		return
	}
	if !response.Success {
		status := response.Code
		if status < 400 || status > 599 {
			status = 502
		}
		openAPIReply(c, status, nil, response.ErrorCode, "collector configuration request failed")
		return
	}
	openAPIReply(c, 200, response.Content, "", "")
}

func (a *openAPI) configAction(ctx context.Context, dk *ws.DataKit, p ws.CollectorConfigRequest) (*ws.DCAResponse, error) {
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	return a.execute(ctx, ws.CollectorConfigAction, dk, ws.ActionData{Body: string(body)})
}

func (a *openAPI) createTask(c *gin.Context) {
	p := openAPITaskRequest{}
	if err := decodeOpenAPIJSON(c, &p); err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	if err := p.validate(); err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	identity := openAPIIdentity(c)
	key := c.GetHeader("Idempotency-Key")
	if strings.TrimSpace(key) == "" || len(key) > 128 {
		openAPIReply(c, 400, nil, "params.invalid", "Idempotency-Key of 1..128 characters is required")
		return
	}
	payload, err := json.Marshal(p)
	if err != nil {
		openAPIReply(c, 500, nil, "params.invalid", "failed to encode request")
		return
	}
	sum := sha256.Sum256(payload)
	fingerprint := hex.EncodeToString(sum[:])
	tx, err := a.db.db.BeginTxx(c.Request.Context(), nil)
	if err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to create task")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	var existing openAPITask
	err = tx.Get(&existing, "SELECT * FROM openapi_tasks WHERE workspace=? AND credential=? AND idempotency_key=?", identity.WorkspaceUUID, identity.CredentialID, key)
	if err == nil {
		if existing.Fingerprint != fingerprint {
			openAPIReply(c, 409, nil, "idempotency.conflict", "idempotency key already used with a different request")
			return
		}
		openAPIReply(c, 200, existing, "", "")
		return
	}
	if !errors.Is(err, sql.ErrNoRows) {
		openAPIReply(c, 500, nil, "storage.failed", "failed to query task")
		return
	}
	var active int
	if err := tx.Get(&active, "SELECT COUNT(*) FROM openapi_tasks WHERE state IN ('active','paused')"); err != nil || active >= 100 {
		openAPIReply(c, 503, nil, "tasks.capacity", "task queue is unavailable or full")
		return
	}
	for _, target := range p.Targets {
		var count int
		if err := tx.Get(&count, "SELECT COUNT(*) FROM datakit WHERE workspace_uuid=? AND conn_id=?", identity.WorkspaceUUID, target.HostID); err != nil || count != 1 {
			openAPIReply(c, 404, nil, "host.not_found", "one or more targets do not belong to this workspace")
			return
		}
	}
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		openAPIReply(c, 500, nil, "task.create.failed", "failed to generate task ID")
		return
	}
	task := openAPITask{ID: hex.EncodeToString(idBytes), Workspace: identity.WorkspaceUUID, Credential: identity.CredentialID,
		Subject: identity.SubjectID, IdempotencyKey: key, Fingerprint: fingerprint, Request: string(payload), State: "active", CreatedAt: time.Now().UnixMilli()}
	if _, err := tx.Exec("INSERT INTO openapi_tasks VALUES(?,?,?,?,?,?,?,?,?)", task.ID, task.Workspace, task.Credential, task.Subject, key, fingerprint, task.Request, task.State, task.CreatedAt); err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to save task")
		return
	}
	for _, target := range p.Targets {
		if _, err := tx.Exec("INSERT INTO openapi_task_targets VALUES(?,?,'queued','pending','pending','',?)", task.ID, target.HostID, task.CreatedAt); err != nil {
			openAPIReply(c, 500, nil, "storage.failed", "failed to save task targets")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to commit task")
		return
	}
	openAPIReply(c, 202, task, "", "")
}

func (a *openAPI) task(c *gin.Context) (*openAPITask, bool) {
	var task openAPITask
	if err := a.db.db.Get(&task, "SELECT * FROM openapi_tasks WHERE id=? AND workspace=?", c.Param("id"), openAPIIdentity(c).WorkspaceUUID); err != nil {
		openAPIReply(c, 404, nil, "task.not_found", "task not found")
		return nil, false
	}
	return &task, true
}

func (a *openAPI) getTask(c *gin.Context) {
	task, ok := a.task(c)
	if !ok {
		return
	}
	var counts []struct {
		State string `json:"state" db:"state"`
		Count int    `json:"count" db:"count"`
	}
	if err := a.db.Select("SELECT state,COUNT(*) AS count FROM openapi_task_targets WHERE task_id=? GROUP BY state", &counts, task.ID); err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to query progress")
		return
	}
	var request openAPITaskRequest
	if err := json.Unmarshal([]byte(task.Request), &request); err != nil {
		openAPIReply(c, 500, nil, "task.invalid", "failed to read task metadata")
		return
	}
	openAPIReply(c, 200, gin.H{"task": task, "counts": counts, "operation": request.Operation,
		"input": request.Input, "file_name": request.FileName, "apply": request.Apply, "resource": request.kind()}, "", "")
}

func (a *openAPI) taskTargets(c *gin.Context) {
	task, ok := a.task(c)
	if !ok {
		return
	}
	limit, offset, err := openAPIPagination(c)
	if err != nil {
		openAPIReply(c, 400, nil, "params.invalid", err.Error())
		return
	}
	rows := []openAPITargetResult{}
	if err := a.db.Select(`SELECT t.*,COALESCE(d.host_name,'') AS host_name FROM openapi_task_targets t
 LEFT JOIN datakit d ON d.conn_id=t.host_id AND d.workspace_uuid=?
 WHERE t.task_id=? ORDER BY t.host_id LIMIT ? OFFSET ?`, &rows, task.Workspace, task.ID, limit, offset); err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to query targets")
		return
	}
	openAPIReply(c, 200, rows, "", "")
}

func (a *openAPI) pauseTask(c *gin.Context)  { a.setTaskState(c, "paused") }
func (a *openAPI) resumeTask(c *gin.Context) { a.setTaskState(c, "active") }

func (a *openAPI) setTaskState(c *gin.Context, state string) {
	task, ok := a.task(c)
	if !ok {
		return
	}
	result, err := a.db.Exec("UPDATE openapi_tasks SET state=? WHERE id=? AND state IN ('active','paused')", state, task.ID)
	if err != nil {
		openAPIReply(c, 500, nil, "storage.failed", "failed to update task")
		return
	}
	count, err := result.RowsAffected()
	if err != nil || count != 1 {
		openAPIReply(c, 409, nil, "task.completed", "task is already complete")
		return
	}
	task.State = state
	openAPIReply(c, 200, task, "", "")
}

// run is limited to five in-flight targets across all tasks. Each host has at
// most one running target. SQLite claims are committed before network I/O.
func (a *openAPI) run(ctx context.Context) {
	var group sync.WaitGroup
	for i := 0; i < 5; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for ctx.Err() == nil {
				task, hostID, err := a.claim(ctx)
				if err == nil {
					a.runTarget(ctx, task, hostID)
					continue
				}
				if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
					l.Warn("OpenAPI task claim failed")
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		}()
	}
	group.Wait()
}

func (a *openAPI) claim(ctx context.Context) (*openAPITask, string, error) {
	tx, err := a.db.db.BeginTxx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback() //nolint:errcheck
	var target struct {
		TaskID string `db:"task_id"`
		HostID string `db:"host_id"`
	}
	err = tx.Get(&target, `SELECT r.task_id,r.host_id FROM openapi_task_targets r JOIN openapi_tasks t ON t.id=r.task_id
 WHERE r.state='queued' AND t.state='active' AND NOT EXISTS (
 SELECT 1 FROM openapi_task_targets other JOIN openapi_tasks ot ON ot.id=other.task_id
 WHERE other.state='running' AND other.host_id=r.host_id AND ot.workspace=t.workspace)
 ORDER BY t.created_at,t.rowid,r.host_id LIMIT 1`)
	if err != nil {
		return nil, "", err
	}
	var task openAPITask
	if err := tx.Get(&task, "SELECT * FROM openapi_tasks WHERE id=?", target.TaskID); err != nil {
		return nil, "", err
	}
	if _, err := tx.Exec("UPDATE openapi_task_targets SET state='running',updated_at=? WHERE task_id=? AND host_id=?", time.Now().UnixMilli(), target.TaskID, target.HostID); err != nil {
		return nil, "", err
	}
	return &task, target.HostID, tx.Commit()
}

const openAPITargetStateSQL = "UPDATE openapi_task_targets SET state=?,config_status=?,apply_status=?,error_code=?,updated_at=? WHERE task_id=? AND host_id=?"

func (a *openAPI) targetState(ctx context.Context, taskID, hostID, state, config, apply, code string) error {
	_, err := a.db.db.ExecContext(ctx, openAPITargetStateSQL,
		state, config, apply, code, time.Now().UnixMilli(), taskID, hostID)
	return err
}

// Keep the target's host claim until both its result and task completion commit.
// Retrying this transaction never replays an agent action.
func (a *openAPI) finishTarget(ctx context.Context, taskID, hostID, state, config, apply, code string) error {
	tx, err := a.db.db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx, openAPITargetStateSQL,
		state, config, apply, code, time.Now().UnixMilli(), taskID, hostID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE openapi_tasks SET state='completed' WHERE id=? AND NOT EXISTS
 (SELECT 1 FROM openapi_task_targets WHERE task_id=? AND state IN ('queued','running'))`, taskID, taskID); err != nil {
		return err
	}
	return tx.Commit()
}

func retryTaskStorage(ctx context.Context, write func(context.Context) error) error {
	warned := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := write(ctx); err == nil {
			return nil
		}
		if !warned {
			l.Warn("OpenAPI task storage write failed; retaining worker claim and retrying storage only")
			warned = true
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (a *openAPI) runTarget(parent context.Context, task *openAPITask, hostID string) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	configStatus, applyStatus := "pending", "pending"
	finish := func(state, code string) {
		// The RPC deadline may already have expired. Keep its known outcome
		// until storage recovers or DCA shuts down; startup handles interrupted claims.
		if err := retryTaskStorage(parent, func(writeCtx context.Context) error {
			return a.finishTarget(writeCtx, task.ID, hostID, state, configStatus, applyStatus, code)
		}); err != nil {
			l.Warn("OpenAPI task finalization interrupted by shutdown; startup will reconcile its claim")
		}
	}
	stage := func() error {
		return retryTaskStorage(ctx, func(writeCtx context.Context) error {
			return a.targetState(writeCtx, task.ID, hostID, "running", configStatus, applyStatus, "")
		})
	}
	var p openAPITaskRequest
	if json.Unmarshal([]byte(task.Request), &p) != nil {
		finish("failed", "task.invalid")
		return
	}
	dk, err := a.findHost(task.Workspace, hostID)
	if err != nil || !hasLiveDatakit(hostID) {
		finish("failed", "datakit.offline")
		return
	}
	if dk.RunInContainer {
		finish("failed", "permission.denied.container")
		return
	}
	if !isOperationAllowed(dk.Status) {
		finish("failed", "datakit.busy")
		return
	}
	apply := p.Apply
	if p.Operation == "restart" || p.Operation == "reload" {
		configStatus = "not_requested"
		apply = p.Operation
	} else {
		var target openAPITarget
		for _, item := range p.Targets {
			if item.HostID == hostID {
				target = item
				break
			}
		}
		configStatus = "running"
		if err := stage(); err != nil || ctx.Err() != nil {
			configStatus, applyStatus = "not_requested", "not_requested"
			finish("failed", "execution.timeout")
			return
		}
		var response *ws.DCAResponse
		if p.Resource == snmpProfileResource {
			response, err = a.profileAction(ctx, dk, p, target.Revision, false)
		} else {
			response, err = a.configAction(ctx, dk, p.config(target))
		}
		if err != nil {
			configStatus = "unconfirmed"
			finish("unconfirmed", "config.result_unknown")
			return
		}
		if !response.Success {
			configStatus = "failed"
			finish("failed", safeActionError(response))
			return
		}
		configStatus = "succeeded"
	}
	if apply == "save" {
		applyStatus = "not_requested"
		finish("succeeded", "")
		return
	}
	applyStatus = "running"
	if err := stage(); err != nil || ctx.Err() != nil {
		applyStatus = "not_requested"
		finish("failed", "execution.timeout")
		return
	}
	action := ws.ReloadDatakitAction
	if apply == "restart" {
		action = ws.RestartDatakitAction
	}
	response, err := a.execute(ctx, action, dk, ws.ActionData{})
	if err != nil {
		applyStatus = "unconfirmed"
		finish("unconfirmed", "apply.result_unknown")
		return
	}
	if !response.Success {
		applyStatus = "failed"
		finish("failed", safeActionError(response))
		return
	}
	if apply == "restart" {
		for {
			latest, err := a.findHost(task.Workspace, hostID)
			if err == nil && latest.StartTime != dk.StartTime && latest.StartTime > 0 && latest.Status == ws.StatusRunning && hasLiveDatakit(hostID) {
				break
			}
			select {
			case <-ctx.Done():
				applyStatus = "unconfirmed"
				finish("unconfirmed", "restart.unconfirmed")
				return
			case <-time.After(time.Second):
			}
		}
	}
	applyStatus = "succeeded"
	finish("succeeded", "")
}

func safeActionError(response *ws.DCAResponse) string {
	// Agent messages may contain configuration contents. Persist only known
	// machine-readable errors, never arbitrary response messages or bodies.
	switch response.ErrorCode {
	case "invalid.action", "collector.config.invalid", "collector.config.path.invalid",
		"collector.config.read.failed", "collector.config.exists", "collector.config.not_found",
		"collector.config.conflict", "collector.config.backup.failed", "collector.config.delete.failed",
		"collector.config.write.failed", "collector.config.unavailable":
		return response.ErrorCode
	case "snmp.profile.params.invalid", "snmp.profile.path.invalid", "snmp.profile.not_found", "snmp.profile.read.failed",
		"snmp.profile.exists", "snmp.profile.conflict", "snmp.profile.validation.failed", "snmp.profile.backup.failed", "snmp.profile.write.failed", "snmp.profile.batch.unsupported":
		return response.ErrorCode
	}
	return "datakit.action.failed"
}
