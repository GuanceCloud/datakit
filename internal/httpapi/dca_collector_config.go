// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/gin-gonic/gin"
	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	dk "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs"
)

var collectorConfigMu sync.Mutex

func collectorConfigError(code int, key string) *ws.ResponseError {
	return &ws.ResponseError{Code: code, ErrorCode: "collector.config." + key, ErrorMsg: key}
}

func collectorConfigRevision(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func manageCollectorConfig(p ws.CollectorConfigRequest) (*ws.CollectorConfigResult, *ws.ResponseError) {
	if err := ws.ValidateCollectorConfigRequest(p); err != nil {
		return nil, &ws.ResponseError{Code: 400, ErrorCode: "collector.config.invalid", ErrorMsg: err.Error()}
	}
	collectorConfigMu.Lock()
	defer collectorConfigMu.Unlock()
	root, err := filepath.Abs(dk.ConfdDir)
	if err != nil {
		return nil, collectorConfigError(500, "path.invalid")
	}
	file := filepath.Join(root, p.Input, p.FileName)
	for _, name := range []string{root, filepath.Dir(file), file} {
		info, err := os.Lstat(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, collectorConfigError(400, "path.invalid")
		}
	}
	existing, err := readCollectorConfig(file)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return nil, collectorConfigError(500, "read.failed")
	}
	if p.Operation == "create" && exists {
		return nil, collectorConfigError(409, "exists")
	}
	if p.Operation != "create" && !exists {
		return nil, collectorConfigError(404, "not_found")
	}
	if p.Operation == "read" {
		return &ws.CollectorConfigResult{Content: string(existing), Revision: collectorConfigRevision(existing)}, nil
	}
	if exists && p.Revision != collectorConfigRevision(existing) {
		return nil, collectorConfigError(409, "conflict")
	}
	// Keep recovery copies outside conf.d, where collectors cannot load them.
	if exists {
		backupDir := filepath.Join(dk.DataDir, "dca", "config-backups")
		if err := os.MkdirAll(backupDir, 0o700); err != nil {
			return nil, collectorConfigError(500, "backup.failed")
		}
		backup, err := os.CreateTemp(backupDir, p.Input+"-*.bak")
		if err != nil {
			return nil, collectorConfigError(500, "backup.failed")
		}
		_, writeErr := backup.Write(existing)
		syncErr := backup.Sync()
		closeErr := backup.Close()
		if writeErr != nil || syncErr != nil || closeErr != nil {
			return nil, collectorConfigError(500, "backup.failed")
		}
	}
	if p.Operation == "delete" {
		if err := os.Remove(file); err != nil {
			return nil, collectorConfigError(500, "delete.failed")
		}
		inputs.DeleteConfigInfoPath(p.Input, file)
		return &ws.CollectorConfigResult{}, nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return nil, collectorConfigError(500, "write.failed")
	}
	temp, err := os.CreateTemp(filepath.Dir(file), ".dca-config-*")
	if err != nil {
		return nil, collectorConfigError(500, "write.failed")
	}
	defer func() {
		if err := os.Remove(temp.Name()); err != nil && !os.IsNotExist(err) {
			l.Warnf("remove collector configuration temporary file: %s", err)
		}
	}()
	_, writeErr := temp.Write([]byte(p.Content))
	if writeErr == nil {
		writeErr = temp.Chmod(0o600)
	}
	if writeErr == nil {
		writeErr = temp.Sync()
	}
	closeErr := temp.Close()
	if writeErr != nil || closeErr != nil {
		return nil, collectorConfigError(500, "write.failed")
	}
	if p.Operation == "create" {
		// A hard link creates the destination exclusively, even if another
		// process created that filename after the initial existence check.
		err = os.Link(temp.Name(), file)
	} else {
		err = os.Rename(temp.Name(), file)
	}
	if err != nil {
		if os.IsExist(err) {
			return nil, collectorConfigError(409, "exists")
		}
		return nil, collectorConfigError(500, "write.failed")
	}
	inputs.AddConfigInfoPath(p.Input, file, 2)
	return &ws.CollectorConfigResult{Revision: collectorConfigRevision([]byte(p.Content))}, nil
}

func readCollectorConfig(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > ws.MaxCollectorConfigSize {
		return nil, fmt.Errorf("invalid configuration file")
	}
	f, err := os.Open(path) //nolint:gosec
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("configuration changed during read")
	}
	content, err := io.ReadAll(io.LimitReader(f, ws.MaxCollectorConfigSize+1))
	if len(content) > ws.MaxCollectorConfigSize {
		return nil, fmt.Errorf("configuration exceeds 1 MiB")
	}
	return content, err
}

func collectorConfigAction(_ *ws.Client, response *ws.DCAResponse, data *ws.ActionData, _ *ws.DataKit) {
	var p ws.CollectorConfigRequest
	if len(data.Body) > 2*ws.MaxCollectorConfigSize || json.Unmarshal([]byte(data.Body), &p) != nil {
		response.SetError(collectorConfigError(400, "invalid"))
		return
	}
	result, err := manageCollectorConfig(p)
	if err != nil {
		response.SetError(err)
	} else {
		response.SetSuccess(result)
	}
}

func dcaCollectorConfig(c *gin.Context) {
	dcaCtx := getContext(c)
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 2*ws.MaxCollectorConfigSize+1))
	if err != nil || len(body) > 2*ws.MaxCollectorConfigSize {
		dcaCtx.fail(collectorConfigError(400, "invalid"))
		return
	}
	response := &ws.DCAResponse{}
	collectorConfigAction(nil, response, &ws.ActionData{Body: string(body)}, nil)
	dcaCtx.send(response)
}
