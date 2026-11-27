// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package build

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/datakit"
)

func buildOfflineBundles(dir string, signed []ossFile) ([]ossFile, error) {
	// Remote names identify signed aliases, even when they share a local file.
	paths := map[string]string{"data.tar.gz": filepath.Join(dir, "data.tar.gz")}
	for _, file := range signed {
		paths[file.remote] = file.local
	}

	var bundles []ossFile
	for _, file := range signed {
		if !strings.HasSuffix(file.remote, ".tar.gz") {
			continue
		}
		id, _ := releaseArtifactIdentity(file.remote)
		switch id.Kind {
		case "datakit", "datakit_lite", "datakit_elinker":
		default:
			continue
		}
		platform := id.OS + "-" + id.Arch
		installer := "installer-" + platform
		if id.OS == datakit.OSWindows {
			installer += winBinSuffix
		}
		versioned := platform + "-" + id.Version
		upgraderName := upgrader.BuildBinName + "-" + versioned + ".tar.gz"
		names := []string{installer, "data.tar.gz"}
		for _, name := range []string{file.remote, upgraderName} {
			names = append(names, name, name+artifact.ManifestSuffix, name+artifact.SignatureSuffix)
		}
		name := id.Kind + "-offline-" + versioned + ".zip"
		bundle := ossFile{remote: name, local: filepath.Join(dir, name)}
		if err := writeOfflineBundle(bundle.local, names, paths); err != nil {
			return nil, fmt.Errorf("build %s: %w", name, err)
		}
		bundles = append(bundles, bundle)
	}
	return bundles, nil
}

func writeOfflineBundle(dest string, names []string, paths map[string]string) error {
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".offline-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) //nolint:errcheck
	zw := zip.NewWriter(tmp)
	for _, name := range names {
		if err = addBundleFile(zw, name, paths[name]); err != nil {
			break
		}
	}
	if err := errors.Join(err, zw.Close(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

func addBundleFile(zw *zip.Writer, name, source string) error {
	if source == "" {
		return fmt.Errorf("missing release artifact %s", name)
	}
	f, err := os.Open(source)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck

	// Store the signed tarballs as-is. Only the installer benefits from compression.
	header := &zip.FileHeader{Name: name, Method: zip.Store}
	header.SetMode(0o644)
	if strings.HasPrefix(name, "installer-") {
		header.Method = zip.Deflate
		header.SetMode(0o755)
	}
	entry, err := zw.CreateHeader(header)
	if err != nil {
		return err
	}
	_, err = io.Copy(entry, f)
	return err
}
