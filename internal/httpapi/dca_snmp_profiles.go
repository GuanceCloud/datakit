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
	"regexp"
	"sync"

	ws "gitlab.jiagouyun.com/cloudcare-tools/datakit/dca/websocket"
	dk "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/plugins/inputs/snmp/snmputil"
)

const maxSNMPProfileSize = 1024 * 1024

var (
	snmpProfileNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*\.yaml$`)
	snmpProfileFilesMu     sync.Mutex
)

type snmpProfileInfo struct {
	FileName string `json:"fileName"`
	Category string `json:"category"`
	Path     string `json:"path"`
}

type snmpProfileParam struct {
	FileName string `json:"fileName"`
	Category string `json:"category"`
	Content  string `json:"content"`
	Revision string `json:"revision"`
	IsNew    bool   `json:"isNew"`
	Delete   bool   `json:"delete,omitempty"`
}

func snmpProfileError(code int, key string, err error) *ws.ResponseError {
	return &ws.ResponseError{Code: code, ErrorCode: "snmp.profile." + key, ErrorMsg: err.Error()}
}

// Only native profiles in these two directories are exposed. Check the managed
// directory components, including existing parents, before opening a file.
func snmpProfilePath(category, name string) (string, error) {
	dir := "extra_profiles"
	if category == "builtin" {
		dir = "profiles"
	} else if category != "custom" {
		return "", fmt.Errorf("invalid profile category")
	}
	if name != "" && (len(name) > 128 || !snmpProfileNamePattern.MatchString(name)) {
		return "", fmt.Errorf("use a filename of up to 128 ASCII letters, digits, '_', '-' or '.', ending in .yaml")
	}
	root, err := filepath.Abs(dk.ConfdDir)
	if err != nil {
		return "", err
	}
	parts := []string{root, "snmp", dir}
	if name != "" {
		parts = append(parts, name)
	}
	current := ""
	for _, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symbolic links are not supported for profile management")
		}
	}
	return current, nil
}

func profileRevision(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func readSNMPProfile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSNMPProfileSize {
		return nil, fmt.Errorf("profile must be a regular file no larger than 1 MiB")
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, err
	}
	defer f.Close() //nolint:errcheck
	openedInfo, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, openedInfo) || !openedInfo.Mode().IsRegular() || openedInfo.Size() > maxSNMPProfileSize {
		return nil, fmt.Errorf("profile must be a regular file no larger than 1 MiB")
	}
	content, err := io.ReadAll(io.LimitReader(f, maxSNMPProfileSize+1))
	if err == nil && len(content) > maxSNMPProfileSize {
		return nil, fmt.Errorf("profile must not exceed 1 MiB")
	}
	return content, err
}

func listSNMPProfilesAction(_ *ws.Client, response *ws.DCAResponse, _ *ws.ActionData, _ *ws.DataKit) {
	profiles := []snmpProfileInfo{}
	for _, category := range []string{"custom", "builtin"} {
		dir, err := snmpProfilePath(category, "")
		if err != nil {
			response.SetError(snmpProfileError(400, "path.invalid", err))
			return
		}
		files, err := os.ReadDir(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			response.SetError(snmpProfileError(500, "read.failed", err))
			return
		}
		for _, file := range files {
			if !file.Type().IsRegular() || len(file.Name()) > 128 || !snmpProfileNamePattern.MatchString(file.Name()) {
				continue
			}
			profiles = append(profiles, snmpProfileInfo{FileName: file.Name(), Category: category, Path: filepath.Join(dir, file.Name())})
		}
	}
	response.SetSuccess(profiles)
}

func getSNMPProfileAction(_ *ws.Client, response *ws.DCAResponse, data *ws.ActionData, _ *ws.DataKit) {
	name, category := data.Query.Get("fileName"), data.Query.Get("category")
	if name == "" {
		response.SetError(snmpProfileError(400, "path.invalid", fmt.Errorf("fileName is required")))
		return
	}
	path, err := snmpProfilePath(category, name)
	if err != nil {
		response.SetError(snmpProfileError(400, "path.invalid", err))
		return
	}
	content, err := readSNMPProfile(path)
	if err != nil {
		if os.IsNotExist(err) {
			response.SetError(snmpProfileError(404, "not_found", err))
			return
		}
		response.SetError(snmpProfileError(400, "read.failed", err))
		return
	}
	response.SetSuccess(map[string]string{"content": string(content), "path": path, "revision": profileRevision(content)})
}

func mutateSNMPProfileAction(operation string) ws.HandlerFunc {
	return func(_ *ws.Client, response *ws.DCAResponse, data *ws.ActionData, _ *ws.DataKit) {
		// Serialize validation and writes so two DCA requests cannot both pass
		// duplicate-name, inheritance or revision checks against stale contents.
		snmpProfileFilesMu.Lock()
		defer snmpProfileFilesMu.Unlock()
		var param snmpProfileParam
		if len(data.Body) > 2*maxSNMPProfileSize || json.Unmarshal([]byte(data.Body), &param) != nil {
			response.SetError(snmpProfileError(400, "params.invalid", fmt.Errorf("invalid or oversized profile request")))
			return
		}
		if param.Category != "custom" || param.FileName == "" || len(param.Content) > maxSNMPProfileSize {
			response.SetError(snmpProfileError(400, "params.invalid", fmt.Errorf("only custom .yaml profiles up to 1 MiB can be changed")))
			return
		}
		path, err := snmpProfilePath(param.Category, param.FileName)
		if err != nil {
			response.SetError(snmpProfileError(400, "path.invalid", err))
			return
		}
		if _, err := snmpProfilePath("builtin", ""); err != nil {
			response.SetError(snmpProfileError(400, "path.invalid", err))
			return
		}
		var existing []byte
		if operation != "validate" {
			var err error
			existing, err = readSNMPProfile(path)
			switch {
			case param.IsNew && err == nil:
				response.SetError(snmpProfileError(409, "exists", fmt.Errorf("profile already exists")))
				return
			case !param.IsNew && os.IsNotExist(err):
				response.SetError(snmpProfileError(404, "not_found", err))
				return
			case err != nil && !(param.IsNew && os.IsNotExist(err)):
				response.SetError(snmpProfileError(400, "read.failed", err))
				return
			case !param.IsNew && (param.Revision == "" || param.Revision != profileRevision(existing)):
				response.SetError(snmpProfileError(409, "conflict", fmt.Errorf("profile has changed; refresh before editing or deleting")))
				return
			}
		}
		content := []byte(param.Content)
		if operation == "delete" || (operation == "validate" && param.Delete) {
			content = nil
		}
		if err := snmputil.ValidateExtraProfile(param.FileName, content); err != nil {
			response.SetError(snmpProfileError(400, "validation.failed", err))
			return
		}
		if operation == "validate" {
			response.SetSuccess(nil)
			return
		}
		if !param.IsNew {
			if err := backupSNMPProfile(param.FileName, existing); err != nil {
				response.SetError(snmpProfileError(500, "backup.failed", err))
				return
			}
		}
		if operation == "delete" {
			err = os.Remove(path)
		} else {
			err = writeSNMPProfile(path, content, param.IsNew)
		}
		if err != nil {
			if param.IsNew && os.IsExist(err) {
				response.SetError(snmpProfileError(409, "exists", err))
				return
			}
			response.SetError(snmpProfileError(500, "write.failed", err))
			return
		}
		response.SetSuccess(map[string]string{"path": path, "revision": profileRevision(content)})
	}
}

func backupSNMPProfile(name string, content []byte) error {
	dir := filepath.Join(dk.DataDir, "dca", "snmp-profile-backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, name+"-*.bak")
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func writeSNMPProfile(path string, content []byte, exclusive bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".profile-*")
	if err != nil {
		return err
	}
	tempName := f.Name()
	defer func() {
		if err := os.Remove(tempName); err != nil && !os.IsNotExist(err) {
			l.Warnf("remove temporary SNMP profile: %s", err)
		}
	}()
	if err := f.Chmod(0o644); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			l.Warnf("close temporary SNMP profile: %s", closeErr)
		}
		return err
	}
	_, writeErr := f.Write(content)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if exclusive {
		return os.Link(tempName, path)
	}
	return os.Rename(tempName, path)
}
