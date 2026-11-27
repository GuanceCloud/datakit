// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package plval

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/GuanceCloud/cliutils/point"
	plmanager "github.com/GuanceCloud/pipeline-go/manager"
)

// SearchWorkspaceScripts includes DataKit's security log directory alongside the
// directories recognized by the Pipeline manager.
func SearchWorkspaceScripts(dir string) map[point.Category]map[string]string {
	paths := plmanager.SearchWorkspaceScripts(dir)
	sl, err := plmanager.SearchScripts(filepath.Join(dir, point.SSecurityLogging))
	if err == nil {
		paths[point.SecurityLogging] = sl
	} else if !errors.Is(err, os.ErrNotExist) {
		l.Warnf("read security log pipeline directory: %v", err)
	}
	return paths
}

func ReadWorkspaceScripts(dir string) map[point.Category]map[string]string {
	scripts := make(map[point.Category]map[string]string)
	for category, paths := range SearchWorkspaceScripts(dir) {
		contents := make(map[string]string, len(paths))
		for name, path := range paths {
			_, script, err := plmanager.ReadScript(path)
			if err != nil {
				l.Warnf("read pipeline script %q: %v", path, err)
				continue
			}
			contents[name] = script
		}
		scripts[category] = contents
	}
	return scripts
}
