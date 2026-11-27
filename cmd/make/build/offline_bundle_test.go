// Unless explicitly stated otherwise all files in this repository are licensed
// under the MIT License.
// This product includes software developed at Guance Cloud (https://www.guance.com/).
// Copyright 2026-present Guance, Inc.

package build

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gitlab.jiagouyun.com/cloudcare-tools/datakit/internal/artifact"
)

func TestOfflineBundles(t *testing.T) {
	configureSigningTest(t)
	oldDir, oldType, oldVersion := DistDir, ReleaseType, ReleaseVersion
	t.Cleanup(func() { DistDir, ReleaseType, ReleaseVersion = oldDir, oldType, oldVersion })
	DistDir, ReleaseType, ReleaseVersion = t.TempDir(), ReleaseProduction, "2.20.0"
	dir := filepath.Join(DistDir, ReleaseType)
	require.NoError(t, os.Mkdir(dir, 0o700))
	keys, err := artifactPublicKeys()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "artifact-public-keys"), []byte(keys), 0o600))
	oldKeys := artifact.TrustedPublicKeys
	artifact.TrustedPublicKeys = keys
	t.Cleanup(func() { artifact.TrustedPublicKeys = oldKeys })
	var files []ossFile
	write := func(name string) {
		local := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(local, []byte(name), 0o600))
		files = append(files, ossFile{remote: name, local: local})
	}
	installer := "installer-windows-amd64.exe"
	upgrader := "dk_upgrader-windows-amd64-2.20.0.tar.gz"
	write(installer)
	write("dk_upgrader-windows-amd64.tar.gz")
	files = append(files, ossFile{remote: upgrader, local: files[len(files)-1].local})
	for _, kind := range []string{"datakit", "datakit_lite", "datakit_elinker"} {
		write(kind + "-windows-amd64-2.20.0.tar.gz")
	}
	signed, err := signReleaseArtifacts(files)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "data.tar.gz"), []byte("data"), 0o644))
	bundles, err := buildOfflineBundles(dir, signed)
	require.NoError(t, err)
	require.Len(t, bundles, 3)
	for i, kind := range []string{"datakit", "datakit_lite", "datakit_elinker"} {
		bundle := bundles[i]
		require.Equal(t, kind+"-offline-windows-amd64-2.20.0.zip", bundle.remote)
		z, err := zip.OpenReader(bundle.local)
		require.NoError(t, err)
		out := t.TempDir()
		var names []string
		for _, member := range z.File {
			names = append(names, member.Name)
			r, err := member.Open()
			require.NoError(t, err)
			data, err := io.ReadAll(r)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			require.NoError(t, os.WriteFile(filepath.Join(out, member.Name), data, 0o600))
		}
		require.NoError(t, z.Close())
		pkg := kind + "-windows-amd64-2.20.0.tar.gz"
		require.ElementsMatch(t, []string{installer, "data.tar.gz", pkg, pkg + ".manifest", pkg + ".manifest.sig",
			upgrader, upgrader + ".manifest", upgrader + ".manifest.sig"}, names)
		for _, archive := range []string{pkg, upgrader} {
			id, ok := releaseArtifactIdentity(archive)
			require.True(t, ok)
			f, err := artifact.VerifyLocal(filepath.Join(out, archive), id)
			require.NoError(t, err)
			require.NoError(t, f.Close())
		}
	}
	require.NoError(t, os.Remove(filepath.Join(dir, "signatures", upgrader+artifact.SignatureSuffix)))
	_, err = buildOfflineBundles(dir, signed)
	require.Error(t, err)
}
