// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2021-present Guance, Inc.

package main

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gitlab.jiagouyun.com/cloudcare-tools/datakit/cmd/upgrader/upgrader"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
	dl "gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/downloader"
)

// Check every supplied archive before stopping services or modifying files.
// An old executable must not mask a missing binary in a reinstall package.
func validateOfflineFiles() error {
	if !args.FlagOffline {
		return nil
	}
	if strings.TrimSpace(args.FlagSrc) == "" {
		return fmt.Errorf("--srcs is required for offline installation")
	}
	binaries := make(map[string]bool)
	for _, source := range strings.Split(args.FlagSrc, ",") {
		source = strings.TrimSpace(source)
		if args.FlagDKUpgrade && args.FlagUpgraderEnabled == 0 && offlineExtractDestDir(source) == upgrader.InstallDir {
			continue
		}
		if err := inspectOfflineFile(source, binaries); err != nil {
			return fmt.Errorf("validate offline package %q: %w", source, err)
		}
	}
	if runtime.GOOS == "windows" {
		if !binaries["datakit.exe"] {
			return fmt.Errorf("offline packages do not contain datakit.exe")
		}
		if (!args.FlagDKUpgrade || args.FlagUpgraderEnabled != 0) && !binaries["dk_upgrader.exe"] {
			return fmt.Errorf("offline packages do not contain dk_upgrader.exe in the upgrader package")
		}
	}
	return nil
}

func inspectOfflineFile(source string, binaries map[string]bool) (err error) {
	identity, err := offlineArtifactIdentity(source)
	if err != nil {
		return err
	}
	f, err := openOfflineFile(source, identity)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
	}()
	if strings.HasSuffix(source, "dd-java-agent.jar") {
		return nil
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close() //nolint:errcheck
	// Bound the complete decompressed stream, including padding after tar EOF.
	// Release archives fit comfortably below this limit, even with debug symbols.
	return inspectOfflineArchive(source, gz, binaries, 8<<30)
}

func inspectOfflineArchive(source string, r io.Reader, binaries map[string]bool, maxBytes int64) error {
	identity, err := offlineArtifactIdentity(source)
	if err != nil {
		return err
	}
	limited := &io.LimitedReader{R: r, N: maxBytes + 1}
	tr := tar.NewReader(limited)
	for {
		header, err := tr.Next()
		if limited.N == 0 {
			return fmt.Errorf("decompressed offline archive exceeds %d bytes", maxBytes)
		}
		if errors.Is(err, io.EOF) {
			// Read through the gzip footer to validate its checksum too.
			_, err = io.Copy(io.Discard, limited)
			if limited.N == 0 {
				return fmt.Errorf("decompressed offline archive exceeds %d bytes", maxBytes)
			}
			return err
		}
		if err != nil {
			return err
		}
		if identity.Kind == "" {
			if err := dl.CheckResourcePath(header.Name, offlineResourceSubtree(source)); err != nil {
				return err
			}
		}
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if header.Typeflag != tar.TypeReg {
			return fmt.Errorf("unsupported archive entry %q", header.Name)
		}
		if header.Size > limited.N {
			return fmt.Errorf("decompressed offline archive exceeds %d bytes", maxBytes)
		}
		if _, err := io.CopyN(io.Discard, tr, header.Size); err != nil {
			return err
		}
		name := strings.TrimPrefix(strings.ReplaceAll(header.Name, `\`, "/"), "./")
		dest := offlineExtractDestDir(source)
		if name == "datakit.exe" && dest != upgrader.InstallDir || name == "dk_upgrader.exe" && dest == upgrader.InstallDir {
			binaries[name] = true
		}
	}
}

func openOfflineFile(source string, identity artifact.Identity) (io.ReadCloser, error) {
	if identity.Kind == "" {
		return os.Open(filepath.Clean(source))
	}
	return artifact.VerifyLocal(source, identity)
}

// An empty identity marks auxiliary resources that do not require signatures.
func offlineArtifactIdentity(source string) (artifact.Identity, error) {
	name := offlineBaseName(source)
	var kind string
	switch {
	case strings.HasPrefix(name, "datakit-apm-inject-linux-"):
		return artifact.Identity{}, nil
	case strings.HasPrefix(name, "dk_upgrader"):
		kind = "upgrader"
	case name == "data.tar.gz" || name == "dd-java-agent.jar":
		return artifact.Identity{}, nil
	case strings.HasPrefix(name, "datakit_lite-"):
		kind = "datakit_lite"
	case strings.HasPrefix(name, "datakit_elinker-"):
		kind = "datakit_elinker"
	case strings.HasPrefix(name, "datakit"):
		kind = "datakit"
	default:
		return artifact.Identity{}, fmt.Errorf("unsupported offline artifact %q", name)
	}
	return args.ArtifactIdentity(kind), nil
}

func offlineResourceSubtree(source string) string {
	if offlineBaseName(source) == "data.tar.gz" {
		return "data"
	}
	return ""
}

// Match package names the same way when selecting verification and destination.
func offlineBaseName(source string) string {
	if i := strings.LastIndexAny(source, `/\`); i >= 0 {
		source = source[i+1:]
	}
	return strings.TrimLeft(strings.TrimSpace(source), ".")
}
